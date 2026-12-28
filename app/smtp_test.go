package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func smtpTestConfig() smtpConfig {
	return smtpConfig{Provider: "custom", Sender: "author@example.org", Host: "smtp.example.org", Port: 465, Password: "local-fixture-only", Security: "tls"}
}

func smtpTestMail() item {
	return item{Kind: "draft", Sender: "author@example.org", Recipient: "reader@example.org", Subject: "每周进度", Body: "甲\n乙\r丙\r\n.丁", Format: "Text"}
}

func TestSMTPSettings(t *testing.T) {
	for _, tc := range []struct{ name, domain, server string }{
		{"qq", "qq.com", "smtp.qq.com"}, {"qq", "foxmail.com", "smtp.qq.com"},
		{"163", "163.com", "smtp.163.com"}, {"126", "126.com", "smtp.126.com"},
	} {
		q := smtpTestConfig()
		q.Provider, q.Sender = tc.name, "user@"+tc.domain
		q.Host, q.Port, q.Security = "unrelated.example.org", 2525, "starttls"
		got, err := validateSMTP(q)
		if err != nil || got.Host != tc.server || got.Security != "tls" || got.Port != 465 || got.Username != q.Sender {
			t.Fatal("preset settings failed")
		}
		q.Sender += ".invalid"
		if _, err = validateSMTP(q); err == nil {
			t.Fatal("preset accepted an unrelated mailbox")
		}
	}
	for _, host := range []string{"mail.local", "mail-1.example.org", "127.0.0.1", "::1", "2001:db8::1"} {
		q := smtpTestConfig()
		q.Host, q.Port, q.Security = host, 2525, "starttls"
		if _, err := validateSMTP(q); err != nil {
			t.Fatal("custom server validation failed")
		}
	}
	noDial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("invalid settings reached the network")
		return nil, errors.New("unexpected dial")
	}
	for _, host := range []string{"", "https://relay.example.org", "host:465", "host/path", "x@y", "bad..host", "-bad", "end-", "a b", "bad\nhost", "[::1]", "::1%zone", "256.0.1.2", strings.Repeat("x", 64) + ".example"} {
		q := smtpTestConfig()
		q.Host = host
		if smtpCheck(t.Context(), q, noDial) == nil {
			t.Fatal("invalid server accepted")
		}
	}
	for _, change := range []func(*smtpConfig){
		func(c *smtpConfig) { c.Provider = "other" }, func(c *smtpConfig) { c.Port = -1 },
		func(c *smtpConfig) { c.Port = 65536 }, func(c *smtpConfig) { c.Security = "plain" },
		func(c *smtpConfig) { c.Password = "" }, func(c *smtpConfig) { c.Password = "x\r\nx" },
		func(c *smtpConfig) { c.Password = strings.Repeat("a", 1025) }, func(c *smtpConfig) { c.Username = "other@example.org" },
		func(c *smtpConfig) { c.Sender = "author@example.org\r\nMAIL FROM:<other@example.org>" },
	} {
		q := smtpTestConfig()
		change(&q)
		if smtpCheck(t.Context(), q, noDial) == nil {
			t.Fatal("invalid settings accepted")
		}
	}
	for _, change := range []func(*item){
		func(m *item) { m.Sender = "different@example.org" }, func(m *item) { m.Subject = "x\nBcc: other@example.org" },
		func(m *item) { m.Recipient += ", second@example.org" }, func(m *item) { m.Recipient += "\r\nDATA" },
		func(m *item) { m.Format, m.Body = "HTML", "<script>bad()</script>" },
	} {
		m := smtpTestMail()
		change(&m)
		if submitSMTP(t.Context(), smtpTestConfig(), m, nil, noDial) == nil {
			t.Fatal("invalid message accepted")
		}
	}
	for _, name := range []string{"private\r\nBcc: recipient.txt", "private.exe", "../private.txt", "\xff.txt"} {
		err := submitSMTP(t.Context(), smtpTestConfig(), smtpTestMail(), []attachment{{Name: name, Content: []byte("test")}}, noDial)
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("invalid attachment or filename leaked")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if smtpCheck(ctx, smtpTestConfig(), noDial) == nil {
		t.Fatal("canceled check was treated as success")
	}
}

