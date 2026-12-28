package main

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestTaskPacingValidationAndPersistence(t *testing.T) {
	d, q := taskFixture(t, 2, 4)

	bad := []struct{ minMs, maxMs int }{
		{-1, 1000},
		{1000, -1},
		{5000, 2000},
		{0, maxTaskDelayMs + 1},
		{maxTaskDelayMs + 1, maxTaskDelayMs + 1},
	}
	for _, tc := range bad {
		req := q
		req.DelayMinMs, req.DelayMaxMs = tc.minMs, tc.maxMs
		if _, err := d.createTask(t.Context(), req); err == nil {
			t.Fatalf("expected error for pacing %d..%d", tc.minMs, tc.maxMs)
		}
	}

	q.CreateKey = "22222222-2222-4222-8222-222222222222"
	q.DelayMinMs = 2000
	q.DelayMaxMs = 5000
	s := createTestTask(t, d, q)
	if s.DelayMinMs != 2000 || s.DelayMaxMs != 5000 {
		t.Fatalf("unexpected pacing on created summary: %+v", s)
	}
	replay := createTestTask(t, d, q)
	if replay.ID != s.ID || replay.DelayMinMs != 2000 || replay.DelayMaxMs != 5000 {
		t.Fatalf("unexpected pacing on idempotent replay: %+v", replay)
	}

	raw, err := d.listTasks(taskRequest{Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := raw.(map[string]any)["items"].([]taskSummary)
	if len(items) != 1 || items[0].DelayMinMs != 2000 || items[0].DelayMaxMs != 5000 {
		t.Fatalf("listTasks did not load pacing: %+v", items)
	}

	// Zero pacing leaves legacy request cleanly accepted with zero delay fields.
	qZero := q
	qZero.CreateKey = "33333333-3333-4333-8333-333333333333"
	qZero.DelayMinMs = 0
	qZero.DelayMaxMs = 0
	sZero := createTestTask(t, d, qZero)
	if sZero.DelayMinMs != 0 || sZero.DelayMaxMs != 0 {
		t.Fatalf("expected zero pacing, got %+v", sZero)
	}
}

func TestTaskPacingEnforcesGlobalCadenceAcrossWorkers(t *testing.T) {
	d, q := taskFixture(t, 2, 4)
	q.Concurrency = 2
	q.DelayMinMs = 80
	q.DelayMaxMs = 110

	var mu sync.Mutex
	var times []time.Time
	d.smtpExchange = func(_ context.Context, _ smtpConfig, _ *item, _ []attachment) error {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		return nil
	}

	s := createTestTask(t, d, q)
	start := time.Now()
	startTestTask(t, d, s, false)
	done := waitTask(t, d, s.ID, "completed")
	elapsed := time.Since(start)
	if done.Accepted != 4 || done.Pending != 0 {
		t.Fatalf("unexpected task completion: %+v", done)
	}
	if len(times) != 4 {
		t.Fatalf("expected 4 sends, got %d", len(times))
	}
	if elapsed < 220*time.Millisecond {
		t.Fatalf("paced 4-email task finished too quickly: %v", elapsed)
	}
	for i := 1; i < len(times); i++ {
		gap := times[i].Sub(times[i-1])
		if gap < 65*time.Millisecond {
			t.Fatalf("burst detected between send %d and %d: gap=%v (all=%v)", i-1, i, gap, times)
		}
	}
}

func TestTaskPacingPauseCancelsWaitImmediately(t *testing.T) {
	d, q := taskFixture(t, 1, 3)
	q.Concurrency = 1
	q.DelayMinMs = 12000
	q.DelayMaxMs = 15000

	firstSent := make(chan struct{}, 1)
	d.smtpExchange = func(_ context.Context, _ smtpConfig, _ *item, _ []attachment) error {
		select {
		case firstSent <- struct{}{}:
		default:
		}
		return nil
	}

	s := createTestTask(t, d, q)
	started := startTestTask(t, d, s, false)
	select {
	case <-firstSent:
	case <-time.After(2 * time.Second):
		t.Fatal("first email did not send promptly despite pacing")
	}
	// Give worker a brief moment to persist first result and enter the 12-15s wait.
	time.Sleep(40 * time.Millisecond)

	pauseStart := time.Now()
	cur, err := d.taskSummary(started.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.controlTask(taskRequest{ID: cur.ID, Updated: cur.Updated}, "paused"); err != nil {
		t.Fatal(err)
	}
	paused := waitTask(t, d, started.ID, "paused")
	pauseElapsed := time.Since(pauseStart)
	if pauseElapsed > time.Second {
		t.Fatalf("pause waited on pacing timer instead of cancelling immediately: %v", pauseElapsed)
	}
	if paused.Accepted != 1 || paused.Pending != 2 || paused.Sending != 0 {
		t.Fatalf("unexpected paused counts: %+v", paused)
	}
}
