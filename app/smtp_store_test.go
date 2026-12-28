//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

// These are test-only markers. All requests use a temporary database and an
// in-process SMTP exchange; even an unintended transport change must stay offline.
const smtpStoreCode = "fake-test-code"
const smtpStoreSender = "user@qq.com"

type smtpStoreRig struct {
	t                   *testing.T
	d                   *desk
	expectedCode        string
	checks, submits     int
	checkErr, submitErr error
	duringSubmit        func()
}

func smtpStoreFixture(t *testing.T) *smtpStoreRig {
	t.Helper()
	f := &smtpStoreRig{t: t, d: testDesk(t), expectedCode: smtpStoreCode}
	f.d.smtpDial = func(context.Context, string, string) (net.Conn, error) {
		t.Error("unexpected SMTP dial")
		return nil, errors.New("offline test")
	}
	f.d.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected HTTP request")
		return nil, errors.New("offline test")
	})
	f.d.identityTransport = f.d.transport
	f.d.smtpExchange = func(ctx context.Context, q smtpConfig, mail *item, files []attachment) error {
		if q.Sender != smtpStoreSender || q.Username != smtpStoreSender || q.Password != f.expectedCode ||
			q.Host != "smtp.qq.com" || q.Port != 465 || q.Security != "tls" {
			t.Fatal("unexpected SMTP identity or server in offline exchange")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if mail == nil {
			f.checks++
			if len(files) != 0 {
				t.Fatal("attachments supplied during verification")
			}
			return f.checkErr
		}
		f.submits++
		if mail.Sender != smtpStoreSender || mail.Recipient != "reader@example.org" ||
			mail.Body != "offline draft" || len(files) != 1 || string(files[0].Content) != "sample" {
			t.Fatal("submitted content differs from the approved draft")
		}
		if f.duringSubmit != nil {
			f.duringSubmit()
		}
		return f.submitErr
	}
	t.Cleanup(func() {
		f.d.mu.Lock()
		defer f.d.mu.Unlock()
		if p := f.d.pending; p != nil && p.timer != nil {
			p.timer.Stop()
		}
	})
	// testDesk registers an app by default. SMTP must not depend on that ID.
	f.ok("config", apiRequest{})
	if id, err := readClientID(f.d.db); err != nil || id != "" {
		t.Fatal("test still has a Microsoft registration")
	}
	return f
}

func (f *smtpStoreRig) call(op string, req apiRequest) (any, error) {
	f.t.Helper()
	result, err := f.d.api(f.t.Context(), op, req)
	raw, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		f.t.Fatal(marshalErr)
	}
	if bytes.Contains(raw, []byte(smtpStoreCode)) || bytes.Contains(bytes.ToLower(raw), []byte("\"password\"")) ||
		(err != nil && strings.Contains(err.Error(), smtpStoreCode)) {
		f.t.Fatalf("%s exposed an SMTP secret or password field", op)
	}
	return result, err
}

func (f *smtpStoreRig) ok(op string, req apiRequest) any {
	f.t.Helper()
	result, err := f.call(op, req)
	if err != nil {
		f.t.Fatalf("%s: %v", op, err)
	}
	return result
}

func (f *smtpStoreRig) reject(op string, req apiRequest) error {
	f.t.Helper()
	_, err := f.call(op, req)
	if err == nil {
		f.t.Fatalf("%s should have been rejected", op)
	}
	return err
}

func smtpStoreConnect(remember bool) apiRequest {
	return apiRequest{action: action{Remember: remember}, SMTP: smtpConfig{
		Provider: "qq", Sender: smtpStoreSender, Password: smtpStoreCode,
	}}
}

func (f *smtpStoreRig) connect(remember bool) item {
	f.t.Helper()
	res := f.ok("connectSMTP", smtpStoreConnect(remember)).(map[string]any)
	if res["sender"] != smtpStoreSender || res["persisted"] != remember || f.checks != 1 || f.submits != 0 {
		f.t.Fatal("connect did not perform exactly one identity check")
	}
	if len(listedV3(f.t, f.d.db, "log")) != 0 {
		f.t.Fatal("connect created a delivery log")
	}
	accounts := listedV3(f.t, f.d.db, "account")
	if len(accounts) != 1 || accounts[0].Sender != smtpStoreSender {
		f.t.Fatal("wrong saved account")
	}
	return accounts[0]
}

