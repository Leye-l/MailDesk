package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonHTTPResp(status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(b))),
	}
}

func seedOAuthAccount(t *testing.T, d *desk, sender, transport, refresh string) int64 {
	t.Helper()
	if _, err := addAddresses(d.db, action{Text: sender}); err != nil {
		t.Fatal(err)
	}
	id, err := accountKey(d.db, sender)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	s := externalSession{
		Token:     "send-tok-" + sender,
		Refresh:   refresh,
		Client:    "11111111-2222-3333-4444-555555555555",
		Tenant:    "common",
		Sender:    sender,
		Mode:      "refresh",
		Transport: transport,
		Expires:   exp,
	}
	if err := d.storeLogin(context.Background(), id, sender, s.Client, s.Tenant, "refresh", savedLogin{External: &s, Expires: exp}, true); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestExtractVerificationCode(t *testing.T) {
	cases := []struct {
		subject, text, want string
	}{
		{"登录验证码", "您好，您的验证码是 482910，5分钟内有效。", "482910"},
		{"Security Alert", "Your Microsoft security code is: 739104. Do not share it.", "739104"},
		{"Verify your account", "Please use OTP: 9152 to continue.", "9152"},
		{"[GitHub] Please verify your device", "Verification code\n\n604819\n\nExpires in 15 minutes.", "604819"},
		{"2026 年度账单通知", "感谢您在 2026 年的支持，祝您新年快乐！", ""},
	}
	for _, tc := range cases {
		if got := extractVerificationCode(tc.subject, tc.text); got != tc.want {
			t.Fatalf("extractVerificationCode(%q, %q) = %q, want %q", tc.subject, tc.text, got, tc.want)
		}
	}
}

func TestInboxOutlookRESTAndCodeExtraction(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()
	accID := seedOAuthAccount(t, d, "alice@outlook.com", "outlook", "rt-alice-1")

	var tokenCalls int32
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Host, "login.microsoftonline.com"):
			atomic.AddInt32(&tokenCalls, 1)
			rawBody, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(rawBody), "Mail.Read") {
				return jsonHTTPResp(400, map[string]any{"error": "invalid_scope"}), nil
			}
			return jsonHTTPResp(200, map[string]any{
				"access_token":  "read-tok-alice",
				"refresh_token": "rt-alice-2",
				"expires_in":    3600,
				"token_type":    "Bearer",
				"scope":         outlookReadScopes,
			}), nil
		case strings.Contains(r.URL.String(), "/api/v2.0/me/mailfolders/Inbox/messages"):
			if r.Header.Get("Authorization") != "Bearer read-tok-alice" {
				return jsonHTTPResp(401, map[string]any{"error": "unauthorized"}), nil
			}
			return jsonHTTPResp(200, map[string]any{
				"value": []map[string]any{
					{
						"Id":               "msg-outlook-1",
						"Subject":          "您的登录验证码",
						"BodyPreview":      "本次登录验证码为 839201，请勿泄露。",
						"ReceivedDateTime": "2026-12-23T10:00:00Z",
						"IsRead":           false,
						"HasAttachments":   false,
						"From":             map[string]any{"EmailAddress": map[string]any{"Name": "安全中心", "Address": "noreply@service.test"}},
						"ToRecipients":     []map[string]any{{"EmailAddress": map[string]any{"Address": "alice@outlook.com"}}},
					},
				},
			}), nil
		case strings.Contains(r.URL.String(), "/api/v2.0/me/messages/msg-outlook-1"):
			return jsonHTTPResp(200, map[string]any{
				"Id":               "msg-outlook-1",
				"Subject":          "您的登录验证码",
				"BodyPreview":      "本次登录验证码为 839201，请勿泄露。",
				"ReceivedDateTime": "2026-12-23T10:00:00Z",
				"IsRead":           false,
				"Body": map[string]any{
					"ContentType": "HTML",
					"Content":     "<div><p>尊敬的用户，您的验证码是 <strong>839201</strong>，5 分钟内有效。</p></div>",
				},
			}), nil
		default:
			return jsonHTTPResp(404, map[string]any{"error": "not found"}), nil
		}
	})
	d.transport = mockRT
	d.identityTransport = mockRT

	res, err := d.syncInboxAccount(ctx, inboxRequest{AccountID: accID, Folder: "inbox", Limit: 10})
	if err != nil {
		t.Fatalf("syncInboxAccount failed: %v", err)
	}
	if res["protocol"] != "outlook" || res["fetched"] != 1 {
		t.Fatalf("unexpected sync result: %+v", res)
	}

	listedRaw, err := d.listInboxMessages(inboxRequest{AccountID: accID, Folder: "inbox", Query: "839201"})
	if err != nil {
		t.Fatalf("listInboxMessages failed: %v", err)
	}
	listed := listedRaw.(map[string]any)
	msgs := listed["items"].([]inboxMessageSummary)
	if len(msgs) != 1 || msgs[0].ExtractedCode != "839201" {
		t.Fatalf("expected 1 message with code 839201, got %+v", msgs)
	}

	detail, err := d.getInboxMessageDetail(ctx, msgs[0].ID, false)
	if err != nil {
		t.Fatalf("getInboxMessageDetail failed: %v", err)
	}
	if !strings.Contains(detail.BodyHTML, "839201") || !strings.Contains(detail.BodyText, "839201") || detail.ExtractedCode != "839201" {
		t.Fatalf("unexpected detail body: %+v", detail)
	}

	// Verify body is DPAPI-encrypted at rest (raw HTML must not appear in DB column).
	var rawBlob []byte
	if err := d.db.QueryRow("SELECT body_html FROM inbox_messages WHERE id=?", msgs[0].ID).Scan(&rawBlob); err != nil {
		t.Fatal(err)
	}
	if len(rawBlob) == 0 || strings.Contains(string(rawBlob), "839201") {
		t.Fatalf("expected DPAPI-encrypted body_html blob, got plaintext/empty")
	}

	// Token cache hit: second sync must reuse cached read token without calling token endpoint again.
	if _, err := d.syncInboxAccount(ctx, inboxRequest{AccountID: accID, Folder: "inbox", Limit: 10}); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&tokenCalls) != 1 {
		t.Fatalf("expected cached read token (1 token call), got %d", tokenCalls)
	}
}

