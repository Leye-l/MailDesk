package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

const managedClient = "11111111-2222-3333-4444-555555555555"

func managedRecord(sender, token string) string {
	return sender + "----ignored-password----" + managedClient + "----" + token
}

func managedCurrent(t *testing.T, d *desk, sender string) item {
	t.Helper()
	i := item{Kind: "account"}
	if err := d.db.QueryRow("SELECT id,sender,label,updated FROM items WHERE kind='account' AND sender=?", sender).Scan(&i.ID, &i.Sender, &i.Label, &i.Updated); err != nil {
		t.Fatal(err)
	}
	return i
}

// These fixtures only use an injected in-memory transport; no account, token
// or SMTP endpoint from a live environment participates in the tests.
func managedIssuer(sender string, calls *atomic.Int32, token string, fail bool) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			calls.Add(1)
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			if req.Form.Get("grant_type") != "refresh_token" {
				return nil, errors.New("unexpected grant")
			}
			if fail {
				return jsonHTTP(400, `{"error":"invalid_grant"}`), nil
			}
			return jsonHTTP(200, `{"access_token":"access-`+token+`","refresh_token":"rotated-`+token+`","expires_in":7200,"token_type":"Bearer","scope":"https://graph.microsoft.com/User.Read https://graph.microsoft.com/Mail.Send"}`), nil
		}
		if req.URL.Host == "graph.microsoft.com" {
			return jsonHTTP(200, `{"id":"synthetic-managed-user","mail":"`+sender+`","userPrincipalName":"`+sender+`"}`), nil
		}
		return nil, errors.New("unexpected host")
	})
}

func TestManagedCredentialImportOptions(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = managedIssuer("managed@example.org", &calls, "first", false)
	raw := managedRecord("managed@example.org", "original")
	got, err := d.importCredentialsWith(t.Context(), raw+"\n"+raw, "common", &credentialImportOptions{Remember: false, Group: "待跟进", UpdateExisting: false})
	if err != nil {
		t.Fatal(err)
	}
	r := got.(credentialReport)
	if r.Imported != 1 || r.Updated != 0 || r.Duplicates != 1 || len(r.Failed) != 0 || calls.Load() != 1 {
		t.Fatalf("bad first report: %+v calls=%d", r, calls.Load())
	}
	current := managedCurrent(t, d, "managed@example.org")
	if current.Label != "待跟进" {
		t.Fatal("group not imported")
	}
	info, err := d.credentialInfo(current)
	if err != nil {
		t.Fatal(err)
	}
	meta := info.(map[string]any)
	if meta["persisted"] != false || meta["refreshable"] != true || meta["client"] != managedClient {
		t.Fatal("invalid metadata", meta)
	}
	secretFree, _ := json.Marshal(meta)
	for _, secret := range []string{"original", "ignored-password", "access-first", "rotated-first"} {
		if strings.Contains(string(secretFree), secret) {
			t.Fatal("credential leaked")
		}
	}
	got, err = d.importCredentialsWith(t.Context(), raw, "common", &credentialImportOptions{Remember: true, UpdateExisting: false})
	if err != nil {
		t.Fatal(err)
	}
	r = got.(credentialReport)
	if r.Duplicates != 1 || r.Imported != 0 || r.Updated != 0 || calls.Load() != 1 {
		t.Fatalf("skip revalidated or changed existing: %+v", r)
	}
	got, err = d.importCredentialsWith(t.Context(), raw, "common", &credentialImportOptions{Remember: true, Group: "已联系", UpdateExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	r = got.(credentialReport)
	if r.Updated != 1 || r.Imported != 0 || len(r.Failed) != 0 {
		t.Fatal("update count", r)
	}
	next := managedCurrent(t, d, current.Sender)
	if next.Updated == current.Updated || next.Label != "已联系" {
		t.Fatal("update did not advance revision/group")
	}
	_, persist, err := d.accountLogin(next)
	if err != nil || !persist {
		t.Fatal("persistence option not applied", err)
	}
}

func TestManagedCredentialRefreshForcesRotation(t *testing.T) {
	for _, persist := range []bool{false, true} {
		t.Run(map[bool]string{false: "volatile", true: "persistent"}[persist], func(t *testing.T) {
			d := testDesk(t)
			var calls atomic.Int32
			d.identityTransport = managedIssuer("rotate@example.org", &calls, "first", false)
			_, err := d.importCredentialsWith(t.Context(), managedRecord("rotate@example.org", "seed"), "common", &credentialImportOptions{Remember: persist, UpdateExisting: true})
			if err != nil {
				t.Fatal(err)
			}
			before := managedCurrent(t, d, "rotate@example.org")
			prior, _, err := d.accountLogin(before)
			if err != nil {
				t.Fatal(err)
			}
			if !prior.Content.Expires.After(time.Now().Add(time.Hour)) {
				t.Fatal("fixture must be far from expiry")
			}
			d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "login.microsoftonline.com" {
					req.ParseForm()
					if req.Form.Get("refresh_token") != "rotated-first" {
						t.Error("did not use rotated refresh token")
					}
				}
				return managedIssuer("rotate@example.org", &calls, "second", false).RoundTrip(req)
			})
			got, err := d.refreshLogins(t.Context(), []item{before})
			if err != nil {
				t.Fatal(err)
			}
			r := got.(refreshReport)
			if r.Refreshed != 1 || len(r.Failed) != 0 || calls.Load() != 2 {
				t.Fatalf("not explicitly refreshed: %+v calls=%d", r, calls.Load())
			}
			after := managedCurrent(t, d, before.Sender)
			fresh, kept, err := d.accountLogin(after)
			if err != nil || kept != persist || fresh.Content.External.Refresh != "rotated-second" || after.Updated == before.Updated {
				t.Fatal("rotation/persistence/revision not retained", err)
			}
			if _, err = d.credentialInfo(before); err == nil {
				t.Fatal("stale metadata accepted")
			}
		})
	}
}

