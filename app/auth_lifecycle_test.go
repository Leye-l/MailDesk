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

func lifecycleFixture(t *testing.T, d *desk, sender string, persist bool, expires time.Time) item {
	t.Helper()
	s := externalSession{Sender: sender, Client: managedClient, Tenant: "common", Mode: "refresh", Transport: "graph", Token: "SYNTHETIC_PRIVATE_ACCESS", Refresh: sender, Expires: expires}
	i, err := d.commitManagedLogin(t.Context(), item{}, managedExternal(s), persist, nil)
	if err != nil {
		t.Fatal(err)
	}
	return i
}
func lifecycleIssuer(calls *atomic.Int32) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			calls.Add(1)
			req.ParseForm()
			sender := req.Form.Get("refresh_token")
			return jsonHTTP(200, `{"access_token":"access:`+sender+`","refresh_token":"rotated:`+sender+`","expires_in":3600,"token_type":"Bearer","scope":"Mail.Send User.Read"}`), nil
		}
		if req.URL.Host == "graph.microsoft.com" {
			sender := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer access:")
			return jsonHTTP(200, `{"id":"synthetic-user","mail":"`+sender+`"}`), nil
		}
		return nil, errors.New("unexpected lifecycle host")
	})
}

func TestAuthorizationRetentionPersistsExistingSessionWithoutNetwork(t *testing.T) {
	d := testDesk(t)
	i := lifecycleFixture(t, d, "persist@outlook.com", false, time.Now().Add(time.Hour))
	prior, _, _ := d.accountLogin(i)
	d.identityTransport = roundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("retention must not refresh or submit")
		return nil, nil
	})
	var checkedBefore string
	d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=?", i.ID).Scan(&checkedBefore)
	value, err := d.api(t.Context(), "credentialRetention", apiRequest{action: action{Item: i, Remember: true}, SessionUpdated: prior.Updated})
	if err != nil {
		t.Fatal(err)
	}
	meta := value.(map[string]any)
	if meta["persisted"] != true || meta["renewable"] != true || meta["autoRenew"] != true || meta["retention"] != "device" || meta["updated"] == prior.Updated {
		t.Fatal("retention receipt wrong", meta)
	}
	if _, err = d.api(t.Context(), "credentialRetention", apiRequest{action: action{Item: i, Remember: false}, SessionUpdated: prior.Updated}); err == nil {
		t.Fatal("stale retention accepted")
	}
	// A new desk has no process-local credentials: it must reopen protected data.
	reopened := &desk{db: d.db}
	loaded, persist, err := reopened.accountLogin(i)
	if err != nil || !persist || loaded.Content.External.Refresh != i.Sender {
		t.Fatal("session did not survive restart", err)
	}
	var checkedAfter string
	d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=?", i.ID).Scan(&checkedAfter)
	if checkedAfter != checkedBefore {
		t.Fatal("retention-only change invented an authorization check")
	}
	if _, err = d.api(t.Context(), "credentialRetention", apiRequest{action: action{Item: i, Remember: false}, SessionUpdated: loaded.Updated}); err != nil {
		t.Fatal(err)
	}
	if row, _, err := reopened.accountLogin(i); err != nil || row != nil {
		t.Fatal("session-only must not survive restart", err)
	}
	info, _ := d.sessionInfo(i)
	if info.Retention != "session" || info.Persisted || !info.AutoRenew {
		t.Fatal("session retention lost renewable capability", info)
	}
}

func TestAuthorizationBackgroundDueOnlyAndRotation(t *testing.T) {
	for _, persist := range []bool{false, true} {
		t.Run(fmt.Sprint(persist), func(t *testing.T) {
			d := testDesk(t)
			i := lifecycleFixture(t, d, "due@outlook.com", persist, time.Now().Add(time.Minute))
			lifecycleFixture(t, d, "later@outlook.com", persist, time.Now().Add(time.Hour))
			var calls atomic.Int32
			d.identityTransport = lifecycleIssuer(&calls)
			if err := d.prepareAuthorization(t.Context()); err != nil {
				t.Fatal(err)
			}
			fresh, kept, err := d.accountLogin(i)
			if err != nil || kept != persist || fresh.Content.External.Refresh != "rotated:"+i.Sender || calls.Load() != 1 {
				t.Fatal("background rotation/persistence", err, calls.Load())
			}
			if fresh.Content.RenewState != "renewed" || fresh.Content.LastRenewCheck.IsZero() || !fresh.Content.NextRenewCheck.After(time.Now()) {
				t.Fatal("renew schedule missing", fresh.Content.RenewState)
			}
			var rev string
			d.db.QueryRow("SELECT updated FROM items WHERE id=?", i.ID).Scan(&rev)
			if rev != i.Updated {
				t.Fatal("background changed user account revision")
			}
			if err = d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 1 {
				t.Fatal("not-due session refreshed twice", err)
			}
			meta, _ := d.credentialInfo(i)
			raw, _ := json.Marshal(meta)
			for _, secret := range []string{"SYNTHETIC_PRIVATE_ACCESS", "rotated:", "refresh_token", "SDK", "External"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("authorization metadata leaked private material")
				}
			}
		})
	}
}

func TestAuthorizationTransientAndPermanentFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      int
		body      string
		permanent bool
	}{{"rate", 429, `{"error":"slow_down"}`, false}, {"server", 503, `{"error":"server_error"}`, false}, {"network", 0, "", false}, {"revoked", 400, `{"error":"invalid_grant","error_description":"PRIVATE_PROVIDER_TEXT"}`, true}} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDesk(t)
			i := lifecycleFixture(t, d, "failure@outlook.com", true, time.Now().Add(time.Minute))
			old, _, _ := d.accountLogin(i)
			var checkedBefore string
			d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=?", i.ID).Scan(&checkedBefore)
			calls := 0
			d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if tc.code == 0 {
					return nil, errors.New("SYNTHETIC_PRIVATE_NETWORK")
				}
				r := jsonHTTP(tc.code, tc.body)
				r.Header.Set("Retry-After", "600")
				return r, nil
			})
			if err := d.prepareAuthorization(t.Context()); err != nil {
				t.Fatal(err)
			}
			fresh, persist, err := d.accountLogin(i)
			if err != nil || !persist || fresh.Content.External.Refresh != old.Content.External.Refresh || fresh.Content.External.Token != old.Content.External.Token {
				t.Fatal("failure destroyed prior authorization", err)
			}
			info, _ := d.sessionInfo(i)
			if tc.permanent {
				if info.State != "reauth" || info.AutoRenew {
					t.Fatal("revocation did not require explicit reauthorization", info)
				}
			} else {
				if info.State == "reauth" || !info.Transient || !info.AutoRenew || fresh.Content.NextRenewCheck.Before(time.Now()) {
					t.Fatal("transient failure disabled renewal", info)
				}
			}
			var checkedAfter string
			d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=?", i.ID).Scan(&checkedAfter)
			if checkedAfter != checkedBefore {
				t.Fatal("failed renewal invented successful authorization check")
			}
			if err = d.prepareAuthorization(t.Context()); err != nil || calls != 1 {
				t.Fatal("background ignored backoff/permanent failure", err, calls)
			}
		})
	}
}

