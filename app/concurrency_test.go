package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedHTTPTransportConfig(t *testing.T) {
	tr := sharedHTTPTransport()
	if tr.MaxIdleConns < 512 || tr.MaxIdleConnsPerHost < 128 || tr.MaxConnsPerHost < 256 || !tr.ForceAttemptHTTP2 {
		t.Fatalf("sharedHTTPTransport not properly pooled: %+v", tr)
	}
}

func TestLoadAllAccountSessionsBatchAndVolatile(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()
	id1 := seedOAuthAccount(t, d, "persisted@outlook.com", "outlook", "rt-1")

	if _, err := addAddresses(d.db, action{Text: "volatile@outlook.com\nunconnected@outlook.com"}); err != nil {
		t.Fatal(err)
	}
	id2, err := accountKey(d.db, "volatile@outlook.com")
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	s2 := externalSession{
		Token: "vol-tok", Refresh: "rt-vol", Client: "11111111-2222-3333-4444-555555555555",
		Tenant: "common", Sender: "volatile@outlook.com", Mode: "refresh", Transport: "graph", Expires: exp,
	}
	if err := d.storeLogin(ctx, id2, s2.Sender, s2.Client, s2.Tenant, "refresh", savedLogin{External: &s2, Expires: exp}, false); err != nil {
		t.Fatal(err)
	}

	entries, err := d.loadAllAccountSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 account entries, got %d", len(entries))
	}
	byID := map[int64]accountSessionEntry{}
	for _, e := range entries {
		byID[e.Account.ID] = e
	}
	if byID[id1].Row == nil || !byID[id1].Persist || byID[id1].Row.Content.External.Refresh != "rt-1" {
		t.Fatalf("persisted account mismatch: %+v", byID[id1])
	}
	if byID[id2].Row == nil || byID[id2].Persist || byID[id2].Row.Content.External.Token != "vol-tok" {
		t.Fatalf("volatile account mismatch: %+v", byID[id2])
	}

	// Filtered batch loader only returns requested IDs.
	filtered, err := d.loadAccountSessionsFiltered(ctx, "", []int64{id1})
	if err != nil || len(filtered) != 1 || filtered[0].Account.ID != id1 {
		t.Fatalf("filtered load mismatch: %+v err=%v", filtered, err)
	}
}

func TestTaskCredentialCacheHitEvictAndExpiry(t *testing.T) {
	c := newTaskCredentialCache()
	c.put(1, &approval{accountID: 1, transport: "outlook", token: "tok-1"}, time.Now().Add(10*time.Minute))
	p, ok := c.get(1)
	if !ok || p.token != "tok-1" || p.transport != "outlook" {
		t.Fatalf("expected cache hit, got ok=%v p=%+v", ok, p)
	}
	c.evict(1)
	if _, ok := c.get(1); ok {
		t.Fatal("expected cache miss after evict")
	}
	// Near-expiry token (within 45s) must not be returned.
	c.put(2, &approval{accountID: 2, transport: "graph", token: "expiring"}, time.Now().Add(10*time.Second))
	if _, ok := c.get(2); ok {
		t.Fatal("near-expiry token should not hit cache")
	}
	// SMTP credential does not expire.
	c.put(3, &approval{accountID: 3, transport: "smtp", smtp: &smtpConfig{Sender: "a@qq.com", Password: "pw"}}, time.Time{})
	p3, ok := c.get(3)
	if !ok || p3.smtp == nil || p3.smtp.Password != "pw" {
		t.Fatalf("expected SMTP cache hit, got ok=%v p=%+v", ok, p3)
	}
	c.clearAll()
	if _, ok := c.get(3); ok {
		t.Fatal("expected miss after clearAll")
	}
}

func TestKeyedFlightDeduplicatesTokenAndSyncStorms(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()
	accID := seedOAuthAccount(t, d, "storm@outlook.com", "outlook", "rt-storm")

	var tokenCalls, listCalls int32
	mockRT := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "login.microsoftonline.com") {
			atomic.AddInt32(&tokenCalls, 1)
			time.Sleep(50 * time.Millisecond)
			return jsonHTTPResp(200, map[string]any{
				"access_token": "tok-dedup",
				"expires_in":   3600,
				"token_type":   "Bearer",
			}), nil
		}
		if strings.Contains(r.URL.String(), "/api/v2.0/me/mailfolders/Inbox/messages") {
			atomic.AddInt32(&listCalls, 1)
			time.Sleep(50 * time.Millisecond)
			return jsonHTTPResp(200, map[string]any{
				"value": []map[string]any{
					{"Id": "m-1", "Subject": "扣重测试", "BodyPreview": "验证码 123456", "ReceivedDateTime": "2026-12-24T01:00:00Z"},
				},
			}), nil
		}
		return jsonHTTPResp(404, nil), nil
	})
	d.transport = mockRT
	d.identityTransport = mockRT

	// Fire 16 concurrent syncs for the exact same account + folder.
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := d.syncInboxAccount(ctx, inboxRequest{AccountID: accID, Folder: "inbox", Limit: 10})
			if err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent sync error: %v", err)
	}
	if atomic.LoadInt32(&tokenCalls) != 1 || atomic.LoadInt32(&listCalls) != 1 {
		t.Fatalf("expected singleflight dedup (1 token call, 1 list call), got token=%d list=%d", tokenCalls, listCalls)
	}
}