// Preserve only the test database and network guards, not volatile logins.
func (f *smtpStoreRig) restart() {
	f.d = &desk{
		db: f.d.db, smtpExchange: f.d.smtpExchange, smtpDial: f.d.smtpDial,
		transport: f.d.transport, identityTransport: f.d.identityTransport,
	}
}

func (f *smtpStoreRig) checkStorage(id int64, disk, memory bool) {
	f.t.Helper()
	var stored bool
	err := f.d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE account_id=?)", id).Scan(&stored)
	if err != nil {
		f.t.Fatal(err)
	}
	f.d.mu.Lock()
	_, volatile := f.d.volatile[id]
	f.d.mu.Unlock()
	if stored != disk || volatile != memory {
		f.t.Fatalf("login storage: disk=%t, memory=%t", stored, volatile)
	}
}

func (f *smtpStoreRig) payload(id int64) []byte {
	f.t.Helper()
	var payload []byte
	if err := f.d.db.QueryRow("SELECT payload FROM auth_sessions WHERE account_id=?", id).Scan(&payload); err != nil {
		f.t.Fatal(err)
	}
	if len(payload) == 0 || bytes.Contains(payload, []byte(smtpStoreCode)) {
		f.t.Fatal("unprotected account payload")
	}
	return payload
}

func TestSMTPStoreProtectedSettings(t *testing.T) {
	f := smtpStoreFixture(t)
	account := f.connect(true)
	f.checkStorage(account.ID, true, false)
	f.payload(account.ID)
	// Check all SQLite pages, not only the session column. testDesk owns this
	// database directory and removes it at the end of this test.
	var path string
	if err := f.d.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-journal"} {
		b, err := os.ReadFile(path + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(smtpStoreCode)) {
			t.Fatal("plaintext authorization code on disk")
		}
	}
	f.restart()
	current := apiRequest{action: action{Item: account}}
	settings := f.ok("smtpSettings", current).(smtpPublic)
	if !settings.Configured || !settings.Persisted || settings.Sender != account.Sender ||
		settings.Provider != "qq" || settings.Host != "smtp.qq.com" || settings.Port != 465 || settings.Security != "tls" {
		t.Fatal("stored settings did not survive reopening")
	}
	status := f.ok("sessionStatus", current).(loginInfo)
	if status.Mode != "smtp" || !status.Persisted || status.Expires != "" || status.State != "remembered" {
		t.Fatal("wrong persisted status")
	}
	f.ok("list", apiRequest{})
	f.ok("verify", current)
	if f.checks != 2 || f.submits != 0 {
		t.Fatal("verify was not authentication only")
	}
	req := smtpStoreConnect(false)
	req.Item = account
	req.SMTP.Password = ""
	for _, change := range []func(*smtpConfig){
		func(q *smtpConfig) { q.Host = "smtp.example.org" },
		func(q *smtpConfig) { q.Port = 587 },
		func(q *smtpConfig) { q.Security = "starttls" },
	} {
		changed := req
		changed.SMTP.Provider = "custom"
		changed.SMTP.Host, changed.SMTP.Port, changed.SMTP.Security = "smtp.qq.com", 465, "tls"
		change(&changed.SMTP)
		if err := f.reject("connectSMTP", changed); !strings.Contains(err.Error(), "授权码") {
			t.Fatal("missing replacement-code prompt")
		}
	}
	if f.checks != 2 {
		t.Fatal("old code used for changed server")
	}
	f.checkStorage(account.ID, true, false)
	f.ok("connectSMTP", req)
	f.checkStorage(account.ID, false, true)
	f.reject("smtpSettings", current)
	current.Item = listedV3(t, f.d.db, "account")[0]
	temporary := f.ok("smtpSettings", current).(smtpPublic)
	if f.checks != 3 || !temporary.Configured || temporary.Persisted {
		t.Fatal("same-endpoint reuse or opt-out failed")
	}
	checked := f.ok("list", apiRequest{}).(map[string]any)["checks"].(map[int64]string)[account.ID]
	if checked == "" {
		t.Fatal("temporary login lost its verification timestamp")
	}
	f.restart()
	if f.ok("smtpSettings", current).(smtpPublic).Configured || f.ok("sessionStatus", current).(loginInfo).State != "none" {
		t.Fatal("session-only login survived a fresh desk")
	}
	list := f.ok("list", apiRequest{}).(map[string]any)
	if _, active := list["sessions"].(map[int64]loginInfo)[account.ID]; active || list["checks"].(map[int64]string)[account.ID] != checked {
		t.Fatal("historical verification should remain without an active login")
	}
}

