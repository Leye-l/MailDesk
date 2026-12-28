package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func extReq(handler http.Handler, method, path, key string, body any) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:23180"+path, reader)
	req.Host = "127.0.0.1:23180"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestExternalAPIAuthAndLifecycle(t *testing.T) {
	d := testDesk(t)
	h := d.router("127.0.0.1:23180")

	// Enabled by default without API key -> 200 immediately!
	rec := extReq(h, "GET", "/v1/health", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 by default (no-key local mode), got %d (%s)", rec.Code, rec.Body.String())
	}

	// Cross-site browser requests are blocked (403) even in no-key mode.
	evilReq := httptest.NewRequest("GET", "http://127.0.0.1:23180/v1/health", nil)
	evilReq.Host = "127.0.0.1:23180"
	evilReq.Header.Set("Origin", "https://evil.example")
	evilRec := httptest.NewRecorder()
	h.ServeHTTP(evilRec, evilReq)
	if evilRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin browser request, got %d", evilRec.Code)
	}

	// Disable -> 403.
	if _, err := d.externalAPIAdmin("externalAPISave", externalAPIRequest{Enabled: false, RequireKey: false}); err != nil {
		t.Fatal(err)
	}
	if r := extReq(h, "GET", "/v1/health", "", nil); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when disabled, got %d", r.Code)
	}

	// Enable optional key auth -> auto-generates mdk_ key.
	stRaw, err := d.externalAPIAdmin("externalAPISave", externalAPIRequest{Enabled: true, RequireKey: true})
	if err != nil {
		t.Fatal(err)
	}
	st := stRaw.(externalAPIStatusResponse)
	if !st.Enabled || !st.RequireKey || !st.HasKey || !strings.HasPrefix(st.Key, "mdk_") {
		t.Fatalf("unexpected enabled+key status: %+v", st)
	}

	// Missing or invalid key -> 401.
	if r := extReq(h, "GET", "/v1/health", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", r.Code)
	}
	if r := extReq(h, "GET", "/v1/health", "mdk_wrong", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad key, got %d", r.Code)
	}

	// Valid Bearer key -> 200.
	okRec := extReq(h, "GET", "/v1/health", st.Key, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid Bearer key, got %d (%s)", okRec.Code, okRec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(okRec.Body.Bytes(), &payload); err != nil || payload["ok"] != true {
		t.Fatalf("unexpected health body: %s", okRec.Body.String())
	}

	// Also works with X-API-Key header.
	req := httptest.NewRequest("GET", "http://127.0.0.1:23180/v1/health", nil)
	req.Host = "127.0.0.1:23180"
	req.Header.Set("X-API-Key", st.Key)
	xRec := httptest.NewRecorder()
	h.ServeHTTP(xRec, req)
	if xRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with X-API-Key, got %d", xRec.Code)
	}

	// Rotate key -> old key rejected, new key accepted.
	rotRaw, err := d.externalAPIAdmin("externalAPIRotate", externalAPIRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rot := rotRaw.(externalAPIStatusResponse)
	if rot.Key == st.Key || !strings.HasPrefix(rot.Key, "mdk_") {
		t.Fatalf("key did not rotate: %+v", rot)
	}
	if r := extReq(h, "GET", "/v1/health", st.Key, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("old key should be rejected after rotation, got %d", r.Code)
	}
	if r := extReq(h, "GET", "/v1/health", rot.Key, nil); r.Code != http.StatusOK {
		t.Fatalf("new key should succeed, got %d", r.Code)
	}
}

