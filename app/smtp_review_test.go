//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// Reopen the temporary SQLite file, not just a new desk referencing an open
// connection. smtpStoreRig traps every dial and uses fake exchange results.
func TestSMTPReviewReopen(t *testing.T) {
	f := smtpStoreFixture(t)
	account := f.connect(true)
	draft := f.draft()
	var path string
	if err := f.d.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := f.d.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.restart()
	f.d.db = db
	f.d.lastAuthExpiry = time.Now().Add(-time.Hour)
	if id, err := readClientID(db); err != nil || id != "" {
		t.Fatal("unexpected global registration")
	}
	f.ok("verify", apiRequest{action: action{Item: account}})
	ticket := f.approval(draft)
	f.ok("confirm", ticket)
	if f.submits != 1 {
		t.Fatal("a previous OAuth expiration incorrectly affected SMTP")
	}
	f.history("accepted")
	f.ok("forgetLogin", apiRequest{action: action{Item: account}})
	f.checkStorage(account.ID, false, false)
}

func TestSMTPReviewCaseAndHeaders(t *testing.T) {
	f := smtpStoreFixture(t)
	f.ok("add", apiRequest{action: action{Text: smtpStoreSender}})
	req := smtpStoreConnect(true)
	req.SMTP.Sender = strings.ToUpper(req.SMTP.Sender)
	req.SMTP.Username = req.SMTP.Sender
	f.ok("connectSMTP", req)
	saved, _, err := f.d.smtpLogin(smtpStoreSender)
	if err != nil || saved == nil || saved.Username != smtpStoreSender || saved.Sender != smtpStoreSender {
		t.Fatal("profile casing differs from the canonical mailbox")
	}
	m := smtpTestMail()
	m.Subject = strings.Repeat("x", 512)
	wire, err := smtpMessage(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil || parsed.Header.Get("Subject") != m.Subject {
		t.Fatal("ASCII subject changed")
	}
	for _, line := range bytes.Split(wire, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatal("message line exceeds the SMTP limit")
		}
	}
	m.Subject += "x"
	if _, err := smtpMessage(m, nil); err == nil {
		t.Fatal("oversized subject accepted")
	}
	q := smtpTestConfig()
	q.Username = " " + q.Sender
	if _, err := validateSMTP(q); err == nil {
		t.Fatal("username whitespace silently changed")
	}
	q = smtpTestConfig()
	q.Host, q.Port, q.Username = "RELAY.example.org", 2525, strings.ToUpper(q.Sender)
	m = smtpTestMail()
	m.Sender = strings.ToUpper(m.Sender)
	dials := 0
	dial := func(ctx context.Context, network, target string) (net.Conn, error) {
		dials++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 25*time.Second || target != "relay.example.org:2525" || network != "tcp" {
			t.Fatal("unexpected SMTP endpoint or missing timeout")
		}
		return nil, errors.New("fixture-dial-private")
	}
	if err := submitSMTP(t.Context(), q, m, nil, dial); dials != 1 || err == nil || strings.Contains(err.Error(), "fixture-dial-private") {
		t.Fatal("case-only draft mismatch, retry, or leaked dial diagnostic")
	}
}

func TestSMTPReviewFilterMatchesBadge(t *testing.T) {
	for _, remember := range []bool{true, false} {
		f := smtpStoreFixture(t)
		account := f.connect(remember)
		page := func(status string) map[string]any {
			return f.ok("list", apiRequest{action: action{Status: status}}).(map[string]any)
		}
		if page("")["checks"].(map[int64]string)[account.ID] == "" {
			t.Fatal("successful SMTP check missing from list")
		}
		if page("verified")["total"] != 1 || page("unchecked")["total"] != 0 {
			t.Errorf("SMTP filters disagree with visible badge: persisted=%t", remember)
		}
		f.restart()
		// Last successful verification is historical, not a live connection.
		current := apiRequest{action: action{Item: account}}
		state := f.ok("sessionStatus", current).(loginInfo)
		if state.Persisted != remember || (state.State == "none") == remember {
			t.Fatal("cached login confused with historical verification")
		}
		if page("verified")["total"] != 1 || page("unchecked")["total"] != 0 ||
			page("")["checks"].(map[int64]string)[account.ID] == "" {
			t.Fatal("restart lost SMTP verification history")
		}
		f.ok("forgetLogin", current)
		if page("verified")["total"] != 0 || page("unchecked")["total"] != 1 ||
			page("")["checks"].(map[int64]string)[account.ID] != "" {
			t.Fatal("forget did not clear the verification history")
		}
	}
}

func TestSMTPReviewReauth(t *testing.T) {
	for _, tc := range []struct {
		op       string
		remember bool
	}{{"verify", true}, {"verify", false}, {"login", true}, {"login", false}} {
		t.Run(tc.op, func(t *testing.T) {
			f := smtpStoreFixture(t)
			account := f.connect(tc.remember)
			check := apiRequest{action: action{Item: account}}
			before := f.ok("sessionStatus", check).(loginInfo)
			payload := func() []byte {
				if !tc.remember {
					return nil
				}
				var data []byte
				if err := f.d.db.QueryRow("SELECT payload FROM auth_sessions WHERE account_id=?", account.ID).Scan(&data); err != nil {
					t.Fatal(err)
				}
				return data
			}
			original := payload()
			req := check
			if tc.op == "login" {
				req = f.draft()
			}
			f.checkErr = &deliveryError{"unauthorized", "synthetic authentication failure"}
			f.reject(tc.op, req)
			if status := f.ok("sessionStatus", check).(loginInfo); status.State != "reauth" {
				t.Errorf("failed SMTP check left state=%s", status.State)
			}
			if f.submits != 0 || f.d.pending != nil {
				t.Fatal("failed login initiated a submission")
			}
			f.checkErr = nil
			f.ok("verify", check)
			if after := f.ok("sessionStatus", check).(loginInfo); after != before || !bytes.Equal(payload(), original) {
				t.Fatal("successful verification did not restore the original login in place")
			}
			f.checkStorage(account.ID, tc.remember, !tc.remember)
		})
	}
}

