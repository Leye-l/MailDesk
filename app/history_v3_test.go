//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

func TestRegistrationAndIdentity(t *testing.T) {
	d, msg := deliveryFixture(t)
	ctx := t.Context()
	const app = "12345678-2222-3333-4444-123456789012"
	for _, directoryName := range []string{"common", "consumers", "organizations", "12345678-2222-3333-4444-987654321011"} {
		if _, err := d.handle(ctx, "config", action{Text: app, Tenant: directoryName}); err != nil {
			t.Fatal(err)
		}
		for _, op := range []string{"home", "list"} {
			raw, err := d.handle(ctx, op, action{})
			if err != nil {
				t.Fatal(err)
			}
			read := raw.(map[string]any)
			if read["client"] != app || read["tenant"] != directoryName {
				t.Fatal("login options not persisted")
			}
			if op == "list" && len(read["checks"].(map[int64]string)) > 0 {
				t.Fatal("verification shown for different authority")
			}
		}
		realAuth := d.auth
		d.auth = func(ctx context.Context, id, tenant string) (public.AuthResult, error) {
			if id != app || tenant != directoryName {
				t.Fatal("wrong application or directory")
			}
			return realAuth(ctx, id, tenant)
		}
		mailbox := listedV3(t, d.db, "account")[0]
		if _, err := d.verify(ctx, mailbox); err != nil {
			t.Fatal(err)
		}
		if log := listedV3(t, d.db, "log"); len(log) > 0 {
			t.Fatal("verification tried to send mail")
		}
		d.auth = realAuth
	}
	for _, bad := range []string{"https://example.org", "common/login", "example.org", "../invalid"} {
		if _, err := d.handle(ctx, "config", action{Text: app, Tenant: bad}); err == nil {
			t.Fatal("invalid authority")
		}
	}
	res, _ := d.auth(ctx, app, "common")
	for _, scope := range []string{"Mail.Send", "MAIL.SEND", "https://graph.microsoft.com/mail.send"} {
		res.GrantedScopes = []string{"openid", scope}
		if err := verifyIdentity(res, msg.Sender); err != nil {
			t.Fatal(err)
		}
	}
	for _, scopes := range [][]string{nil, {"openid"}, {"Mail.Send.Shared"}, {"https://example.org/Mail.Send"}} {
		res.GrantedScopes = scopes
		if err := verifyIdentity(res, msg.Sender); err == nil {
			t.Fatal("missing send permission accepted")
		}
	}
	res.GrantedScopes = []string{"Mail.Send"}
	res.DeclinedScopes = []string{"https://graph.microsoft.com/Mail.Send"}
	d.auth = func(context.Context, string, string) (public.AuthResult, error) { return res, nil }
	if _, err := d.authorize(ctx, msg); err == nil || d.pending != nil {
		t.Fatal("declined mail scope")
	}
	res.DeclinedScopes = nil
	res.ExpiresOn = time.Now().Add(-1 * time.Minute)
	if _, err := d.authorize(ctx, msg); err == nil || d.pending != nil {
		t.Fatal("expired login")
	}
	if _, err := setRegistration(d.db, "", "invalid"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.authorize(ctx, msg); err == nil {
		t.Fatal("empty registration")
	}
}

func TestSignInDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		input   error
		message string
	}{
		{context.Canceled, "取消"}, {context.DeadlineExceeded, "超时"},
		{errors.New("AADSTS50011: private"), "localhost"}, {errors.New("AADSTS50194: private"), "租户"},
		{errors.New("AADSTS700016: private"), "未找到"}, {errors.New("AADSTS7000218: private"), "公共客户端"},
		{errors.New("AADSTS65001: private"), "委托权限"}, {errors.New("AADSTS65004: private"), "取消"},
		{errors.New("access_denied private"), "未授予"}, {errors.New("declined scopes private"), "Mail.Send"},
		{errors.New("private"), "未完成"},
	} {
		got := signInError(tc.input).Error()
		if !strings.Contains(got, tc.message) || strings.Contains(got, "private") {
			t.Fatalf("diagnostic: %s", got)
		}
	}
}

