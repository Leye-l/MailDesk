package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestForbiddenDoesNotMarkReauthAndThrottleCodeClassifiesThrottled(t *testing.T) {
	// 1) Outlook HTTP 403 with known quota code classifies as throttled and keeps auth intact.
	d, q := taskFixture(t, 2, 4)
	d.db.Exec("DELETE FROM auth_sessions")
	d.mu.Lock()
	d.volatile = map[int64]sessionRow{}
	d.mu.Unlock()
	for idx, id := range q.SenderIDs {
		sender := fmt.Sprintf("task-sender-%d@example.org", idx)
		ext := externalSession{
			Token:     "tok-" + sender,
			Refresh:   "ref-" + sender,
			Client:    managedClient,
			Tenant:    "common",
			Sender:    sender,
			Mode:      "refresh",
			Transport: "outlook",
			Expires:   time.Now().Add(time.Hour),
		}
		if err := d.storeLogin(t.Context(), id, sender, managedClient, "common", "refresh", savedLogin{External: &ext, Expires: ext.Expires}, true); err != nil {
			t.Fatal(err)
		}
	}

	var calls atomic.Int32
	d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		if n == 1 {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"ErrorExceededMessageLimit","message":"private"}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusAccepted,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})
	q.Concurrency = 1
	s := createTestTask(t, d, q)
	startTestTask(t, d, s, false)
	done := waitTask(t, d, s.ID, "completed")
	if done.Accepted != 3 || done.Throttled != 1 || done.Unauthorized != 0 {
		t.Fatalf("expected 3 accepted + 1 throttled on 403 ErrorExceededMessageLimit, got %+v", done)
	}
	info0, err := d.sessionInfo(item{ID: q.SenderIDs[0], Sender: "task-sender-0@example.org"})
	if err != nil || info0.State == "reauth" {
		t.Fatalf("403 quota must NOT mark sender reauth: state=%+v err=%v", info0, err)
	}

	// 2) Generic HTTP 403 still retires sender for current run WITHOUT marking reauth,
	// while HTTP 401 DOES mark reauth.
	var mode atomic.Int32
	d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		auth := req.Header.Get("Authorization")
		if strings.Contains(auth, "task-sender-0@example.org") && mode.Load() == 0 {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"ErrorAccessDenied","message":"private"}}`)),
			}, nil
		}
		if strings.Contains(auth, "task-sender-1@example.org") && mode.Load() == 1 {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"InvalidAuthenticationToken","message":"private"}}`)),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(""))}, nil
	})

	q2 := q
	q2.Name = "403 generic check"
	s2 := createTestTask(t, d, q2)
	startTestTask(t, d, s2, false)
	done2 := waitTask(t, d, s2.ID, "completed")
	if done2.Unauthorized != 1 || done2.Accepted != 3 {
		t.Fatalf("expected 1 unauthorized + 3 accepted on generic 403, got %+v", done2)
	}
	info0, err = d.sessionInfo(item{ID: q.SenderIDs[0], Sender: "task-sender-0@example.org"})
	if err != nil || info0.State == "reauth" {
		t.Fatalf("generic HTTP 403 should preserve stored auth instead of forcing reauth: %+v %v", info0, err)
	}

	mode.Store(1)
	q3 := q
	q3.Name = "401 real auth failure check"
	s3 := createTestTask(t, d, q3)
	startTestTask(t, d, s3, false)
	done3 := waitTask(t, d, s3.ID, "completed")
	if done3.Unauthorized != 1 || done3.Accepted != 3 {
		t.Fatalf("expected 1 unauthorized + 3 accepted on 401, got %+v", done3)
	}
	info1, err := d.sessionInfo(item{ID: q.SenderIDs[1], Sender: "task-sender-1@example.org"})
	if err != nil || info1.State != "reauth" {
		t.Fatalf("HTTP 401 should mark sender reauth: %+v %v", info1, err)
	}
}

