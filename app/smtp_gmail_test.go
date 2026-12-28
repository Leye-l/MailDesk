package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestSMTPGmailPresetDomainAndEndpoint(t *testing.T) {
	for _, domain := range []string{"gmail.com", "googlemail.com", "GMAIL.COM"} {
		t.Run(domain, func(t *testing.T) {
			q := smtpTestConfig()
			q.Provider, q.Sender = "GMAIL", "author@"+domain
			q.Host, q.Port, q.Security = "untrusted.example.org", 25, "plain"
			got, err := validateSMTP(q)
			if err != nil || got.Provider != "gmail" || got.Host != "smtp.gmail.com" || got.Port != 465 || got.Security != "tls" || got.Username != q.Sender {
				t.Fatalf("Gmail preset mismatch: host=%q port=%d security=%q error=%v", got.Host, got.Port, got.Security, err)
			}
		})
	}
	for _, sender := range []string{"author@example.org", "author@gmail.com.invalid", "author@sub.gmail.com", "author@notgooglemail.com"} {
		q := smtpTestConfig()
		q.Provider, q.Sender = "gmail", sender
		if _, err := validateSMTP(q); err == nil {
			t.Fatal("Gmail preset accepted an unrelated address")
		}
	}
	q := smtpTestConfig()
	q.Provider, q.Sender, q.Username = "gmail", "author@gmail.com", "other@gmail.com"
	called := false
	dial := func(context.Context, string, string) (net.Conn, error) {
		called = true
		return nil, errors.New("not expected")
	}
	if err := smtpCheck(t.Context(), q, dial); err == nil || called {
		t.Fatal("mismatched Gmail identity reached a network dial")
	}
	custom, err := validateSMTP(smtpConfig{Provider: "custom", Sender: "author@workspace.example.org", Host: "smtp.gmail.com", Port: 587, Security: "starttls", Password: "SYNTHETIC-GOOGLE-APP-CODE"})
	if err != nil || custom.Host != "smtp.gmail.com" || custom.Port != 587 || custom.Security != "starttls" {
		t.Fatal("custom Google Workspace SMTP path changed")
	}
}

func TestSMTPGmailConnectionFailurePreservesConfiguration(t *testing.T) {
	d := testDesk(t)
	const sender = "author@gmail.com"
	const originalCode = "SYNTHETIC_GOOGLE_ORIGINAL"
	const replacementCode = "SYNTHETIC_GOOGLE_REPLACEMENT"
	checks := 0
	d.smtpExchange = func(ctx context.Context, q smtpConfig, mail *item, files []attachment) error {
		checks++
		if mail != nil || len(files) != 0 {
			t.Fatal("Gmail setup submitted a message")
		}
		if q.Host != "smtp.gmail.com" || q.Port != 465 || q.Security != "tls" || q.Sender != sender || q.Username != sender {
			t.Fatal("Gmail setup did not use the fixed endpoint and mailbox")
		}
		if q.Password == replacementCode {
			return &deliveryError{"unauthorized", "Synthetic authentication rejection"}
		}
		if q.Password != originalCode {
			t.Fatal("unexpected synthetic code")
		}
		return ctx.Err()
	}
	request := apiRequest{SMTP: smtpConfig{Provider: "gmail", Sender: sender, Password: originalCode}}
	if _, err := d.api(t.Context(), "connectSMTP", request); err != nil {
		t.Fatal(err)
	}
	var account item
	account.Kind = "account"
	if err := d.db.QueryRow("SELECT id,sender,updated FROM items WHERE kind='account' AND sender=?", sender).Scan(&account.ID, &account.Sender, &account.Updated); err != nil {
		t.Fatal(err)
	}
	settings, err := d.api(t.Context(), "smtpSettings", apiRequest{action: action{Item: account}})
	if err != nil {
		t.Fatal(err)
	}
	public := settings.(smtpPublic)
	if public.Provider != "gmail" || public.Host != "smtp.gmail.com" || !public.Configured {
		t.Fatal("Gmail public settings missing preset")
	}
	request.Item, request.SMTP.Password = account, replacementCode
	if _, err = d.api(t.Context(), "connectSMTP", request); err == nil {
		t.Fatal("rejected code was saved")
	}
	stored, id, err := d.smtpLogin(sender)
	if err != nil || stored == nil || id != account.ID || stored.Password != originalCode {
		t.Fatal("failed replacement changed the prior Gmail configuration")
	}
	var updated string
	if err = d.db.QueryRow("SELECT updated FROM items WHERE id=?", account.ID).Scan(&updated); err != nil || updated != account.Updated {
		t.Fatal("failed replacement changed account revision")
	}
	if checks != 2 {
		t.Fatal("unexpected Gmail check count")
	}
	raw, err := json.Marshal(public)
	if err != nil || strings.Contains(strings.ToLower(string(raw)), "password") || strings.Contains(string(raw), originalCode) || strings.Contains(string(raw), replacementCode) {
		t.Fatal("public settings exposed a synthetic secret or password field")
	}
}