func TestGraphReceiptDiagnostics(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 30, 0, 500000000, time.UTC)
	for seconds, value := range map[int64]string{89: "89", 13: now.Add(13 * time.Second).Format(http.TimeFormat), 0: "negative"} {
		if got := waitSeconds(value, now); got != seconds {
			t.Errorf("%s => %d", value, got)
		}
	}
	for _, raw := range []string{"", "-1", "1.5", "999999999999999999999", "Wed, 21 Oct 2015 07:28:00 GMT", "private"} {
		if waitSeconds(raw, now) != 0 {
			t.Fatal("invalid retry header accepted")
		}
	}
	cases := []struct {
		httpCode               int
		state, graphCode, hint string
	}{
		{429, "throttled", "", "47 秒"}, {401, "unauthorized", "", "401"}, {403, "unauthorized", "", "Mail.Send"},
		{404, "rejected", "MailboxNotEnabledForRESTAPI", "Exchange Online"}, {400, "rejected", "ErrorInvalidRecipients", "收件地址"},
		{413, "rejected", "", "邮件过大"}, {400, "rejected", "private", "附件"}, {307, "unknown", "", "已发送"}, {503, "unknown", "", "已发送"}, {408, "unknown", "", "已发送"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d_%s", tc.httpCode, tc.graphCode), func(t *testing.T) {
			d, msg := deliveryFixture(t)
			draft := saveMessage(t, d.db, msg, nil)
			n := 0
			d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				n++
				body := fmt.Sprintf(`{"error":{"code":%q,"message":"private"}}`, tc.graphCode)
				return &http.Response{StatusCode: tc.httpCode, Header: http.Header{"Retry-After": []string{"47"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			key := deliveryTicket(t, d, draft, nil)
			host := "127.0.0.1:23456"
			req := httptest.NewRequest("POST", "http://"+host+"/api/confirm", strings.NewReader(fmt.Sprintf(`{"Ticket":%q}`, key)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Maildesk", "3")
			req.Header.Set("Origin", "http://"+host)
			w := httptest.NewRecorder()
			d.router(host).ServeHTTP(w, req)
			if n != 1 || w.Code != 400 || w.Header().Get("X-Maildesk-Outcome") != tc.state || !strings.Contains(w.Body.String(), tc.hint) || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("calls=%d code=%d header=%v body=%s", n, w.Code, w.Header(), w.Body.String())
			}
			raw, err := visibleRows(d.db, action{Item: item{Kind: "log", Sender: strings.ToUpper(msg.Sender)}, Status: tc.state})
			if err != nil {
				t.Fatal(err)
			}
			data := raw.(map[string]any)
			logs := data["items"].([]item)
			if len(logs) != 1 {
				t.Fatal("record not found")
			}
			info := data["outcomes"].(map[int64]outcome)[logs[0].ID]
			if info.State != tc.state || info.DraftID != draft.ID || info.Revised {
				t.Fatal("wrong result link")
			}
			b, _ := json.Marshal(data)
			if strings.Contains(string(b), "private") || strings.Contains(string(b), "local-fixture-only") {
				t.Fatal("private content in history")
			}
			for _, filter := range []action{{Item: item{Kind: "log", Sender: msg.Recipient}}, {Item: item{Kind: "log"}, Status: "accepted"}} {
				got, e := listing(d.db, filter)
				if e != nil || got.(map[string]any)["total"] != 0 {
					t.Error("wrong sender or outcome matched")
				}
			}
		})
	}
}

func TestUncertainHistoryAndRelatedDraft(t *testing.T) {
	d, msg := deliveryFixture(t)
	files := []attachment{{Name: "notice.txt", Content: []byte("only for original draft")}}
	saved := saveMessage(t, d.db, msg, files)
	ctx := t.Context()
	calls := 0
	d.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("private transport detail")
	})
	ticket := deliveryTicket(t, d, saved, files)
	if _, err := d.finish(ctx, ticket, true); deliveryState(err) != "unknown" {
		t.Fatal("transport interruption not surfaced as uncertain")
	}
	log := listedV3(t, d.db, "log")[0]
	other := saveMessage(t, d.db, msg, nil)
	saved.Subject = "Revised"
	revised := saveMessage(t, d.db, saved, files)
	result, err := linkedDraft(d.db, log)
	if err != nil {
		t.Fatal(err)
	}
	linked := result.(map[string]any)
	if linked["item"] != revised || linked["revised"] != true {
		t.Fatal("wrong linked draft or revision")
	}
	if parts, e := draftFiles(d.db, revised); e != nil || len(parts) != 1 || string(parts[0].Content) != string(files[0].Content) {
		t.Fatal("wrong attachment")
	}
	if prompt, e := unresolved(d.db, other.ID); e != nil || prompt != nil {
		t.Fatal("wrong draft prompted")
	}
	preview, err := previewMessageForUser(d.db, revised, files)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(preview)
	var p struct {
		Review reviewNotice
		ID     int64
	}
	if json.Unmarshal(raw, &p) != nil || p.Review.ID != log.ID || p.ID != revised.ID {
		t.Fatalf("prompt not present: %s", raw)
	}
	for _, id := range []int64{0, log.ID + 1} {
		if _, err := d.approveAfterReview(ctx, revised, files, id, ""); err == nil || d.pending != nil || calls != 1 {
			t.Fatal("missing or stale review accepted")
		}
	}
	a, err := d.approveAfterReview(ctx, revised, files, log.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.finish(ctx, a.(map[string]string)["ticket"], false); err != nil || calls != 1 {
		t.Fatal("review caused an automatic send")
	}
	if _, err = d.handle(ctx, "delete", action{Item: revised}); err != nil {
		t.Fatal(err)
	}
	if _, err = linkedDraft(d.db, log); err == nil {
		t.Fatal("opened unrelated draft")
	}
	if state, e := outcomeFor(d.db, log.ID); e != nil || state.DraftID != 0 || state.State != "unknown" {
		t.Fatal("history did not survive draft deletion")
	}
	if _, err = d.handle(ctx, "delete", action{Item: log}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = d.db.QueryRow("SELECT count(*) FROM delivery_results").Scan(&count); err != nil || count != 0 {
		t.Fatal("history dangling metadata")
	}
}
