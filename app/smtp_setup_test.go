//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func smtpSetupSafe(t *testing.T, result smtpSetupStatus) {
	t.Helper()
	b, err := json.Marshal(result)
	if err != nil || bytes.Contains(b, []byte(smtpStoreCode)) || bytes.Contains(b, []byte("SYNTHETIC_ACCESS")) || bytes.Contains(b, []byte("\"password\"")) || bytes.Contains(b, []byte("\"token\"")) {
		t.Fatal("SMTP setup metadata exposed private fields")
	}
}

func TestSMTPSetupPresetAndMissingConfig(t *testing.T) {
	for _, tc := range []struct{ sender, provider, host, help string }{
		{"a@QQ.COM", "qq", "smtp.qq.com", "https://service.mail.qq.com/"},
		{"a@foxmail.com", "qq", "smtp.qq.com", "https://service.mail.qq.com/"},
		{"a@googlemail.com", "gmail", "smtp.gmail.com", "https://support.google.com/accounts/answer/185833?hl=zh-Hans"},
		{"a@163.com", "163", "smtp.163.com", "https://help.mail.163.com/"},
		{"a@126.com", "126", "smtp.126.com", "https://help.mail.163.com/"},
		{"a@gmail.com.evil.example", "custom", "", ""},
	} {
		r := smtpSetupPreset(tc.sender)
		if r.Provider != tc.provider || r.Host != tc.host || r.HelpURL != tc.help || r.Status != "not_configured" || !r.ActionRequired || r.Configured || len(r.Steps) == 0 {
			t.Fatalf("unexpected preset for %s: %+v", tc.sender, r)
		}
	}
	f := smtpStoreFixture(t)
	f.ok("add", apiRequest{action: action{Text: smtpStoreSender}})
	account := listedV3(t, f.d.db, "account")[0]
	for _, check := range []bool{false, true} {
		var result smtpSetupStatus
		var err error
		if check {
			result, err = f.d.smtpSetupCheck(t.Context(), account)
		} else {
			result, err = f.d.smtpSetupInfo(account)
		}
		if err != nil || result.Status != "not_configured" || result.Configured || f.checks != 0 || f.submits != 0 {
			t.Fatalf("missing configuration triggered network or claimed ready: %+v %v", result, err)
		}
		smtpSetupSafe(t, result)
	}
	bad := account
	bad.Updated = "stale"
	if _, err := f.d.smtpSetupCheck(t.Context(), bad); err == nil || f.checks != 0 {
		t.Fatal("stale account connected to SMTP")
	}
}

func TestSMTPSetupExplicitCheckNoMailAndReadOnlyInfo(t *testing.T) {
	for _, persisted := range []bool{false, true} {
		t.Run(map[bool]string{false: "session", true: "device"}[persisted], func(t *testing.T) {
			f := smtpStoreFixture(t)
			account := f.connect(persisted)
			before, err := f.d.smtpSettings(account)
			if err != nil {
				t.Fatal(err)
			}
			var oldCheck string
			if err = f.d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=?", account.ID).Scan(&oldCheck); err != nil {
				t.Fatal(err)
			}
			result, err := f.d.smtpSetupInfo(account)
			if err != nil || result.Status != "configured" || result.CheckedAt != "" || result.LastChecked != oldCheck || result.Persisted != persisted || f.checks != 1 {
				t.Fatalf("info did network or claimed a fresh check: %+v %v", result, err)
			}
			result, err = f.d.smtpSetupCheck(t.Context(), account)
			if err != nil || result.Status != "ready" || result.ActionRequired || result.CheckedAt == "" || f.checks != 2 || f.submits != 0 {
				t.Fatalf("explicit connection check failed: %+v %v", result, err)
			}
			after, err := f.d.smtpSettings(account)
			if err != nil || before != after || len(listedV3(t, f.d.db, "log")) != 0 {
				t.Fatal("check modified configuration or created mail history")
			}
			smtpSetupSafe(t, result)
		})
	}
}

func TestSMTPSetupFailureAndRetry(t *testing.T) {
	f := smtpStoreFixture(t)
	account := f.connect(false)
	f.checkErr = &deliveryError{"unauthorized", "REMOTE " + smtpStoreCode}
	r, err := f.d.smtpSetupCheck(t.Context(), account)
	if err != nil || r.Status != "provider_action_required" || !r.ActionRequired || f.submits != 0 {
		t.Fatalf("auth failure not actionable: %+v %v", r, err)
	}
	smtpSetupSafe(t, r)
	r, err = f.d.smtpSetupInfo(account)
	if err != nil || r.Status != "provider_action_required" {
		t.Fatal("reauth state not retained", err)
	}
	f.checkErr = errors.New("REMOTE " + smtpStoreCode)
	r, err = f.d.smtpSetupCheck(t.Context(), account)
	if err != nil || r.Status != "check_failed" || r.ActionRequired || strings.Contains(r.Message, smtpStoreCode) {
		t.Fatal("transient failure leaked a remote error or enabled service", err)
	}
	f.checkErr = nil
	r, err = f.d.smtpSetupCheck(t.Context(), account)
	if err != nil || r.Status != "ready" {
		t.Fatal("explicit retry did not clear SMTP reauth", err)
	}
}

