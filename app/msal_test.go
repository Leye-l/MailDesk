package main

// Exercise the real MSAL library and its temporary localhost callback, without
// a remote identity provider. Both discovery and the token endpoint are
// in-memory fixtures. Nothing here is compiled into the shipping executable.
import (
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

const sampleApp = "00224466-1111-2222-3333-abcdefabcdef"
const sampleUser = "author@example.org"

func TestMSALInteractiveOffline(t *testing.T) {
	for _, tenant := range []string{"common", "consumers", "organizations", "12345678-2222-3333-4444-987654321011"} {
		t.Run(tenant, func(t *testing.T) {
			const host = "login.microsoftonline.com"
			authority := "https://" + host + "/" + tenant
			discovery := authority + "/v2.0/.well-known/openid-configuration"
			opened, exchanges := 0, 0
			var challenge, callback string
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme != "https" || req.URL.Host != host {
					return nil, errors.New("unexpected issuer")
				}
				var reply any
				switch {
				case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/discovery/instance"):
					reply = map[string]any{"tenant_discovery_endpoint": discovery, "api-version": "1.1", "metadata": []any{map[string]any{"preferred_network": host, "preferred_cache": host, "aliases": []string{host}}}}
				case req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/.well-known/openid-configuration"):
					reply = map[string]any{"issuer": authority + "/v2.0", "authorization_endpoint": authority + "/oauth2/v2.0/authorize", "token_endpoint": authority + "/oauth2/v2.0/token",
						"jwks_uri": authority + "/discovery/v2.0/keys", "end_session_endpoint": authority + "/oauth2/v2.0/logout"}
				case req.Method == "POST" && req.URL.Path == "/"+tenant+"/oauth2/v2.0/token":
					if e := req.ParseForm(); e != nil {
						return nil, e
					}
					v := req.PostForm
					hash := sha256.Sum256([]byte(v.Get("code_verifier")))
					if v.Get("client_id") != sampleApp || v.Get("grant_type") != "authorization_code" || v.Get("code") != "offline-fixture" || v.Get("redirect_uri") != callback || v.Get("client_secret") != "" || base64.RawURLEncoding.EncodeToString(hash[:]) != challenge {
						return nil, errors.New("unexpected public client exchange")
					}
					exchanges++
					now := time.Now().Unix()
					claims, _ := json.Marshal(map[string]any{"aud": sampleApp, "iss": authority + "/v2.0", "exp": now + 3600, "iat": now, "preferred_username": sampleUser, "oid": "test-user", "tid": "test-directory"})
					reply = map[string]any{"token_type": "Bearer", "access_token": "synthetic-msal-test-only", "expires_in": 3600, "scope": "openid profile Mail.Send",
						"client_info": base64.RawURLEncoding.EncodeToString([]byte(`{"uid":"test-user","utid":"test-directory"}`)),
						"id_token":    "fixture." + base64.RawURLEncoding.EncodeToString(claims) + ".fixture"}
				default:
					t.Errorf("unexpected mock endpoint: %s %s", req.Method, req.URL.Path)
					return nil, errors.New("unhandled mock request")
				}
				data, _ := json.Marshal(reply)
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(data))), Request: req}, nil
			})
			client, err := newMailClient(sampleApp, tenant, public.WithHTTPClient(&http.Client{Transport: transport, Timeout: 3 * time.Second}))
			if err != nil {
				t.Fatal(err)
			}
			openLocal := func(raw string) error {
				u, err := url.Parse(raw)
				if err != nil {
					return err
				}
				values := u.Query()
				if u.Scheme != "https" || u.Host != host || u.Path != "/"+tenant+"/oauth2/v2.0/authorize" ||
					values.Get("client_id") != sampleApp || values.Get("response_mode") != "form_post" ||
					values.Get("prompt") != "select_account" || values.Get("state") == "" || values.Get("code_challenge_method") != "S256" ||
					!slices.Contains(strings.Fields(values.Get("scope")), "Mail.Send") {
					return errors.New("invalid request to mock browser")
				}
				challenge = values.Get("code_challenge")
				callback = values.Get("redirect_uri")
				local, err := url.Parse(callback)
				if err != nil || local.Scheme != "http" || local.Hostname() != "localhost" || local.Port() == "" || local.User != nil {
					return errors.New("not a localhost callback")
				}
				opened++
				onlyLoopback := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
				response, err := onlyLoopback.PostForm(callback, url.Values{"state": {values.Get("state")}, "code": {"offline-fixture"}})
				if err != nil {
					return err
				}
				response.Body.Close()
				if response.StatusCode != 200 {
					return fmt.Errorf("local status %d", response.StatusCode)
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result, err := interactive(ctx, client, public.WithOpenURL(openLocal))
			if err != nil || opened != 1 || exchanges != 1 {
				t.Fatalf("MSAL login opened=%d exchanges=%d: %v", opened, exchanges, err)
			}
			if err := verifyIdentity(result, sampleUser); err != nil {
				t.Fatal(err)
			}
		})
	}
}