func TestSMTPMIME(t *testing.T) {
	m := smtpTestMail()
	m.Subject = strings.Repeat("进度 · ", 30) + "报告"
	for _, html := range []bool{false, true} {
		var files []attachment
		if html {
			m.Format, m.Body = "HTML", "<p>你好，<strong>世界</strong>。</p>"
			files = []attachment{{Name: "中文 报告.txt", Content: []byte(strings.Repeat("你好", 500))},
				{Name: "report.pdf", Content: []byte("%PDF-\x00\r\n.\r\n\xff")}}
		}
		wire, err := smtpMessage(m, files)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range bytes.Split(wire, []byte("\r\n")) {
			if bytes.ContainsAny(line, "\r\n") || len(line) > 998 {
				t.Fatal("unfolded or non-CRLF line")
			}
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal("MIME parse failed")
		}
		decoded, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || decoded != m.Subject || msg.Header.Get("Message-ID") == "" || msg.Header.Get("Date") == "" ||
			msg.Header.Get("Bcc") != "" || msg.Header.Get("Cc") != "" {
			t.Fatal("unexpected message headers")
		}
		for key, value := range map[string]string{"From": m.Sender, "To": m.Recipient} {
			list, err := msg.Header.AddressList(key)
			if err != nil || len(list) != 1 || list[0].Address != value {
				t.Fatal("unexpected mailbox header")
			}
		}
		check := func(r io.Reader, want []byte) {
			t.Helper()
			lines, err := io.ReadAll(r)
			if err != nil {
				t.Fatal("part read failed")
			}
			for _, line := range bytes.Split(lines, []byte("\r\n")) {
				if len(line) > 76 {
					t.Fatal("oversized base64 line")
				}
			}
			got, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(lines)))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatal("MIME data changed")
			}
		}
		kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal("invalid Content-Type")
		}
		if !html {
			if kind != "text/plain" || params["charset"] != "utf-8" || msg.Header.Get("Content-Transfer-Encoding") != "base64" {
				t.Fatal("plain text MIME headers")
			}
			check(msg.Body, []byte("甲\r\n乙\r\n丙\r\n.丁"))
			continue
		}
		if kind != "multipart/mixed" {
			t.Fatal("missing multipart envelope")
		}
		reader := multipart.NewReader(msg.Body, params["boundary"])
		body, err := reader.NextPart()
		if err != nil || body.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Fatal("missing HTML part")
		}
		check(body, []byte(m.Body))
		for _, f := range files {
			part, err := reader.NextPart()
			if err != nil || part.FileName() != f.Name || part.Header.Get("Content-Type") != fileTypes[extension(f.Name)] ||
				part.Header.Get("Content-Transfer-Encoding") != "base64" {
				t.Fatal("attachment metadata changed")
			}
			check(part, f.Content)
		}
		if _, err = reader.NextPart(); err != io.EOF {
			t.Fatal("unexpected multipart tail")
		}
	}
}

func smtpLoopbackCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{smtpTestConfig().Host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

// This fixture accepts exactly one connection and recognizes only the
// synthetic local identity. It never prints client commands or message bytes.
type smtpFixture struct {
	fail, auth                     string
	upgrade                        bool
	cancel                         context.CancelFunc
	greetings, auths, noops, mails int
	recipients, messages, quits    int
}

func (s *smtpFixture) serve(listener net.Listener, cert tls.Certificate) error {
	raw, err := listener.Accept()
	if err != nil {
		return errors.New("loopback connection missing")
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(4 * time.Second))
	var conn net.Conn = raw
	var rd *textproto.Reader
	secure := false
	start := func() error {
		config := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		if s.fail == "old-tls" {
			config.MinVersion, config.MaxVersion = tls.VersionTLS10, tls.VersionTLS11
		}
		tc := tls.Server(raw, config)
		if err := tc.Handshake(); err != nil {
			return err
		}
		secure, conn = true, tc
		rd = textproto.NewReader(bufio.NewReader(conn))
		return nil
	}
	if !s.upgrade {
		if err = start(); err != nil {
			if s.fail == "bad-cert" || s.fail == "wrong-host" || s.fail == "old-tls" {
				return nil
			}
			return errors.New("implicit TLS failed")
		}
	} else {
		rd = textproto.NewReader(bufio.NewReader(conn))
	}
	reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	reply("220 synthetic-private-banner")
	config := smtpTestConfig()
	for {
		line, err := rd.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) || strings.HasPrefix(s.fail, "cancel") || strings.HasPrefix(s.fail, "timeout") {
				return nil
			}
			return errors.New("unexpected read failure")
		}
		switch {
		case strings.HasPrefix(line, "EHLO "):
			s.greetings++
			if !secure {
				if s.fail == "no-starttls" {
					reply("250-server\r\n250 AUTH PLAIN")
				} else {
					reply("250-server\r\n250-AUTH PLAIN\r\n250 STARTTLS")
				}
			} else {
				reply("250-server\r\n250 AUTH " + s.auth)
			}
		case line == "STARTTLS" && !secure:
			reply("220 start")
			if err = start(); err != nil {
				if s.fail == "wrong-host" {
					return nil
				}
				return errors.New("STARTTLS failed")
			}
		case strings.HasPrefix(line, "AUTH "):
			s.auths++
			if !secure || s.auths != 1 {
				return errors.New("unencrypted or repeated AUTH")
			}
			switch {
			case s.auth == "LOGIN" && line == "AUTH LOGIN":
				for _, prompt := range []struct{ name, value string }{{"Username:", config.Sender}, {"Password:", config.Password}} {
					reply("334 " + base64.StdEncoding.EncodeToString([]byte(prompt.name)))
					got, err := rd.ReadLine()
					if err != nil || got != base64.StdEncoding.EncodeToString([]byte(prompt.value)) {
						return errors.New("unexpected LOGIN response")
					}
				}
			case strings.HasPrefix(s.auth, "PLAIN") && line == "AUTH PLAIN "+base64.StdEncoding.EncodeToString([]byte("\x00"+config.Sender+"\x00"+config.Password)):
			default:
				return errors.New("unexpected AUTH exchange")
			}
			if s.fail == "auth" {
				reply("535 synthetic-private-banner " + config.Password)
			} else {
				reply("235 signed in")
			}
		case line == "*":
			reply("501 canceled")
		case line == "NOOP":
			s.noops++
			switch s.fail {
			case "cancel-before":
				s.cancel()
			case "timeout-before":
				// Wait for the client's deadline to close the connection.
			default:
				reply("250 ok")
			}
		case line == "MAIL FROM:<"+config.Sender+">":
			s.mails++
			reply("250 sender ok")
		case line == "RCPT TO:<"+smtpTestMail().Recipient+">":
			s.recipients++
			switch s.fail {
			case "recipient":
				reply("550 synthetic-private-banner")
			case "throttle":
				reply("450 synthetic-private-banner")
			default:
				reply("250 recipient ok")
			}
		case line == "DATA":
			if s.fail == "data-refused" {
				reply("554 synthetic-private-banner")
				continue
			}
			reply("354 send")
			body, err := rd.ReadDotBytes()
			if err != nil || !bytes.Contains(body, []byte("MIME-Version: 1.0")) || bytes.Contains(body, []byte(config.Password)) {
				return errors.New("invalid or incomplete MIME transfer")
			}
			s.messages++
			switch s.fail {
			case "lost-ack":
				return nil
			case "refused-ack":
				reply("554 synthetic-private-banner")
			case "cancel-after":
				s.cancel()
			case "timeout-after":
			default:
				reply("250 accepted")
			}
		case line == "QUIT":
			s.quits++
			if s.fail != "quit" {
				reply("221 goodbye")
			}
			return nil
		default:
			return errors.New("unexpected SMTP command")
		}
	}
}

