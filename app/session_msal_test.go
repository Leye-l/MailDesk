package main

// Only MSAL's own loopback callback uses a socket. The issuer is an in-memory
// RoundTripper and independent calls exchange only opaque MSAL snapshots.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

const sessionTestHost = "login.microsoftonline.com"

type sessionIssuer struct {
	tenant, username, uid, scope string
	callback, challenge          string
	opened, codes, refreshes     int
	lifetime                     int
	revoked, oversized           bool
}

func newSessionIssuer() *sessionIssuer {
	return &sessionIssuer{tenant: "common", username: sampleUser, uid: "synthetic-user", scope: "openid profile Mail.Send", lifetime: 3600}
}

func (s *sessionIssuer) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	if req.URL.Scheme != "https" || req.URL.Host != sessionTestHost {
		return nil, errors.New("unexpected issuer")
	}
	authority := "https://" + sessionTestHost + "/" + s.tenant
	status := http.StatusOK
	var response any
	switch {
	case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/discovery/instance"):
		response = map[string]any{
			"tenant_discovery_endpoint": authority + "/v2.0/.well-known/openid-configuration", "api-version": "1.1",
			"metadata": []any{map[string]any{"preferred_network": sessionTestHost, "preferred_cache": sessionTestHost, "aliases": []string{sessionTestHost}}},
		}
	case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/.well-known/openid-configuration"):
		response = map[string]any{
			"issuer": authority + "/v2.0", "authorization_endpoint": authority + "/oauth2/v2.0/authorize",
			"token_endpoint": authority + "/oauth2/v2.0/token", "jwks_uri": authority + "/discovery/v2.0/keys",
			"end_session_endpoint": authority + "/oauth2/v2.0/logout",
		}
	case req.Method == "POST" && req.URL.Path == "/"+s.tenant+"/oauth2/v2.0/token":
		if err := req.ParseForm(); err != nil {
			return nil, err
		}
		form := req.PostForm
		if form.Get("client_id") != sampleApp || form.Get("client_secret") != "" ||
			!slices.Contains(strings.Fields(form.Get("scope")), "Mail.Send") {
			return nil, errors.New("unexpected public client or scope")
		}
		switch form.Get("grant_type") {
		case "authorization_code":
			hash := sha256.Sum256([]byte(form.Get("code_verifier")))
			if form.Get("code") != "offline-session" || form.Get("redirect_uri") != s.callback ||
				base64.RawURLEncoding.EncodeToString(hash[:]) != s.challenge {
				return nil, errors.New("invalid loopback exchange")
			}
			s.codes++
		case "refresh_token":
			if form.Get("refresh_token") != fmt.Sprintf("fixture-rotation-%d", s.refreshes) {
				return nil, errors.New("did not use the latest MSAL snapshot")
			}
			s.refreshes++
		default:
			return nil, errors.New("unexpected grant")
		}
		if s.revoked {
			status = http.StatusBadRequest
			response = map[string]any{"error": "invalid_grant", "error_description": "fixture-private"}
			break
		}
		now := time.Now().Unix()
		claims, _ := json.Marshal(map[string]any{"aud": sampleApp, "iss": authority + "/v2.0", "exp": now + 3600, "iat": now,
			"preferred_username": s.username, "oid": s.uid, "tid": "synthetic-directory"})
		info, _ := json.Marshal(map[string]string{"uid": s.uid, "utid": "synthetic-directory"})
		token := fmt.Sprintf("fixture-access-%d", s.refreshes)
		if s.oversized {
			token = strings.Repeat("x", maxMSALSessionBytes)
		}
		response = map[string]any{
			"token_type": "Bearer", "access_token": token, "expires_in": s.lifetime, "scope": s.scope,
			"client_info":   base64.RawURLEncoding.EncodeToString(info),
			"id_token":      "fixture." + base64.RawURLEncoding.EncodeToString(claims) + ".fixture",
			"refresh_token": fmt.Sprintf("fixture-rotation-%d", s.refreshes),
		}
	default:
		return nil, errors.New("unexpected mock endpoint")
	}
	data, _ := json.Marshal(response)
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(bytes.NewReader(data)), Request: req}, nil
}

func (s *sessionIssuer) open(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != sessionTestHost || u.Path != "/"+s.tenant+"/oauth2/v2.0/authorize" {
		return errors.New("unexpected login authority")
	}
	q := u.Query()
	if q.Get("client_id") != sampleApp || q.Get("login_hint") != sampleUser || q.Get("state") == "" ||
		q.Get("code_challenge_method") != "S256" || !slices.Contains(strings.Fields(q.Get("scope")), "offline_access") {
		return errors.New("unexpected browser request")
	}
	s.callback, s.challenge = q.Get("redirect_uri"), q.Get("code_challenge")
	local, err := url.Parse(s.callback)
	if err != nil || local.Scheme != "http" || local.Hostname() != "localhost" || local.Port() == "" || local.User != nil {
		return errors.New("expected localhost callback")
	}
	s.opened++
	loopback := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := loopback.PostForm(s.callback, url.Values{"state": {q.Get("state")}, "code": {"offline-session"}})
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("unexpected callback status")
	}
	return nil
}

func (s *sessionIssuer) ui(ctx context.Context, client public.Client) (public.AuthResult, error) {
	return interactive(ctx, client, public.WithLoginHint(sampleUser), public.WithOpenURL(s.open))
}

func (s *sessionIssuer) options() public.Option {
	return public.WithHTTPClient(&http.Client{Transport: s, Timeout: 3 * time.Second})
}