func TestSMTPSetupCASAndMutualExclusion(t *testing.T) {
	for _, change := range []string{"account", "credential", "remove", "persisted_credential", "persisted_remove"} {
		t.Run(change, func(t *testing.T) {
			f := smtpStoreFixture(t)
			account := f.connect(strings.HasPrefix(change, "persisted_"))
			f.d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error {
				switch change {
				case "account":
					_, err := f.d.db.Exec("UPDATE items SET updated=? WHERE id=?", nextRevision(account.Updated), account.ID)
					if err != nil {
						t.Fatal(err)
					}
				case "credential":
					f.d.mu.Lock()
					v := f.d.volatile[account.ID]
					copy := *v.Content.SMTP
					copy.Password = "replacement-code"
					v.Content.SMTP = &copy
					f.d.volatile[account.ID] = v
					f.d.mu.Unlock()
				case "remove":
					f.d.mu.Lock()
					delete(f.d.volatile, account.ID)
					f.d.mu.Unlock()
				case "persisted_credential":
					q := smtpStoreConnect(true).SMTP
					q.Password = "replacement-code"
					q, err := validateSMTP(q)
					if err != nil {
						t.Fatal(err)
					}
					if err = f.d.storeLogin(t.Context(), account.ID, account.Sender, smtpRegistration, smtpRegistration, "smtp", savedLogin{SMTP: &q}, true); err != nil {
						t.Fatal(err)
					}
				case "persisted_remove":
					if _, err := f.d.db.Exec("DELETE FROM auth_sessions WHERE account_id=?", account.ID); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			}
			if _, err := f.d.smtpSetupCheck(t.Context(), account); !errors.Is(err, errManagedAccountChanged) {
				t.Fatal("in-flight changed identity was marked ready", err)
			}
		})
	}
	f := smtpStoreFixture(t)
	account := f.connect(false)
	if err := f.d.beginAuth(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.smtpSetupCheck(t.Context(), account); err == nil || f.checks != 1 {
		t.Fatal("setup bypassed login/send mutual exclusion")
	}
	f.d.endAuth()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.d.smtpSetupCheck(ctx, account); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled check did not stop", err)
	}
	stopping, stop := context.WithCancel(t.Context())
	f.d.stopping = stopping
	f.d.smtpExchange = func(ctx context.Context, _ smtpConfig, _ *item, _ []attachment) error {
		stop()
		<-ctx.Done()
		return ctx.Err()
	}
	if _, err := f.d.smtpSetupCheck(t.Context(), account); !errors.Is(err, context.Canceled) {
		t.Fatal("application shutdown did not cancel SMTP check", err)
	}
}

func TestSMTPSetupMicrosoftChannelDoesNotRequireSMTP(t *testing.T) {
	for _, mode := range []string{"refresh", "access", "msal"} {
		for _, channel := range []string{"graph", "outlook"} {
			t.Run(mode+"_"+channel, func(t *testing.T) {
				f := smtpStoreFixture(t)
				f.ok("add", apiRequest{action: action{Text: smtpStoreSender}})
				account := listedV3(t, f.d.db, "account")[0]
				content := savedLogin{Expires: time.Now().Add(time.Hour)}
				if mode == "msal" {
					content.SDK = []byte("synthetic cache")
				} else {
					content.External = &externalSession{Mode: mode, Sender: account.Sender, Token: "SYNTHETIC_ACCESS", Transport: channel, Expires: content.Expires}
					if mode == "refresh" {
						content.External.Refresh = "SYNTHETIC_REFRESH"
					}
				}
				app, _ := readClientID(f.d.db)
				tenant, _ := readDirectory(f.d.db)
				if err := f.d.storeLogin(t.Context(), account.ID, account.Sender, app, tenant, mode, content, false); err != nil {
					t.Fatal(err)
				}
				r, err := f.d.smtpSetupCheck(t.Context(), account)
				if err != nil || r.Status != "not_required" || r.Configured || f.checks != 0 || f.submits != 0 || r.ChannelVerified != (mode != "access") {
					t.Fatalf("Microsoft channel probed/converted to SMTP or overclaimed: %+v %v", r, err)
				}
				smtpSetupSafe(t, r)
			})
		}
	}
}