func TestSMTPStoreRevisionAndReplacement(t *testing.T) {
	f := smtpStoreFixture(t)
	initial := f.connect(true)
	first, stale := smtpStoreConnect(true), smtpStoreConnect(false)
	first.Item, stale.Item = initial, initial
	// Both windows opened the same revision. Only the first update may commit.
	first.SMTP.Password = smtpStoreCode + "-replacement"
	f.expectedCode = first.SMTP.Password
	f.ok("connectSMTP", first)
	saved := listedV3(t, f.d.db, "account")[0]
	if saved.ID != initial.ID || saved.Updated == initial.Updated {
		t.Fatal("successful SMTP update did not advance the mailbox revision")
	}
	before := f.payload(saved.ID)
	f.reject("connectSMTP", stale)
	f.reject("forgetLogin", apiRequest{action: action{Item: initial}})
	if f.checks != 2 || !bytes.Equal(before, f.payload(saved.ID)) {
		t.Fatal("stale edit or forget touched the replacement login")
	}

	// A fresh window supplies a different code, but the offline check fails.
	// Neither the encrypted payload nor the mailbox revision may change.
	rejected := smtpStoreConnect(true)
	rejected.Item = saved
	rejected.SMTP.Password = smtpStoreCode + "-rejected"
	f.expectedCode = rejected.SMTP.Password
	f.checkErr = errors.New("offline replacement rejected")
	f.reject("connectSMTP", rejected)
	f.checkStorage(saved.ID, true, false)
	if f.checks != 3 || !bytes.Equal(before, f.payload(saved.ID)) || listedV3(t, f.d.db, "account")[0] != saved {
		t.Fatal("failed replacement changed the stored login or revision")
	}
	f.restart()
	f.expectedCode, f.checkErr = first.SMTP.Password, nil
	f.ok("verify", apiRequest{action: action{Item: saved}})
	if f.checks != 4 || f.submits != 0 {
		t.Fatal("previously saved login not usable after failed replacement")
	}
}

func TestSMTPStoreFailedConnect(t *testing.T) {
	f := smtpStoreFixture(t)
	f.checkErr = errors.New("offline authentication rejected")
	f.reject("connectSMTP", smtpStoreConnect(true))
	if f.checks != 1 || f.submits != 0 || len(listedV3(t, f.d.db, "account")) != 0 || len(f.d.volatile) != 0 {
		t.Fatal("failed connection modified accounts or sent mail")
	}
}

func TestSMTPStoreUncommittedUpdate(t *testing.T) {
	for _, cause := range []string{"check-failed", "canceled", "changed-during-check"} {
		t.Run(cause, func(t *testing.T) {
			f := smtpStoreFixture(t)
			account := f.connect(true)
			current := apiRequest{action: action{Item: account}}
			before := f.ok("sessionStatus", current).(loginInfo)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			check := f.d.smtpExchange
			f.d.smtpExchange = func(ctx context.Context, q smtpConfig, mail *item, files []attachment) error {
				if err := check(ctx, q, mail, files); err != nil {
					return err
				}
				switch cause {
				case "check-failed":
					return errors.New("offline configuration rejected")
				case "canceled":
					cancel()
				case "changed-during-check":
					f.ok("regroup", apiRequest{Rows: []item{account}, action: action{Item: item{Label: "changed"}}})
				}
				return nil
			}
			update := smtpStoreConnect(false)
			update.Item = account
			if _, err := f.d.api(ctx, "connectSMTP", update); err == nil {
				t.Fatal("interrupted edit unexpectedly committed")
			}
			f.checkStorage(account.ID, true, false)
			current.Item = listedV3(t, f.d.db, "account")[0]
			if f.ok("sessionStatus", current).(loginInfo) != before || f.checks != 2 || f.submits != 0 {
				t.Fatal("unsuccessful configuration update changed the previous login")
			}
		})
	}
}