func TestSMTPReviewAtomicConnect(t *testing.T) {
	f := smtpStoreFixture(t)
	// Deterministic local storage failure after a successful mock NOOP.
	if _, err := f.d.db.Exec("CREATE TEMP TRIGGER smtp_review_error BEFORE INSERT ON account_details BEGIN SELECT RAISE(ABORT,'fixture storage unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	f.reject("connectSMTP", smtpStoreConnect(true))
	var profiles, rows int
	if err := f.d.db.QueryRow("SELECT (SELECT count(*) FROM auth_sessions),(SELECT count(*) FROM items WHERE kind='account')").Scan(&profiles, &rows); err != nil {
		t.Fatal(err)
	}
	if profiles != 0 || rows != 0 || len(f.d.volatile) != 0 {
		t.Fatalf("error left %d login(s), %d account(s)", profiles, rows)
	}
	// A failed opt-out must also roll back deletion of the previous profile.
	existing := smtpStoreFixture(t)
	account := existing.connect(true)
	check := apiRequest{action: action{Item: account}}
	before := existing.ok("sessionStatus", check).(loginInfo)
	if _, err := existing.d.db.Exec("CREATE TEMP TRIGGER smtp_review_error BEFORE UPDATE ON account_details BEGIN SELECT RAISE(ABORT,'fixture storage unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	update := smtpStoreConnect(false)
	update.Item = account
	existing.reject("connectSMTP", update)
	existing.checkStorage(account.ID, true, false)
	if existing.ok("sessionStatus", check).(loginInfo) != before {
		t.Fatal("failed configuration update lost the prior login")
	}
}

// No listening port or DNS lookup. Check the envelope actually generated by
// net/smtp, including the case where a server lacks SMTPUTF8.
func TestSMTPReviewUTF8(t *testing.T) {
	cert, roots := smtpLoopbackCert(t)
	for _, advertise := range []bool{false, true} {
		m := smtpTestMail()
		m.Recipient = "读者@example.org"
		client, peer := net.Pipe()
		_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan error, 1)
		go func() {
			defer peer.Close()
			server := tls.Server(peer, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			rd := textproto.NewReader(bufio.NewReader(server))
			reply := func(line string) { _, _ = io.WriteString(server, line+"\r\n") }
			reply("220 loopback")
			if line, err := rd.ReadLine(); err != nil || !strings.HasPrefix(line, "EHLO ") {
				done <- errors.New("missing EHLO")
				return
			}
			if advertise {
				reply("250-server\r\n250-AUTH pLaIn\r\n250 SMTPUTF8")
			} else {
				reply("250-server\r\n250 AUTH pLaIn")
			}
			if line, err := rd.ReadLine(); err != nil || !strings.HasPrefix(line, "AUTH PLAIN ") {
				done <- errors.New("mixed-case SASL mechanism ignored")
				return
			}
			reply("235 OK")
			line, err := rd.ReadLine()
			if !advertise {
				if err == nil || line != "" {
					done <- errors.New("attempted delivery without SMTPUTF8")
				} else {
					done <- nil
				}
				return
			}
			if err != nil || line != "MAIL FROM:<"+m.Sender+"> SMTPUTF8" {
				done <- errors.New("missing SMTPUTF8 on MAIL FROM")
				return
			}
			reply("250 OK")
			if line, err = rd.ReadLine(); err != nil || line != "RCPT TO:<"+m.Recipient+">" {
				done <- errors.New("unexpected UTF-8 envelope recipient")
				return
			}
			reply("250 OK")
			if line, err = rd.ReadLine(); err != nil || line != "DATA" {
				done <- errors.New("missing DATA")
				return
			}
			reply("354 OK")
			body, err := rd.ReadDotBytes()
			if err != nil || !bytes.Contains(body, []byte("To: <"+m.Recipient+">")) {
				done <- errors.New("UTF-8 recipient header changed")
				return
			}
			reply("250 accepted")
			if line, err = rd.ReadLine(); err != nil || line != "QUIT" {
				done <- errors.New("unexpected repeated submission")
				return
			}
			reply("221 OK")
			done <- nil
		}()
		dial := func(context.Context, string, string) (net.Conn, error) { return client, nil }
		err := smtpExchange(t.Context(), smtpTestConfig(), &m, nil, dial, roots)
		client.Close()
		if serverErr := <-done; serverErr != nil {
			t.Fatal(serverErr)
		}
		if advertise && err != nil || !advertise && deliveryState(err) != "rejected" {
			t.Fatalf("unexpected SMTPUTF8 result: advertised=%t state=%s", advertise, deliveryState(err))
		}
	}
}