func TestHostLimiterCaps163WhileAllowingOutlookHighConcurrency(t *testing.T) {
	var lim hostLimiter
	ctx := context.Background()

	var active163, peak163 int32
	var wg sync.WaitGroup
	for range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := lim.Acquire(ctx, "imap.163.com")
			if err != nil {
				t.Errorf("acquire failed: %v", err)
				return
			}
			cur := atomic.AddInt32(&active163, 1)
			for {
				prev := atomic.LoadInt32(&peak163)
				if cur <= prev || atomic.CompareAndSwapInt32(&peak163, prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			atomic.AddInt32(&active163, -1)
			release()
		}()
	}
	wg.Wait()
	if peak := atomic.LoadInt32(&peak163); peak > 8 || peak < 4 {
		t.Fatalf("expected imap.163.com peak concurrency in [4, 8], got %d", peak)
	}
}

func TestExternalAPIConcurrentSendAcrossAccountsAndSameSender(t *testing.T) {
	d := testDesk(t)
	h := d.router("127.0.0.1:23180")
	for i := range 10 {
		seedOAuthAccount(t, d, fmt.Sprintf("api%02d@outlook.com", i), "outlook", fmt.Sprintf("rt-api-%d", i))
	}

	var active, peak, totalSent, sameSenderViolations int32
	var mu sync.Mutex
	inFlight := map[string]bool{}
	d.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		tok := r.Header.Get("Authorization")
		mu.Lock()
		if inFlight[tok] {
			atomic.AddInt32(&sameSenderViolations, 1)
		}
		inFlight[tok] = true
		mu.Unlock()

		cur := atomic.AddInt32(&active, 1)
		for {
			prev := atomic.LoadInt32(&peak)
			if cur <= prev || atomic.CompareAndSwapInt32(&peak, prev, cur) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		atomic.AddInt32(&totalSent, 1)

		mu.Lock()
		delete(inFlight, tok)
		mu.Unlock()
		return jsonHTTPResp(http.StatusAccepted, map[string]any{}), nil
	})

	// 10 accounts x 3 concurrent sends = 30 simultaneous /v1/send calls.
	var wg sync.WaitGroup
	errs := make(chan string, 30)
	for i := range 10 {
		for j := range 3 {
			wg.Add(1)
			go func(accIdx, msgIdx int) {
				defer wg.Done()
				rec := extReq(h, "POST", "/v1/send", "", map[string]any{
					"sender":    fmt.Sprintf("api%02d@outlook.com", accIdx),
					"recipient": fmt.Sprintf("dest-%d-%d@example.org", accIdx, msgIdx),
					"subject":   fmt.Sprintf("并发测试 %d-%d", accIdx, msgIdx),
					"body":      "并发发信内容",
					"format":    "Text",
				})
				if rec.Code != http.StatusOK {
					errs <- fmt.Sprintf("send %d-%d failed: %d %s", accIdx, msgIdx, rec.Code, rec.Body.String())
				}
			}(i, j)
		}
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
	if atomic.LoadInt32(&totalSent) != 30 {
		t.Fatalf("expected 30 sent, got %d", totalSent)
	}
	if atomic.LoadInt32(&sameSenderViolations) != 0 {
		t.Fatalf("same-sender concurrency violation detected: %d", sameSenderViolations)
	}
	if atomic.LoadInt32(&peak) < 4 {
		t.Fatalf("expected cross-account parallelism (peak >= 4), got %d", peak)
	}
	// Health endpoint reports upgraded concurrency bounds.
	hRec := extReq(h, "GET", "/v1/health", "", nil)
	var health struct {
		OK   bool `json:"ok"`
		Data struct {
			MaxTaskConcurrency  int `json:"maxTaskConcurrency"`
			MaxInboxConcurrency int `json:"maxInboxConcurrency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(hRec.Body.Bytes(), &health); err != nil || health.Data.MaxTaskConcurrency != 100 || health.Data.MaxInboxConcurrency != 64 {
		t.Fatalf("unexpected health concurrency metadata: %s", hRec.Body.String())
	}
}

func TestInboxSyncStateUnreadMigration(t *testing.T) {
	d := testDesk(t)
	accID := seedOAuthAccount(t, d, "mig@outlook.com", "outlook", "rt-mig")
	// Simulate pre-v3.34 inbox_sync_state table without unread_count column.
	if _, err := d.db.Exec(`DROP TABLE inbox_sync_state;
		CREATE TABLE inbox_sync_state(
			account_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
			folder TEXT NOT NULL DEFAULT 'inbox',
			protocol TEXT NOT NULL DEFAULT '',
			last_sync TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			message_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(account_id, folder)
		);
		INSERT INTO inbox_messages(account_id,account_email,folder,remote_id,subject,received_at,is_read,synced_at)
		VALUES(?, 'mig@outlook.com', 'inbox', 'r1', 'Unread', '2026-12-24T01:00:00Z', 0, '2026-12-24T01:00:00Z'),
		      (?, 'mig@outlook.com', 'inbox', 'r2', 'Read',   '2026-12-24T01:01:00Z', 1, '2026-12-24T01:01:00Z');
		INSERT INTO inbox_sync_state(account_id,folder,protocol,last_sync,last_error,message_count)
		VALUES(?, 'inbox', 'outlook', '2026-12-24T01:01:00Z', '', 2);`, accID, accID, accID); err != nil {
		t.Fatal(err)
	}
	if err := initInbox(d.db); err != nil {
		t.Fatalf("initInbox unread migration failed: %v", err)
	}
	var msgCnt, unreadCnt int
	if err := d.db.QueryRow("SELECT message_count,unread_count FROM inbox_sync_state WHERE account_id=? AND folder='inbox'", accID).Scan(&msgCnt, &unreadCnt); err != nil {
		t.Fatal(err)
	}
	if msgCnt != 2 || unreadCnt != 1 {
		t.Fatalf("expected message_count=2 unread_count=1 after migration, got %d / %d", msgCnt, unreadCnt)
	}
}

func TestHighConcurrencyTaskRun60Workers(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	// Seed 60 connected sender accounts (above the previous 50-worker cap).
	for i := range 60 {
		seedOAuthAccount(t, d, fmt.Sprintf("pool%02d@outlook.com", i), "outlook", fmt.Sprintf("rt-pool-%d", i))
	}
	// Seed 120 customers.
	var custLines strings.Builder
	for i := range 120 {
		fmt.Fprintf(&custLines, "rcpt%03d@example.com\n", i)
	}
	previewRaw, err := d.customersAPI(ctx, "customersPreview", customerRequest{Text: custLines.String(), Format: "txt"})
	if err != nil {
		t.Fatal(err)
	}
	preview := previewRaw.(customerImportReport)
	if _, err := d.customersAPI(ctx, "customersImport", customerRequest{
		Text:       custLines.String(),
		Format:     "txt",
		PreviewKey: preview.PreviewKey,
	}); err != nil {
		t.Fatal(err)
	}

	savedTmpl, err := save(d.db, item{Kind: "template", Label: "高并发模板", Subject: "高并发测试", Body: "测试内容", Format: "Text"})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := savedTmpl.(item)

	var active, peak, totalSent int32
	var senderMu sync.Mutex
	inFlightToken := map[string]bool{}
	var duplicateSenderViolation int32

	d.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		tok := r.Header.Get("Authorization")
		senderMu.Lock()
		if inFlightToken[tok] {
			atomic.AddInt32(&duplicateSenderViolation, 1)
		}
		inFlightToken[tok] = true
		senderMu.Unlock()

		cur := atomic.AddInt32(&active, 1)
		for {
			prev := atomic.LoadInt32(&peak)
			if cur <= prev || atomic.CompareAndSwapInt32(&peak, prev, cur) {
				break
			}
		}
		time.Sleep(35 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		atomic.AddInt32(&totalSent, 1)

		senderMu.Lock()
		delete(inFlightToken, tok)
		senderMu.Unlock()

		return jsonHTTPResp(http.StatusAccepted, map[string]any{}), nil
	})

	createdRaw, err := d.createTask(ctx, taskRequest{
		Name:                   "60并发任务",
		TemplateID:             tmpl.ID,
		TemplateUpdated:        tmpl.Updated,
		UseAllAvailableSenders: true,
		AllCustomers:           true,
		Goal:                   0,
		Concurrency:            60,
	})
	if err != nil {
		t.Fatalf("createTask failed: %v", err)
	}
	created := createdRaw.(taskSummary)
	if created.Concurrency != 60 || created.Total != 120 {
		t.Fatalf("unexpected created task: %+v", created)
	}

	if _, err := d.startTask(ctx, taskRequest{ID: created.ID, Updated: created.Updated, Confirm: true}, false); err != nil {
		t.Fatalf("startTask failed: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		s, e := d.taskSummary(created.ID)
		if e != nil {
			t.Fatal(e)
		}
		if s.State == "completed" {
			if s.Accepted != 120 || atomic.LoadInt32(&totalSent) != 120 {
				t.Fatalf("expected 120 accepted, got accepted=%d sent=%d", s.Accepted, totalSent)
			}
			if atomic.LoadInt32(&duplicateSenderViolation) != 0 {
				t.Fatalf("per-sender exclusivity violated %d times", duplicateSenderViolation)
			}
			if atomic.LoadInt32(&peak) < 15 {
				t.Fatalf("expected high parallel concurrency (peak >= 15), got %d", peak)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("timed out waiting for 60-worker task completion")
}