func TestSMTPStoreAccountLifecycle(t *testing.T) {
	for _, storage := range []string{"remembered", "temporary"} {
		for _, op := range []string{"editAccount", "removeAccounts", "delete", "forgetLogin"} {
			t.Run(storage+"/"+op, func(t *testing.T) {
				f := smtpStoreFixture(t)
				persist := storage == "remembered"
				account := f.connect(persist)
				f.ok("regroup", apiRequest{Rows: []item{account}, action: action{Item: item{Label: "local"}}})
				f.checkStorage(account.ID, persist, !persist)
				stale := smtpStoreConnect(persist)
				stale.Item = account
				f.reject("connectSMTP", stale)
				if f.checks != 1 {
					t.Fatal("stale edit reached exchange")
				}
				now := listedV3(t, f.d.db, "account")[0]
				if now.Label != "local" || now.Updated == account.Updated {
					t.Fatal("regroup failed")
				}
				current := apiRequest{action: action{Item: now}}
				if !f.ok("smtpSettings", current).(smtpPublic).Configured {
					t.Fatal("regroup lost login")
				}
				req := current
				req.Rows = []item{now}
				if op == "editAccount" {
					req.Item = item{Sender: "replacement@example.org"}
				}
				f.ok(op, req)
				f.checkStorage(account.ID, false, false)
				remaining := listedV3(t, f.d.db, "account")
				if op == "removeAccounts" || op == "delete" {
					if len(remaining) != 0 {
						t.Fatal("account not removed")
					}
				} else {
					if len(remaining) != 1 || f.ok("sessionStatus", apiRequest{action: action{Item: remaining[0]}}).(loginInfo).State != "none" {
						t.Fatal("old SMTP identity remained active")
					}
				}
			})
		}
	}
}

func (f *smtpStoreRig) draft() apiRequest {
	f.t.Helper()
	mail := item{Kind: "draft", Sender: smtpStoreSender, Recipient: "reader@example.org", Subject: "SMTP fixture", Body: "offline draft"}
	files := []attachment{{Name: "sample.txt", Content: []byte("sample")}}
	mail = saveMessage(f.t, f.d.db, mail, files)
	return apiRequest{action: action{Item: mail}, Files: files}
}

func (f *smtpStoreRig) approval(req apiRequest) apiRequest {
	f.t.Helper()
	reply := f.ok("login", req).(map[string]string)
	if reply["ticket"] == "" || reply["account"] != smtpStoreSender {
		f.t.Fatal("missing or mismatched confirmation")
	}
	return apiRequest{action: action{Ticket: reply["ticket"]}}
}

func (f *smtpStoreRig) history(state string) item {
	f.t.Helper()
	v := f.ok("list", apiRequest{action: action{Item: item{Kind: "log"}}}).(map[string]any)
	logs := v["items"].([]item)
	if len(logs) != 1 {
		f.t.Fatalf("got %d history entries", len(logs))
	}
	result := v["outcomes"].(map[int64]outcome)[logs[0].ID]
	if result.Transport != "smtp" || result.State != state {
		f.t.Fatalf("outcome: %s / %s", result.Transport, result.State)
	}
	var channel string
	if err := f.d.db.QueryRow("SELECT channel FROM delivery_channels WHERE log_id=?", logs[0].ID).Scan(&channel); err != nil || channel != "smtp" {
		f.t.Fatal("missing persisted SMTP channel")
	}
	return logs[0]
}