func TestSMTPWire(t *testing.T) {
	cert, roots := smtpLoopbackCert(t)
	for _, tc := range []struct {
		name, security, auth, fail, state string
		check                             bool
	}{
		{"tls-check", "tls", "PLAIN LOGIN", "", "accepted", true},
		{"starttls-check", "starttls", "LOGIN", "", "accepted", true},
		{"tls-submit", "tls", "LOGIN", "", "accepted", false},
		{"starttls-submit", "starttls", "PLAIN", "", "accepted", false},
		{"quit-disconnect", "tls", "PLAIN", "quit", "accepted", false},
		{"no-downgrade", "starttls", "PLAIN", "no-starttls", "rejected", true},
		{"bad-certificate", "tls", "PLAIN", "bad-cert", "unsent", true},
		{"bad-name", "starttls", "PLAIN", "wrong-host", "unsent", true},
		{"tls11", "tls", "PLAIN", "old-tls", "unsent", true},
		{"unsupported-auth", "tls", "EXTERNAL", "unsupported", "rejected", true},
		{"auth-535", "tls", "PLAIN LOGIN", "auth", "unauthorized", true},
		{"rcpt-550", "tls", "PLAIN", "recipient", "rejected", false},
		{"rcpt-450", "tls", "PLAIN", "throttle", "throttled", false},
		{"data-554", "tls", "PLAIN", "data-refused", "rejected", false},
		{"final-554", "tls", "PLAIN", "refused-ack", "rejected", false},
		{"disconnect-after-data", "tls", "PLAIN", "lost-ack", "unknown", false},
		{"cancel-before", "tls", "PLAIN", "cancel-before", "unsent", true},
		{"cancel-after", "tls", "PLAIN", "cancel-after", "unknown", false},
		{"timeout-before", "tls", "PLAIN", "timeout-before", "unsent", true},
		{"timeout-after", "tls", "PLAIN", "timeout-after", "unknown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			timeout := 3 * time.Second
			if strings.HasPrefix(tc.fail, "timeout") {
				timeout = 400 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			server := smtpFixture{fail: tc.fail, auth: tc.auth, upgrade: tc.security == "starttls", cancel: cancel}
			done := make(chan error, 1)
			go func() { done <- server.serve(listener, cert) }()
			q := smtpTestConfig()
			if server.upgrade {
				q.Port, q.Security = 587, tc.security
			}
			if tc.fail == "wrong-host" {
				q.Host = "different.example.org"
			}
			dials := 0
			dial := func(ctx context.Context, network, target string) (net.Conn, error) {
				dials++
				if network != "tcp" || target != fmt.Sprintf("%s:%d", q.Host, q.Port) || dials != 1 {
					return nil, errors.New("unexpected network call")
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp4", listener.Addr().String())
			}
			switch {
			case tc.fail == "bad-cert":
				err = smtpCheck(ctx, q, dial)
			case tc.check:
				err = smtpExchange(ctx, q, nil, nil, dial, roots)
			default:
				m := smtpTestMail()
				err = smtpExchange(ctx, q, &m, nil, dial, roots)
			}
			listener.Close()
			if serverErr := <-done; serverErr != nil {
				t.Fatal(serverErr)
			}
			if dials != 1 || deliveryState(err) != tc.state {
				t.Fatalf("unexpected dials=%d state=%s", dials, deliveryState(err))
			}
			if err != nil && (strings.Contains(err.Error(), "synthetic") || strings.Contains(err.Error(), q.Password) || strings.Contains(err.Error(), "@")) {
				t.Fatal("SMTP error disclosed private data")
			}
			if tc.check && (server.mails != 0 || server.recipients != 0 || server.messages != 0) {
				t.Fatal("account check attempted delivery")
			}
			if tc.state == "accepted" {
				wantHello := 1
				if server.upgrade {
					wantHello = 2
				}
				if server.greetings != wantHello || server.auths != 1 || server.quits != 1 ||
					(tc.check && server.noops != 1) || (!tc.check && (server.mails != 1 || server.recipients != 1 || server.messages != 1)) {
					t.Fatal("unexpected successful SMTP transaction")
				}
			}
			if tc.state == "unknown" && server.messages != 1 {
				t.Fatal("uncertain result must not trigger a second submission")
			}
		})
	}
}