func TestBatchAuthRecoveryRestoresValidAndClassifiesFailures(t *testing.T) {
	d := testDesk(t)
	if err := initTasks(d.db); err != nil {
		t.Fatal(err)
	}

	type accSpec struct {
		sender string
		mode   string
	}
	specs := []accSpec{
		{"alive@outlook.com", "refresh"},
		{"revoked@outlook.com", "refresh"},
		{"transient@outlook.com", "refresh"},
		{"smtp-only@163.com", "smtp"},
	}
	ids := map[string]int64{}
	for _, sp := range specs {
		if _, err := addAddresses(d.db, action{Text: sp.sender}); err != nil {
			t.Fatal(err)
		}
		id, err := accountKey(d.db, sp.sender)
		if err != nil {
			t.Fatal(err)
		}
		ids[sp.sender] = id
		if sp.mode == "smtp" {
			cfg := smtpConfig{Provider: "163", Sender: sp.sender, Username: sp.sender, Host: "smtp.163.com", Port: 465, Security: "tls", Password: "synthetic-smtp-password"}
			if err = d.storeLogin(t.Context(), id, sp.sender, smtpRegistration, smtpRegistration, "smtp", savedLogin{SMTP: &cfg}, true); err != nil {
				t.Fatal(err)
			}
		} else {
			ext := externalSession{
				Token:     "old-tok-" + sp.sender,
				Refresh:   "ref-" + sp.sender,
				Client:    managedClient,
				Tenant:    "common",
				Sender:    sp.sender,
				Mode:      "refresh",
				Transport: "outlook",
				Expires:   time.Now().Add(-time.Minute),
			}
			if err = d.storeLogin(t.Context(), id, sp.sender, managedClient, "common", "refresh", savedLogin{External: &ext, Expires: ext.Expires}, true); err != nil {
				t.Fatal(err)
			}
		}
		d.markReauth(id)
	}

	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "/oauth2/v2.0/token") {
			body, _ := io.ReadAll(req.Body)
			text := string(body)
			switch {
			case strings.Contains(text, "ref-alive%40outlook.com"):
				return jsonHTTP(200, `{"access_token":"fresh-alive","refresh_token":"rot-alive","expires_in":3600,"token_type":"Bearer","scope":"https://outlook.office.com/Mail.Send offline_access"}`), nil
			case strings.Contains(text, "ref-revoked%40outlook.com"):
				return jsonHTTP(400, `{"error":"invalid_grant","error_description":"AADSTS70000: revoked"}`), nil
			case strings.Contains(text, "ref-transient%40outlook.com"):
				return jsonHTTP(503, `{"error":"temporarily_unavailable"}`), nil
			}
		}
		if strings.HasPrefix(req.URL.String(), "https://outlook.office.com/api/v2.0/me") {
			return jsonHTTP(200, `{"EmailAddress":"alive@outlook.com"}`), nil
		}
		return jsonHTTP(404, `{}`), nil
	})

	startSnap, err := d.startAuthRecovery(t.Context(), authRecoveryRequest{Concurrency: 4})
	if err != nil {
		t.Fatal(err)
	}
	if startSnap.Total != 3 || startSnap.Skipped != 1 {
		t.Fatalf("unexpected start snapshot: %+v", startSnap)
	}

	deadline := time.Now().Add(5 * time.Second)
	var final authRecoverySnapshot
	for time.Now().Before(deadline) {
		final = d.authRecoveryStatus()
		if !final.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if final.Running {
		t.Fatalf("recovery did not finish: %+v", final)
	}
	if final.Recovered != 1 || final.PermanentFailed != 1 || final.TransientFailed != 1 || final.Skipped != 1 {
		t.Fatalf("unexpected recovery results: %+v", final)
	}
	if final.AvailableTotal != 1 || final.ReauthRemaining != 3 {
		t.Fatalf("unexpected live counts after recovery: %+v", final)
	}

	aliveInfo, err := d.sessionInfo(item{ID: ids["alive@outlook.com"], Sender: "alive@outlook.com"})
	if err != nil || aliveInfo.State != "remembered" || !aliveInfo.AutoRenew {
		t.Fatalf("alive account should be restored to remembered + autoRenew: %+v err=%v", aliveInfo, err)
	}
	senders, err := d.availableTaskSenders(context.Background())
	if err != nil || len(senders) != 1 || senders[0].Sender != "alive@outlook.com" {
		t.Fatalf("recovered account should be immediately usable for tasks: %+v err=%v", senders, err)
	}
}