func TestSMTPStoreManualApproval(t *testing.T) {
	f := smtpStoreFixture(t)
	account := f.connect(false)
	draft := f.draft()
	preview := f.ok("preview", draft).(map[string]any)
	if preview["Login"].(loginInfo).Mode != "smtp" || f.checks != 1 {
		t.Fatal("preview must not authenticate")
	}
	ticket := f.approval(draft)
	if f.checks != 2 || f.submits != 0 {
		t.Fatal("approval sent a message without confirmation")
	}
	f.reject("connectSMTP", smtpStoreConnect(true))
	f.reject("forgetLogin", apiRequest{action: action{Item: account}})
	f.reject("removeAccounts", apiRequest{Rows: []item{account}})
	f.reject("config", apiRequest{})
	f.checkStorage(account.ID, false, true)
	f.ok("cancel", ticket)
	f.reject("confirm", ticket)
	if f.submits != 0 || len(listedV3(t, f.d.db, "log")) != 0 {
		t.Fatal("cancel was not final")
	}
	ticket = f.approval(draft)
	reply := f.ok("confirm", ticket).(map[string]string)
	f.reject("confirm", ticket)
	if f.submits != 1 || f.checks != 3 || !strings.Contains(reply["message"], "SMTP") {
		t.Fatal("confirmation was not single-use")
	}
	if log := f.history("accepted"); log.Label != acceptedSMTPLabel {
		t.Fatal("wrong receipt label")
	}
	if len(listedV3(t, f.d.db, "draft")) != 0 {
		t.Fatal("accepted original draft not removed")
	}
}

func TestSMTPStoreDraftConflict(t *testing.T) {
	for _, when := range []string{"before-confirm", "during-submit"} {
		t.Run(when, func(t *testing.T) {
			f := smtpStoreFixture(t)
			f.connect(true)
			draft := f.draft()
			ticket := f.approval(draft)
			edit := func() {
				changed := draft.Item
				changed.Body = "new revision"
				saveMessage(t, f.d.db, changed, draft.Files)
			}
			if when == "before-confirm" {
				edit()
				f.reject("confirm", ticket)
				if f.submits != 0 || len(listedV3(t, f.d.db, "log")) != 0 {
					t.Fatal("stale draft was submitted")
				}
			} else {
				f.duringSubmit = edit
				f.ok("confirm", ticket)
				f.history("accepted")
				if f.submits != 1 {
					t.Fatal("unexpected submit count")
				}
			}
			saved := listedV3(t, f.d.db, "draft")
			if len(saved) != 1 || saved[0].Body != "new revision" || saved[0].ID != draft.Item.ID {
				t.Fatal("new revision lost")
			}
		})
	}
}

func TestSMTPStoreRetainedDraft(t *testing.T) {
	for _, state := range []string{"rejected", "unknown"} {
		t.Run(state, func(t *testing.T) {
			f := smtpStoreFixture(t)
			f.connect(true)
			draft := f.draft()
			f.submitErr = &deliveryError{state, "offline test outcome"}
			if err := f.reject("confirm", f.approval(draft)); deliveryState(err) != state {
				t.Fatal("wrong error result")
			}
			log := f.history(state)
			items := listedV3(t, f.d.db, "draft")
			if len(items) != 1 || items[0] != draft.Item {
				t.Fatal("failed attempt changed the draft")
			}
			files, err := draftFiles(f.d.db, draft.Item)
			if err != nil || len(files) != 1 || string(files[0].Content) != "sample" {
				t.Fatal("lost draft attachment")
			}
			preview := f.ok("preview", draft).(map[string]any)
			if state == "unknown" {
				review, ok := preview["Review"].(map[string]any)
				if !ok || review["ID"] != float64(log.ID) {
					t.Fatal("missing review prompt")
				}
				f.reject("login", draft)
				if f.checks != 2 {
					t.Fatal("review bypassed")
				}
				draft.Reviewed = log.ID
				f.ok("cancel", f.approval(draft))
			} else if preview["Review"] != nil {
				t.Fatal("definite rejection treated as uncertain")
			}
			if f.submits != 1 {
				t.Fatal("unexpected automatic retry")
			}
		})
	}
}