func TestManagedCredentialFailurePreservesPrior(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = managedIssuer("keep@example.org", &calls, "valid", false)
	if _, err := d.importCredentials(t.Context(), managedRecord("keep@example.org", "seed"), "common"); err != nil {
		t.Fatal(err)
	}
	before := managedCurrent(t, d, "keep@example.org")
	old, persist, err := d.accountLogin(before)
	if err != nil || !persist {
		t.Fatal("legacy default persistence changed", err)
	}
	d.identityTransport = managedIssuer(before.Sender, &calls, "bad", true)
	got, err := d.refreshLogins(t.Context(), []item{before})
	if err != nil {
		t.Fatal(err)
	}
	if r := got.(refreshReport); r.Refreshed != 0 || len(r.Failed) != 1 {
		t.Fatal("refresh should fail", r)
	}
	if _, err = d.updateCredential(t.Context(), before, credentialInput{Client: managedClient, Tenant: "common", RefreshToken: "new-invalid"}, false); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	after := managedCurrent(t, d, before.Sender)
	kept, nowPersist, err := d.accountLogin(after)
	if err != nil || !nowPersist || after.Updated != before.Updated || kept.Content.External.Refresh != old.Content.External.Refresh || kept.State != "reauth" {
		t.Fatal("failure changed prior credential", err)
	}
}

func TestManagedCredentialCASAndAtomicity(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = managedIssuer("cas@example.org", &calls, "first", false)
	if _, err := d.importCredentials(t.Context(), managedRecord("cas@example.org", "seed"), "common"); err != nil {
		t.Fatal(err)
	}
	before := managedCurrent(t, d, "cas@example.org")
	old, _, _ := d.accountLogin(before)
	mutated := false
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if !mutated {
			mutated = true
			if _, err := d.db.Exec("UPDATE items SET label='changed',updated=? WHERE id=?", nextRevision(before.Updated), before.ID); err != nil {
				t.Error(err)
			}
		}
		return managedIssuer(before.Sender, &calls, "late", false).RoundTrip(req)
	})
	got, err := d.refreshLogins(t.Context(), []item{before})
	if err != nil {
		t.Fatal(err)
	}
	if r := got.(refreshReport); r.Refreshed != 0 || len(r.Failed) != 1 {
		t.Fatal("late response overwrote newer account", r)
	}
	now := managedCurrent(t, d, before.Sender)
	kept, _, _ := d.accountLogin(now)
	if kept.Content.External.Refresh != old.Content.External.Refresh {
		t.Fatal("CAS failure replaced session")
	}
	// Reject the final metadata write after the auth row has been staged.
	if _, err = d.db.Exec(`CREATE TRIGGER fail_managed_check BEFORE UPDATE ON account_details BEGIN SELECT RAISE(FAIL,'synthetic-disk-write-failure'); END`); err != nil {
		t.Fatal(err)
	}
	d.identityTransport = managedIssuer(before.Sender, &calls, "new", false)
	if _, err = d.updateCredential(t.Context(), now, credentialInput{Client: managedClient, Tenant: "common", RefreshToken: "new"}, false); err == nil {
		t.Fatal("write failure accepted")
	}
	after := managedCurrent(t, d, before.Sender)
	kept, persist, err := d.accountLogin(after)
	if err != nil || !persist || after.Updated != now.Updated || kept.Content.External.Refresh != old.Content.External.Refresh {
		t.Fatal("partial transaction published", err)
	}
}