func TestExternalAPIInboxLatestAndSend(t *testing.T) {
	d := testDesk(t)
	h := d.router("127.0.0.1:23180")
	key := "" // Default no-key local mode.

	seedOAuthAccount(t, d, "bot@outlook.com", "outlook", "rt-bot")

	var sentCount int
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Host, "login.microsoftonline.com"):
			return jsonHTTPResp(200, map[string]any{
				"access_token": "tok-read-bot",
				"expires_in":   3600,
				"token_type":   "Bearer",
			}), nil
		case strings.Contains(r.URL.String(), "/api/v2.0/me/mailfolders/Inbox/messages"):
			return jsonHTTPResp(200, map[string]any{
				"value": []map[string]any{
					{
						"Id":               "m-bot-1",
						"Subject":          "安全验证码",
						"BodyPreview":      "验证码：902418",
						"ReceivedDateTime": "2026-12-23T15:00:00Z",
						"From":             map[string]any{"EmailAddress": map[string]any{"Name": "Auth", "Address": "auth@site.test"}},
					},
				},
			}), nil
		case strings.Contains(r.URL.String(), "/api/v2.0/me/messages/m-bot-1"):
			return jsonHTTPResp(200, map[string]any{
				"Id":               "m-bot-1",
				"Subject":          "安全验证码",
				"BodyPreview":      "验证码：902418",
				"ReceivedDateTime": "2026-12-23T15:00:00Z",
				"Body":             map[string]any{"ContentType": "Text", "Content": "您好，验证码：902418，5分钟有效。"},
			}), nil
		case strings.Contains(r.URL.String(), "/api/v2.0/me/sendmail"):
			sentCount++
			return jsonHTTPResp(http.StatusAccepted, map[string]any{}), nil
		default:
			return jsonHTTPResp(404, nil), nil
		}
	})
	d.transport = mockRT
	d.identityTransport = mockRT

	// 1. Live refresh + latest code extraction via /v1/inbox/latest.
	rec := extReq(h, "GET", "/v1/inbox/latest?email=bot@outlook.com&refresh=1", key, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/inbox/latest failed: %d %s", rec.Code, rec.Body.String())
	}
	var latestResp struct {
		OK   bool `json:"ok"`
		Data struct {
			Found         bool   `json:"found"`
			ExtractedCode string `json:"extractedCode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &latestResp); err != nil {
		t.Fatal(err)
	}
	if !latestResp.OK || !latestResp.Data.Found || latestResp.Data.ExtractedCode != "902418" {
		t.Fatalf("unexpected /v1/inbox/latest response: %s", rec.Body.String())
	}

	// 2. Direct send via /v1/send and check atomic delivery log.
	sendRec := extReq(h, "POST", "/v1/send", key, map[string]any{
		"sender":    "bot@outlook.com",
		"recipient": "target@qq.com",
		"subject":   "API 通知",
		"body":      "这是一封通过外部 API 发送的邮件。",
		"format":    "Text",
	})
	if sendRec.Code != http.StatusOK || sentCount != 1 {
		t.Fatalf("/v1/send failed: %d (sent=%d) %s", sendRec.Code, sentCount, sendRec.Body.String())
	}
	var logState string
	if err := d.db.QueryRow(`SELECT r.state FROM items i JOIN delivery_results r ON r.log_id=i.id WHERE i.kind='log' AND i.recipient='target@qq.com'`).Scan(&logState); err != nil || logState != "accepted" {
		t.Fatalf("expected accepted delivery log, got state=%q err=%v", logState, err)
	}
}

func TestExternalAPITaskCreateConcurrency50(t *testing.T) {
	d := testDesk(t)
	h := d.router("127.0.0.1:23180")
	key := "" // Default no-key local mode.

	for i := range 25 {
		seedOAuthAccount(t, d, fmt.Sprintf("sender%02d@outlook.com", i), "outlook", fmt.Sprintf("rt-%d", i))
	}
	if _, err := d.customersAPI(context.Background(), "customersSave", customerRequest{
		Email: "client@qq.com",
		Name:  "测试客户",
	}); err != nil {
		t.Fatal(err)
	}
	savedTmpl, err := save(d.db, item{Kind: "template", Label: "API模板", Subject: "你好", Body: "测试正文", Format: "Text"})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := savedTmpl.(item)

	rec := extReq(h, "POST", "/v1/tasks", key, map[string]any{
		"Name":                   "API 高并发任务",
		"TemplateID":             tmpl.ID,
		"TemplateUpdated":        tmpl.Updated,
		"UseAllAvailableSenders": true,
		"AllCustomers":           true,
		"Goal":                   0,
		"Concurrency":            25,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/tasks create failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		OK   bool        `json:"ok"`
		Data taskSummary `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.OK || created.Data.Concurrency != 25 || len(created.Data.Senders) != 25 {
		t.Fatalf("unexpected task summary: %+v", created.Data)
	}

	cancelRec := extReq(h, "POST", fmt.Sprintf("/v1/tasks/%d/cancel", created.Data.ID), key, nil)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("/v1/tasks cancel failed: %d %s", cancelRec.Code, cancelRec.Body.String())
	}
}

func TestExternalAPILegacyMigration(t *testing.T) {
	d := testDesk(t)
	if _, err := d.db.Exec(`DROP TABLE external_api_settings;
		CREATE TABLE external_api_settings(
			id INTEGER PRIMARY KEY CHECK(id=1),
			enabled INTEGER NOT NULL DEFAULT 0,
			key_hash TEXT NOT NULL DEFAULT '',
			key_blob BLOB,
			updated TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO external_api_settings(id, enabled, key_hash, updated) VALUES(1, 0, '', '');`); err != nil {
		t.Fatal(err)
	}
	if err := initExternalAPI(d.db); err != nil {
		t.Fatalf("legacy migration failed: %v", err)
	}
	st, err := d.readExternalAPIStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.RequireKey {
		t.Fatalf("expected migrated enabled=true requireKey=false, got %+v", st)
	}
}
