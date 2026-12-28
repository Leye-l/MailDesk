package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

func TestConcurrentImport(t *testing.T) {
	data := "\ufeffAlice@example.com\r\n\r\n" + strings.Repeat("alice@example.com\nwrong\nbob@example.com\n", 10000)
	for _, n := range []int{1, 2, 8, 32} {
		r, err := importAddresses(strings.NewReader(data), n)
		if err != nil || r.Duplicates != 19999 || r.Invalid != 10000 || strings.Join(r.Addresses, " ") != "Alice@example.com bob@example.com" {
			t.Fatalf("workers=%d: %s %v", n, r.summary(), err)
		}
	}
}

func TestRejectMixedInput(t *testing.T) {
	for _, s := range []string{"a@example.com----fake----fake----fake", "a@example.com,other", "a@example.com\tother", strings.Repeat("a", 5000)} {
		r, err := importAddresses(strings.NewReader("b@example.com\n"+s), 4)
		if err == nil || len(r.Addresses) > 0 || strings.Contains(err.Error(), s) {
			t.Fatal("mixed file must fail closed")
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCompose(t *testing.T) {
	for _, tc := range []struct {
		name, confirm, user string
		code, logins, calls int
		wantErr             bool
	}{
		{"accepted", "LOGIN\nSEND", "a@example.com", 202, 1, 1, false},
		{"cancel", "no", "", 0, 0, 0, false},
		{"cancelAfterLogin", "LOGIN\nno", "a@example.com", 0, 1, 0, false},
		{"differentAccount", "LOGIN\nSEND", "b@example.com", 0, 1, 0, true},
		{"rateLimited", "LOGIN\nSEND", "a@example.com", 429, 1, 1, true},
		{"noPermission", "LOGIN\nSEND", "a@example.com", 403, 1, 1, true},
		{"redirect", "LOGIN\nSEND", "a@example.com", 307, 1, 1, true},
		{"uncertain", "LOGIN\nSEND", "a@example.com", 503, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logins, calls := 0, 0
			auth := func(context.Context, string) (public.AuthResult, error) {
				logins++
				var res public.AuthResult
				res.Account.PreferredUsername = tc.user
				res.AccessToken = "test-only"
				res.GrantedScopes = []string{"Mail.Send"}
				return res, nil
			}
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != "https://graph.microsoft.com/v1.0/me/sendMail" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer test-only" {
					t.Fatal("wrong request")
				}
				var payload struct {
					Message struct {
						Subject      string
						Body         struct{ Content string }
						ToRecipients []struct{ EmailAddress struct{ Address string } }
					}
					SaveToSentItems bool
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				m := payload.Message
				if !payload.SaveToSentItems || m.Subject != "测试" || m.Body.Content != "line1\nline2" || len(m.ToRecipients) != 1 || m.ToRecipients[0].EmailAddress.Address != "to@example.com" {
					t.Fatal("wrong payload")
				}
				return &http.Response{StatusCode: tc.code, Header: http.Header{"Location": []string{"https://example.invalid"}}, Body: io.NopCloser(strings.NewReader("test-only"))}, nil
			})
			in := strings.NewReader("1\nto@example.com\n测试\nline1\nline2\n.\n" + tc.confirm + "\n")
			var out strings.Builder
			err := compose(context.Background(), report{Addresses: []string{"a@example.com"}}, in, &out, auth, transport)
			if (err != nil) != tc.wantErr || logins != tc.logins || calls != tc.calls || strings.Contains(out.String()+fmt.Sprint(err), "test-only") {
				t.Fatalf("login=%d calls=%d err=%v", logins, calls, err)
			}
		})
	}
}

func BenchmarkImport100k(b *testing.B) {
	var data strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&data, "user%06d@example.com\n", i)
	}
	for _, n := range []int{1, 8} {
		b.Run(fmt.Sprintf("workers%d", n), func(b *testing.B) {
			for b.Loop() {
				r, e := importAddresses(strings.NewReader(data.String()), n)
				if e != nil || len(r.Addresses) != 100000 {
					b.Fatal("unexpected row count")
				}
			}
		})
	}
}