func TestAuthorizationCancellationAndLateResultCannotResurrect(t *testing.T) {
	d := testDesk(t)
	i := lifecycleFixture(t, d, "cancel@outlook.com", true, time.Now().Add(time.Minute))
	started := make(chan struct{})
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	done := make(chan error, 1)
	go func() { done <- d.prepareAuthorization(t.Context()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := d.api(ctx, "forgetLogin", apiRequest{action: action{Item: i}}); err != nil {
		t.Fatal("manual clear did not preempt renewal", err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("renewal did not cancel")
	}
	if row, _, err := d.accountLogin(i); err != nil || row != nil {
		t.Fatal("canceled renewal revived forgotten authorization", err)
	}
	for _, persist := range []bool{false, true} {
		i = lifecycleFixture(t, d, fmt.Sprintf("late%v@outlook.com", persist), persist, time.Now().Add(time.Minute))
		prior, _, _ := d.accountLogin(i)
		if persist {
			d.db.Exec("DELETE FROM auth_sessions WHERE account_id=?", i.ID)
		} else {
			d.mu.Lock()
			delete(d.volatile, i.ID)
			d.mu.Unlock()
		}
		if _, _, err := d.replaceAuthorization(t.Context(), i, *prior, persist, *prior, false); err == nil {
			t.Fatal("late refresh resurrected removed session")
		}
	}
}

func TestAuthorizationBoundedConcurrentBusyAndNonRenewable(t *testing.T) {
	d := testDesk(t)
	for n := 0; n < 22; n++ {
		lifecycleFixture(t, d, fmt.Sprintf("bound%02d@outlook.com", n), true, time.Now().Add(time.Minute))
	}
	var calls atomic.Int32
	var active, peak atomic.Int32
	issuer := lifecycleIssuer(&calls)
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		return issuer.RoundTrip(req)
	})
	d.busy = true
	if err := d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 0 {
		t.Fatal("background ran during send", err)
	}
	d.busy = false
	if err := d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 20 || peak.Load() > 4 {
		t.Fatal("background limit/concurrency", err, calls.Load(), peak.Load())
	}
	if err := d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 22 {
		t.Fatal("cursor starved remaining due accounts", err, calls.Load())
	}
	i := lifecycleFixture(t, d, "access@outlook.com", false, time.Now().Add(-time.Minute))
	row, _, _ := d.accountLogin(i)
	row.Mode = "access"
	row.Content.External.Refresh = ""
	d.mu.Lock()
	d.volatile[i.ID] = *row
	d.mu.Unlock()
	info, _ := d.sessionInfo(i)
	if info.Renewable || info.AutoRenew || info.State != "expired" {
		t.Fatal("access-only fabricated renewal", info)
	}
	if err := d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 22 {
		t.Fatal("access-only reached issuer", err)
	}
}

func TestAuthorizationMSALSilentRenewAndTransientClassification(t *testing.T) {
	d := testDesk(t)
	d.db.Exec("INSERT OR REPLACE INTO settings(id,client) VALUES(1,?)", managedClient)
	row := sessionRow{Client: managedClient, Tenant: "common", Mode: "msal", Sender: "official@outlook.com", Content: savedLogin{SDK: []byte("OPAQUE_SDK_CACHE"), Expires: time.Now().Add(time.Minute)}}
	i, err := d.commitManagedLogin(t.Context(), item{}, row, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.auth = func(context.Context, string, string) (public.AuthResult, error) {
		t.Fatal("background opened login")
		return public.AuthResult{}, nil
	}
	d.sessionLogin = func(ctx context.Context, app, tenant, sender string, saved []byte, force bool) (public.AuthResult, []byte, error) {
		if force || string(saved) != "OPAQUE_SDK_CACHE" {
			t.Fatal("wrong SDK request")
		}
		r := public.AuthResult{AccessToken: "PRIVATE_SDK_ACCESS", ExpiresOn: time.Now().Add(time.Hour), GrantedScopes: []string{"Mail.Send"}}
		r.Account.PreferredUsername = sender
		return r, []byte("ROTATED_OPAQUE_CACHE"), nil
	}
	if err = d.prepareAuthorization(t.Context()); err != nil {
		t.Fatal(err)
	}
	stored, _, _ := d.accountLogin(i)
	if string(stored.Content.SDK) != "ROTATED_OPAQUE_CACHE" {
		t.Fatal("MSAL rotated cache not retained")
	}
	for _, failure := range []error{errors.New("temporary network failure"), errors.New("HTTP 503 server_error"), errors.New("HTTP 429 throttled")} {
		if permanentAuthorization(silentAuthorizationError(failure)) {
			t.Fatal("temporary SDK failure marked permanent")
		}
	}
	if !permanentAuthorization(silentAuthorizationError(errors.New("invalid_grant PRIVATE_DESCRIPTION"))) {
		t.Fatal("SDK revocation not recognized")
	}
}

func TestAuthorizationTaskRefreshAndTransientPauseBeforeClaim(t *testing.T) {
	for _, persist := range []bool{false, true} {
		t.Run(fmt.Sprint(persist), func(t *testing.T) {
			d, q := taskFixture(t, 1, 3)
			current := managedCurrent(t, d, "task-sender-0@example.org")
			s := externalSession{Sender: current.Sender, Client: managedClient, Tenant: "common", Mode: "refresh", Transport: "graph", Token: "old-access", Refresh: current.Sender, Expires: time.Now().Add(-time.Minute)}
			if err := d.storeLogin(t.Context(), current.ID, current.Sender, s.Client, s.Tenant, s.Mode, savedLogin{External: &s, Expires: s.Expires}, persist); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			d.identityTransport = lifecycleIssuer(&calls)
			var submissions atomic.Int32
			d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Method != "POST" || req.URL.Host != "graph.microsoft.com" || !strings.Contains(req.URL.Path, "sendMail") {
					t.Fatal("unexpected mocked task submission")
				}
				if req.Header.Get("Authorization") != "Bearer access:"+current.Sender {
					t.Error("task did not use refreshed token")
				}
				submissions.Add(1)
				return jsonHTTP(202, ""), nil
			})
			task := createTestTask(t, d, q)
			startTestTask(t, d, task, false)
			done := waitTask(t, d, task.ID, "completed")
			if done.Accepted != 3 || calls.Load() != 1 || submissions.Load() != 3 {
				t.Fatal("task refresh/submission counts", done, calls.Load(), submissions.Load())
			}
			fresh, kept, err := d.accountLogin(current)
			if err != nil || kept != persist || fresh.Content.External.Refresh != "rotated:"+current.Sender {
				t.Fatal("task changed persistence or lost rotation", err)
			}
			// Expire only the local access token: a provider outage must stop before
			// claiming recipients, leaving all pending entries unattempted.
			s = *fresh.Content.External
			s.Expires = time.Now().Add(-time.Minute)
			if err = d.storeLogin(t.Context(), current.ID, current.Sender, s.Client, s.Tenant, s.Mode, savedLogin{External: &s, Expires: s.Expires}, persist); err != nil {
				t.Fatal(err)
			}
			d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
				return jsonHTTP(503, `{"error":"temporarily_unavailable"}`), nil
			})
			later := createTestTask(t, d, q)
			startTestTask(t, d, later, false)
			paused := waitTask(t, d, later.ID, "paused")
			if paused.Pending != 3 || paused.Accepted != 0 || paused.Unknown != 0 || submissions.Load() != 3 {
				t.Fatal("temporary renewal failure claimed or resent mail", paused)
			}
			fresh, kept, err = d.accountLogin(current)
			if err != nil || kept != persist || fresh.State == "reauth" || fresh.Content.RenewState != "transient" {
				t.Fatal("temporary task failure erased authorization", err)
			}
		})
	}
}