func TestManagedCredentialNewImportAtomicityAndBusy(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = managedIssuer("new@example.org", &calls, "new", false)
	if _, err := d.db.Exec(`CREATE TRIGGER fail_new_managed_check BEFORE INSERT ON account_details BEGIN SELECT RAISE(FAIL,'synthetic-disk-write-failure'); END`); err != nil {
		t.Fatal(err)
	}
	got, err := d.importCredentials(t.Context(), managedRecord("new@example.org", "seed"), "common")
	if err != nil {
		t.Fatal(err)
	}
	if r := got.(credentialReport); r.Imported != 0 || len(r.Failed) != 1 {
		t.Fatal("new import failed to report storage error", r)
	}
	var count int
	if err = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='account'").Scan(&count); err != nil || count != 0 {
		t.Fatal("half-configured account retained", err)
	}
	d.busy = true
	if _, err = d.refreshLogins(context.Background(), []item{{ID: 1, Sender: "new@example.org", Updated: "x"}}); err == nil {
		t.Fatal("refresh started during send")
	}
	d.busy = false
}

func TestManagedCredentialUpdateAndStaleClear(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = managedIssuer("edit@example.org", &calls, "first", false)
	if _, err := d.importCredentials(t.Context(), managedRecord("edit@example.org", "seed"), "common"); err != nil {
		t.Fatal(err)
	}
	before := managedCurrent(t, d, "edit@example.org")
	d.identityTransport = managedIssuer(before.Sender, &calls, "replacement", false)
	// Blank token reuses the old value only for the same client and directory.
	meta, err := d.updateCredential(t.Context(), before, credentialInput{Client: managedClient, Tenant: "common"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if meta.(map[string]any)["persisted"] != false {
		t.Fatal("did not switch persistence")
	}
	if _, err = d.forgetLogin(before); err == nil {
		t.Fatal("stale clear removed new authorization")
	}
	current := managedCurrent(t, d, before.Sender)
	if _, err = d.updateCredential(t.Context(), current, credentialInput{Client: "22222222-2222-3333-4444-555555555555", Tenant: "common"}, false); err == nil {
		t.Fatal("reused token across changed client")
	}
	var noNetwork atomic.Int32
	d.identityTransport = managedIssuer(current.Sender, &noNetwork, "bad", false)
	report, err := d.refreshLogins(t.Context(), []item{before})
	if err != nil {
		t.Fatal(err)
	}
	if report.(refreshReport).Refreshed != 0 || noNetwork.Load() != 0 {
		t.Fatal("stale refresh used network")
	}
}

func TestManagedCredentialBatchBoundAndPartialCancellation(t *testing.T) {
	d := testDesk(t)
	rows := []item{}
	for idx := range 12 {
		sender := fmt.Sprintf("batch%d@example.org", idx)
		s := externalSession{Sender: sender, Client: managedClient, Tenant: "common", Mode: "refresh", Transport: "graph", Token: "initial", Refresh: sender, Expires: time.Now().Add(time.Hour)}
		row, err := d.commitManagedLogin(t.Context(), item{}, managedExternal(s), true, nil)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	var active, peak, arrived, winner atomic.Int32
	gate := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			now := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); now > old; old = peak.Load() {
				if peak.CompareAndSwap(old, now) {
					break
				}
			}
			isFirst := winner.CompareAndSwap(0, 1)
			if arrived.Add(1) == 4 {
				close(gate)
			}
			select {
			case <-gate:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			if !isFirst {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			req.ParseForm()
			sender := req.Form.Get("refresh_token")
			return jsonHTTP(200, `{"access_token":"access:`+sender+`","refresh_token":"rotated","expires_in":3600,"token_type":"Bearer","scope":"Mail.Send User.Read"}`), nil
		}
		if req.URL.Host == "graph.microsoft.com" {
			sender := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer access:")
			return jsonHTTP(200, `{"id":"test-user","mail":"`+sender+`"}`), nil
		}
		return nil, errors.New("unexpected request")
	})
	done := make(chan refreshReport, 1)
	go func() {
		got, err := d.refreshLogins(ctx, rows)
		if err != nil {
			t.Error(err)
			done <- refreshReport{}
			return
		}
		done <- got.(refreshReport)
	}()
	deadline := time.Now().Add(5 * time.Second)
	committed := false
	for time.Now().Before(deadline) {
		var count int
		if err := d.db.QueryRow("SELECT count(*) FROM account_details").Scan(&count); err != nil {
			t.Fatal(err)
		}
		// Every initial fixture creates a check; a refreshed row advances its revision.
		for _, row := range rows {
			var rev string
			if err := d.db.QueryRow("SELECT updated FROM items WHERE id=?", row.ID).Scan(&rev); err != nil {
				t.Fatal(err)
			}
			if rev != row.Updated {
				committed = true
				break
			}
		}
		if committed {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case report := <-done:
		if !committed || report.Refreshed != 1 || len(report.Failed) != 11 || len(report.Results) != 1 {
			t.Fatalf("partial result lost: %+v committed=%v", report, committed)
		}
		if peak.Load() != 4 {
			t.Fatalf("expected bounded four-way network concurrency, got %d", peak.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled batch did not finish")
	}
}

func TestManagedCredentialRefreshNeverStartsInteractiveLogin(t *testing.T) {
	d := testDesk(t)
	s := sessionRow{Sender: "official@example.org", Client: managedClient, Tenant: "common", Mode: "msal", Content: savedLogin{SDK: []byte("opaque-official-cache"), Expires: time.Now().Add(time.Hour)}}
	i, err := d.commitManagedLogin(t.Context(), item{}, s, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	d.auth = func(context.Context, string, string) (public.AuthResult, error) {
		called = true
		return public.AuthResult{}, errors.New("unexpected interactive login")
	}
	got, err := d.refreshLogins(t.Context(), []item{i})
	if err != nil {
		t.Fatal(err)
	}
	report := got.(refreshReport)
	if called || report.Refreshed != 0 || len(report.Failed) != 1 {
		t.Fatal("unexpected official-login refresh", report)
	}
}

func TestManagedCredentialCommittedReceiptHasNoPostCommitCAS(t *testing.T) {
	d := testDesk(t)
	s := externalSession{Sender: "receipt@example.org", Client: managedClient, Tenant: "common", Mode: "refresh", Transport: "outlook", Token: "private-access-value", Refresh: "private-refresh-value", Expires: time.Now().Add(time.Hour)}
	saved, err := d.commitManagedLogin(t.Context(), item{}, managedExternal(s), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate another window changing organization immediately after commit.
	if _, err = d.db.Exec("UPDATE items SET label='later-edit',updated=? WHERE id=?", nextRevision(saved.Updated), saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = d.credentialInfo(saved); err == nil {
		t.Fatal("fixture did not advance the account revision")
	}
	receipt := committedCredentialMetadata(saved, s, true)
	if receipt["sender"] != s.Sender || receipt["accountUpdated"] != saved.Updated || receipt["persisted"] != true || receipt["refreshable"] != true || receipt["transport"] != "outlook" {
		t.Fatal("committed receipt not retained", receipt)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{s.Token, s.Refresh, "AccessToken", "RefreshToken", "Password", "Content", "External"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("private session value/field in receipt: %s", secret)
		}
	}
	if len(receipt) != 21 {
		t.Fatalf("metadata allowlist unexpectedly widened: %d fields", len(receipt))
	}
}
