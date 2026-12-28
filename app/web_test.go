package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

func testDesk(t *testing.T) *desk {
	t.Helper()
	db, err := openStore(filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d := &desk{db: db}
	if err := initPreferences(db); err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(context.Background(), "config", action{Text: "11111111-2222-3333-4444-555555555555"}); err != nil {
		t.Fatal(err)
	}
	return d
}
func TestStoreWorkflow(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()
	if _, err := addAddresses(d.db, action{Text: "a@example.com\nb@example.com----fake----fake----fake"}); err == nil {
		t.Fatal("mixed file")
	}
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatal("partial import")
	}
	var b strings.Builder
	for i := range 17 {
		fmt.Fprintf(&b, "test%d@example.com\n", i)
	}
	b.WriteString("TEST1@example.com\nbad\n")
	for range 2 {
		if _, err := addAddresses(d.db, action{Text: b.String(), Item: item{Label: "工作"}}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := listing(d.db, action{Item: item{Kind: "account"}, Query: "工作", Page: 2})
	if err != nil {
		t.Fatal(err)
	}
	v := res.(map[string]any)
	if v["total"] != 17 || len(v["items"].([]item)) != 7 {
		t.Fatal("page or deduplication")
	}
	old, err := save(d.db, item{Kind: "draft", Subject: "first"})
	if err != nil {
		t.Fatal(err)
	}
	edited := old.(item)
	edited.Subject = "second"
	if _, err = save(d.db, edited); err != nil {
		t.Fatal(err)
	}
	if _, err = save(d.db, old.(item)); err == nil {
		t.Fatal("overwriting a newer edit")
	}
	if _, err = d.handle(ctx, "delete", action{Item: old.(item)}); err == nil {
		t.Fatal("deleting newer edit")
	}
}
func TestConfirmation(t *testing.T) {
	for _, scenario := range []string{"cancel", "wrong account", "confirmed", "throttle", "removed", "changed draft", "deleted draft"} {
		t.Run(scenario, func(t *testing.T) {
			d := testDesk(t)
			ctx := context.Background()
			mail := item{Kind: "draft", Sender: "one@example.com", Recipient: "two@example.com", Subject: "Hello", Body: "Private test body"}
			if _, err := addAddresses(d.db, action{Text: mail.Sender}); err != nil {
				t.Fatal(err)
			}
			saved, err := save(d.db, mail)
			if err != nil {
				t.Fatal(err)
			}
			mail = saved.(item)
			d.auth = func(context.Context, string, string) (public.AuthResult, error) {
				var res public.AuthResult
				res.Account.PreferredUsername = mail.Sender
				if scenario == "wrong account" {
					res.Account.PreferredUsername = mail.Recipient
				}
				res.AccessToken = "unit-test"
				res.GrantedScopes = []string{"Mail.Send"}
				return res, nil
			}
			calls := 0
			d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				raw, _ := io.ReadAll(req.Body)
				if !strings.Contains(string(raw), mail.Body) || strings.Contains(string(raw), "changed text") {
					t.Error("confirmed content changed")
				}
				code := 202
				if scenario == "throttle" {
					code = 429
				}
				return &http.Response{StatusCode: code, Body: http.NoBody}, nil
			})
			res, err := d.authorize(ctx, mail)
			if scenario == "wrong account" {
				if err == nil || d.pending != nil || calls != 0 {
					t.Fatal("wrong account")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			key := res.(map[string]string)["ticket"]
			if calls != 0 || len(res.(map[string]string)) != 2 {
				t.Fatal("must wait for explicit confirmation")
			}
			if scenario == "removed" {
				_, err = d.db.Exec("DELETE FROM items WHERE kind='account'")
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "changed draft" {
				m := mail
				m.Body = "changed text"
				if _, err = save(d.db, m); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "deleted draft" {
				if _, err := d.db.Exec("DELETE FROM items WHERE kind='draft'"); err != nil {
					t.Fatal(err)
				}
			}
			_, err = d.finish(ctx, key, scenario != "cancel")
			stale := scenario == "removed" || scenario == "changed draft" || scenario == "deleted draft"
			if (err != nil) != (stale || scenario == "throttle") {
				t.Fatalf("finish %v", err)
			}
			if _, err = d.finish(ctx, key, true); err == nil {
				t.Fatal("already consumed")
			}
			want := 1
			if scenario == "cancel" || stale {
				want = 0
			}
			if calls != want {
				t.Fatalf("calls=%d", calls)
			}
			var logs, drafts int
			if err = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log' AND body=''").Scan(&logs); err != nil || logs != want {
				t.Fatal("log content")
			}
			if err = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='draft'").Scan(&drafts); err != nil || (drafts == 0) != (scenario == "confirmed" || scenario == "deleted draft") {
				t.Fatal("draft state")
			}
		})
	}
}
func TestLocalInterface(t *testing.T) {
	host := "127.0.0.1:23456"
	h := testDesk(t).router(host)
	for _, origin := range []string{"http://" + host, "", "https://example.org"} {
		req := httptest.NewRequest("POST", "http://"+host+"/api/list", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Maildesk", "3")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if (rec.Code == 200) != (origin == "http://"+host) {
			t.Fatalf("origin handling: %d", rec.Code)
		}
	}
}