func TestAuthorizationMetadataCacheRevisionAndReauth(t *testing.T) {
	d := testDesk(t)
	i := lifecycleFixture(t, d, "cached@outlook.com", true, time.Now().Add(time.Hour))
	first, err := d.sessionInfo(i)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.authMetadata) != 1 || d.authMetadata[i.ID].Updated != first.Updated {
		t.Fatal("public metadata cache was not populated")
	}
	d.markReauth(i.ID)
	next, err := d.sessionInfo(i)
	if err != nil || next.State != "reauth" || next.AutoRenew {
		t.Fatal("cached metadata hid a reauthorization requirement", next, err)
	}
	if _, err = d.forgetLogin(i); err != nil {
		t.Fatal(err)
	}
	none, err := d.sessionInfo(i)
	if err != nil || none.State != "none" {
		t.Fatal("cache revived forgotten login", none, err)
	}
}

func TestAuthorizationSDKTransientHTTPKeepsCacheAndStaysSilent(t *testing.T) {
	issuer := newSessionIssuer()
	issuer.lifetime = 90
	saved := issuer.firstLogin(t)
	for _, status := range []int{429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/oauth2/v2.0/token") {
					r := jsonHTTP(status, `{"error":"temporarily_unavailable","error_description":"PRIVATE_TRANSIENT_DESCRIPTION"}`)
					r.Request = req
					return r, nil
				}
				return issuer.RoundTrip(req)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result, next, err := sdkSessionIdentity(ctx, sampleApp, "common", sampleUser, saved, false, public.WithHTTPClient(&http.Client{Transport: transport}))
			if err == nil || permanentAuthorization(err) || result.AccessToken != "" || next != nil || issuer.opened != 1 || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal("SDK transient service error lost classification or opened UI", err)
			}
		})
	}
	// The original opaque SDK snapshot remains valid after both temporary failures.
	issuer.lifetime = 3600
	if _, next, err := sdkSessionIdentity(t.Context(), sampleApp, "common", sampleUser, saved, false, issuer.options()); err != nil || len(next) == 0 || issuer.opened != 1 {
		t.Fatal("temporary failures corrupted official SDK cache", err)
	}
}