func TestInboxGraphBatchConcurrency(t *testing.T) {
	d := testDesk(t)
	for i := range 12 {
		seedOAuthAccount(t, d, fmt.Sprintf("user%02d@example.com", i), "graph", fmt.Sprintf("rt-%d", i))
	}
	var active, peak int32
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "login.microsoftonline.com") {
			return jsonHTTPResp(200, map[string]any{
				"access_token": "graph-read-tok",
				"expires_in":   3600,
				"token_type":   "Bearer",
				"scope":        graphReadScopes,
			}), nil
		}
		if strings.Contains(r.URL.String(), "graph.microsoft.com/v1.0/me/mailFolders/inbox/messages") {
			cur := atomic.AddInt32(&active, 1)
			for {
				prev := atomic.LoadInt32(&peak)
				if cur <= prev || atomic.CompareAndSwapInt32(&peak, prev, cur) {
					break
				}
			}
			time.Sleep(45 * time.Millisecond)
			atomic.AddInt32(&active, -1)
			return jsonHTTPResp(200, map[string]any{
				"value": []map[string]any{
					{
						"id":               "g-1",
						"subject":          "Graph 通知",
						"bodyPreview":      "动态码 552211",
						"receivedDateTime": "2026-12-23T11:00:00Z",
						"isRead":           false,
						"from":             map[string]any{"emailAddress": map[string]any{"name": "Bot", "address": "bot@test.example"}},
					},
				},
			}), nil
		}
		return jsonHTTPResp(404, nil), nil
	})
	d.transport = mockRT
	d.identityTransport = mockRT

	snap, err := d.startInboxBatchSync(inboxRequest{Folder: "inbox", Limit: 5, Concurrency: 6})
	if err != nil {
		t.Fatalf("startInboxBatchSync failed: %v", err)
	}
	if snap.Total != 12 || snap.Concurrency != 6 {
		t.Fatalf("unexpected initial snapshot: %+v", snap)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s := d.inboxBatchStatus()
		if !s.Running {
			if s.Succeeded != 12 || s.Failed != 0 || s.MessagesFetched != 12 {
				t.Fatalf("unexpected final sync snapshot: %+v", s)
			}
			if atomic.LoadInt32(&peak) < 3 {
				t.Fatalf("expected parallel inbox sync (peak >= 3), got %d", peak)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for batch inbox sync")
}

func startMockTLSIMAPServer(t *testing.T, expectedUser, expectedPass, expectedBearer string) (host string, port int, roots *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "imap.test.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"imap.test.local", "outlook.office365.com", "imap.qq.com"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	roots = x509.NewCertPool()
	parsedCert, _ := x509.ParseCertificate(der)
	roots.AddCert(parsedCert)

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	rawHeader := "From: =?UTF-8?B?5a6J5YWo5Lit5b+D?= <sec@test.local>\r\n" +
		"To: " + expectedUser + "\r\n" +
		"Subject: =?UTF-8?B?6aqM6K+B56CB6YCa55+l?=\r\n" +
		"Date: Wed, 23 Dec 2026 12:00:00 +0000\r\n" +
		"Content-Type: multipart/alternative; boundary=\"b1\"\r\n"
	rawFull := rawHeader + "\r\n--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n您的安全验证码：661188，10分钟有效。\r\n--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>您的安全验证码：<b>661188</b></p>\r\n--b1--\r\n"

	go func() {
		for {
			conn, e := ln.Accept()
			if e != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				w := bufio.NewWriter(c)
				write := func(s string) {
					_, _ = w.WriteString(s)
					_ = w.Flush()
				}
				write("* OK Mock IMAP4rev1 ready\r\n")
				for {
					line, e := r.ReadString('\n')
					if e != nil {
						return
					}
					line = strings.TrimSpace(line)
					parts := strings.SplitN(line, " ", 3)
					if len(parts) < 2 {
						return
					}
					tag, cmd := parts[0], strings.ToUpper(parts[1])
					rest := ""
					if len(parts) == 3 {
						rest = parts[2]
					}
					switch cmd {
					case "AUTHENTICATE":
						want := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", expectedUser, expectedBearer)))
						if expectedBearer != "" && strings.Contains(rest, want) {
							write(tag + " OK AUTHENTICATE completed\r\n")
						} else {
							write(tag + " NO auth failed\r\n")
						}
					case "LOGIN":
						if expectedPass != "" && strings.Contains(rest, expectedUser) && strings.Contains(rest, expectedPass) {
							write(tag + " OK LOGIN completed\r\n")
						} else {
							write(tag + " NO login failed\r\n")
						}
					case "ID":
						write(tag + " OK ID completed\r\n")
					case "EXAMINE", "SELECT":
						write("* 1 EXISTS\r\n" + tag + " OK [READ-ONLY] EXAMINE completed\r\n")
					case "UID":
						upperRest := strings.ToUpper(rest)
						if strings.HasPrefix(upperRest, "SEARCH") {
							write("* SEARCH 42\r\n" + tag + " OK SEARCH completed\r\n")
						} else if strings.Contains(upperRest, "BODY.PEEK[]") {
							write(fmt.Sprintf("* 1 FETCH (UID 42 FLAGS () INTERNALDATE \"23-Dec-2026 12:00:00 +0000\" BODY[] {%d}\r\n%s)\r\n%s OK FETCH completed\r\n", len(rawFull), rawFull, tag))
						} else {
							write(fmt.Sprintf("* 1 FETCH (UID 42 FLAGS () INTERNALDATE \"23-Dec-2026 12:00:00 +0000\" BODY[HEADER.FIELDS (FROM TO SUBJECT DATE MESSAGE-ID CONTENT-TYPE)] {%d}\r\n%s)\r\n%s OK FETCH completed\r\n", len(rawHeader), rawHeader, tag))
						}
					case "LOGOUT":
						write("* BYE\r\n" + tag + " OK LOGOUT completed\r\n")
						return
					default:
						write(tag + " OK\r\n")
					}
				}
			}(conn)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, roots
}

func TestInboxIMAPTlsXOAUTH2FallbackAndSMTPLogin(t *testing.T) {
	// 1) Outlook refresh-token account where REST returns 403 -> automatically falls back to IMAP XOAUTH2.
	t.Run("XOAUTH2Fallback", func(t *testing.T) {
		d := testDesk(t)
		ctx := context.Background()
		accID := seedOAuthAccount(t, d, "imapuser@outlook.com", "outlook", "rt-imap")
		_, port, roots := startMockTLSIMAPServer(t, "imapuser@outlook.com", "", "imap-bearer-token")
		d.imapHostOverride = "127.0.0.1"
		d.imapPortOverride = port
		d.imapRoots = roots

		mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "login.microsoftonline.com") {
				raw, _ := io.ReadAll(r.Body)
				if strings.Contains(string(raw), "IMAP.AccessAsUser.All") {
					return jsonHTTPResp(200, map[string]any{
						"access_token": "imap-bearer-token",
						"expires_in":   3600,
						"token_type":   "Bearer",
					}), nil
				}
				return jsonHTTPResp(200, map[string]any{
					"access_token": "rest-tok",
					"expires_in":   3600,
					"token_type":   "Bearer",
				}), nil
			}
			// REST endpoints return 403 to trigger IMAP XOAUTH2 fallback.
			return jsonHTTPResp(403, map[string]any{"error": "forbidden"}), nil
		})
		d.transport = mockRT
		d.identityTransport = mockRT

		res, err := d.syncInboxAccount(ctx, inboxRequest{AccountID: accID, Folder: "inbox"})
		if err != nil {
			t.Fatalf("IMAP XOAUTH2 fallback failed: %v", err)
		}
		if res["protocol"] != "imap-xoauth2" || res["fetched"] != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
		msgs := d.listInboxMessagesOrFail(t, accID)
		if len(msgs) != 1 || msgs[0].Subject != "验证码通知" {
			t.Fatalf("decoded MIME subject mismatch: %+v", msgs)
		}
		detail, err := d.getInboxMessageDetail(ctx, msgs[0].ID, false)
		if err != nil {
			t.Fatalf("IMAP body fetch failed: %v", err)
		}
		if detail.ExtractedCode != "661188" || !strings.Contains(detail.BodyHTML, "661188") {
			t.Fatalf("unexpected IMAP body detail: %+v", detail)
		}
	})

	// 2) QQ SMTP account -> automatically connects over IMAP TLS + LOGIN.
	t.Run("SMTPAccountIMAPLogin", func(t *testing.T) {
		d := testDesk(t)
		ctx := context.Background()
		if _, err := addAddresses(d.db, action{Text: "10001@qq.com"}); err != nil {
			t.Fatal(err)
		}
		id, err := accountKey(d.db, "10001@qq.com")
		if err != nil {
			t.Fatal(err)
		}
		smtpCfg := smtpConfig{Provider: "qq", Sender: "10001@qq.com", Host: "smtp.qq.com", Port: 465, Username: "10001@qq.com", Password: "qq-auth-password", Security: "tls"}
		if err := d.storeLogin(ctx, id, smtpCfg.Sender, smtpRegistration, smtpRegistration, "smtp", savedLogin{SMTP: &smtpCfg}, true); err != nil {
			t.Fatal(err)
		}
		_, port, roots := startMockTLSIMAPServer(t, "10001@qq.com", "qq-auth-password", "")
		d.imapHostOverride = "127.0.0.1"
		d.imapPortOverride = port
		d.imapRoots = roots

		res, err := d.syncInboxAccount(ctx, inboxRequest{AccountID: id, Folder: "inbox"})
		if err != nil {
			t.Fatalf("SMTP->IMAP sync failed: %v", err)
		}
		if res["protocol"] != "imap-login" || res["fetched"] != 1 {
			t.Fatalf("unexpected SMTP->IMAP result: %+v", res)
		}
	})
}

func (d *desk) listInboxMessagesOrFail(t *testing.T, accID int64) []inboxMessageSummary {
	t.Helper()
	raw, err := d.listInboxMessages(inboxRequest{AccountID: accID, Folder: "inbox"})
	if err != nil {
		t.Fatal(err)
	}
	return raw.(map[string]any)["items"].([]inboxMessageSummary)
}