func (s *sessionIssuer) firstLogin(t *testing.T) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, saved, err := sdkSessionWith(ctx, sampleApp, s.tenant, sampleUser, nil, false, s.ui, s.options())
	if err != nil || len(saved) == 0 || result.AccessToken == "" || s.opened != 1 || s.codes != 1 {
		t.Fatalf("initial MSAL login failed: opened=%d codes=%d error=%v", s.opened, s.codes, err)
	}
	return saved
}

func TestSDKSessionRotationAndCacheHit(t *testing.T) {
	for _, tenant := range []string{"common", "consumers", "organizations", "12345678-2222-3333-4444-987654321011"} {
		t.Run(tenant, func(t *testing.T) {
			issuer := newSessionIssuer()
			// A short lifetime triggers MSAL's own five-minute refresh window.
			// Never parse or edit the cache to simulate expiration.
			issuer.tenant, issuer.lifetime = tenant, 90
			saved := issuer.firstLogin(t)
			for i := 1; i <= 3; i++ {
				if i == 2 {
					issuer.lifetime = 3600
				}
				before := bytes.Clone(saved)
				result, next, err := sdkSessionIdentity(t.Context(), sampleApp, tenant, strings.ToUpper(sampleUser), saved, false, issuer.options())
				if err != nil || len(next) == 0 || !bytes.Equal(saved, before) || (i == 3) != bytes.Equal(next, saved) ||
					issuer.opened != 1 || issuer.codes != 1 || issuer.refreshes != min(i, 2) ||
					result.AccessToken != fmt.Sprintf("fixture-access-%d", min(i, 2)) {
					t.Fatalf("step %d: opens=%d codes=%d refreshes=%d error=%v", i, issuer.opened, issuer.codes, issuer.refreshes, err)
				}
				clear(saved)
				saved = next
			}
		})
	}
}

func TestSDKSessionFailuresStaySilent(t *testing.T) {
	issuer := newSessionIssuer()
	issuer.lifetime = 90
	saved := issuer.firstLogin(t)
	original := bytes.Clone(saved)
	for _, tc := range []struct {
		name, sender, tenant string
		input                []byte
	}{
		{"wrong-account", "another@example.org", "common", saved},
		{"wrong-tenant", sampleUser, "consumers", saved},
		{"corrupt", sampleUser, "common", []byte("fixture-private")},
		{"too-large", sampleUser, "common", make([]byte, maxMSALSessionBytes+1)},
		{"revoked", sampleUser, "common", saved},
		{"changed-home-id", sampleUser, "common", saved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newSessionIssuer()
			mock.revoked = tc.name == "revoked"
			if tc.name == "changed-home-id" {
				mock.uid = "different-user"
			}
			result, next, err := sdkSessionWith(t.Context(), sampleApp, tc.tenant, tc.sender, tc.input, false, mock.ui, mock.options())
			if !errors.Is(err, errSessionLogin) || result.AccessToken != "" || next != nil || mock.opened != 0 ||
				!bytes.Equal(saved, original) || strings.Contains(err.Error(), "fixture") {
				t.Fatal("silent failure leaked a result, altered saved data, or opened the browser")
			}
			if (tc.name == "revoked" || tc.name == "changed-home-id") != (mock.refreshes == 1) {
				t.Fatal("unexpected silent exchange count")
			}
		})
	}
	forced := newSessionIssuer()
	forced.uid = "newly-selected"
	result, fresh, err := sdkSessionWith(t.Context(), sampleApp, "common", sampleUser, saved, true, forced.ui, forced.options())
	if err != nil || len(fresh) == 0 || result.AccessToken == "" || forced.opened != 1 || forced.refreshes != 0 {
		t.Fatal("forced login did not use a new interactive session")
	}
	if _, _, err = sdkSessionWith(t.Context(), sampleApp, "common", sampleUser, fresh, false, forced.ui, forced.options()); err != nil || forced.opened != 1 {
		t.Fatal("forced login kept unrelated accounts in its snapshot")
	}
}

func TestSDKSessionNoPublicationOnError(t *testing.T) {
	for _, name := range []string{"wrong-account", "declined-scope", "large-export", "pre-canceled", "expired-context", "canceled-after-export"} {
		t.Run(name, func(t *testing.T) {
			mock := newSessionIssuer()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			switch name {
			case "wrong-account":
				mock.username = "other@example.org"
			case "declined-scope":
				mock.scope = "openid profile"
			case "large-export":
				mock.oversized = true
			case "pre-canceled":
				cancel()
			case "expired-context":
				var stop context.CancelFunc
				ctx, stop = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer stop()
			}
			ui := func(ctx context.Context, c public.Client) (public.AuthResult, error) {
				res, err := mock.ui(ctx, c)
				if name == "canceled-after-export" {
					if err != nil || res.AccessToken == "" {
						t.Fatal("expected MSAL export before cancellation")
					}
					cancel()
				}
				return res, err
			}
			result, saved, err := sdkSessionWith(ctx, sampleApp, "common", sampleUser, nil, false, ui, mock.options())
			if err == nil || result.AccessToken != "" || saved != nil || strings.Contains(err.Error(), "fixture") || strings.Contains(err.Error(), "@") {
				t.Fatal("interactive failure exposed a result, account data or cache")
			}
			want := 1
			if name == "pre-canceled" || name == "expired-context" {
				want = 0
			}
			if mock.opened != want || mock.codes != want {
				t.Fatal("unexpected interaction or exchange count")
			}
		})
	}
}
