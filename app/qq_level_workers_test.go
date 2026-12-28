package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestQQLevelWorkersManualRangeAndDefault(t *testing.T) {
	for _, workers := range []int{0, 1, 2, 4, 8, 32} {
		t.Run(strconv.Itoa(workers), func(t *testing.T) {
			d, f, q := qqPipelineDesk(t, 0)
			q.LevelWorkers = workers
			q = qqRosterTestStart(t, d, q)
			status := qqRosterTestWait(t, d, q, "completed")
			qqPipelineDrain(t, d)
			want := workers
			if want == 0 {
				want = defaultQQLevelWorkers
			}
			if status.Options.LevelWorkers != want || status.Options.MinimumQQLevel != 16 || status.LevelTotal != 0 {
				t.Fatal("manual worker option was clamped or default changed", status.Options)
			}
			f.mu.Lock()
			calls := f.profiles
			f.mu.Unlock()
			if calls != 0 {
				t.Fatal("empty fixture queried any profiles", calls)
			}
		})
	}
}

func TestQQLevelWorkersRejectOutOfRangeBeforeJob(t *testing.T) {
	d, _, q := qqPipelineDesk(t, 0)
	for _, workers := range []int{-1000, -1, 33, 1000} {
		q.LevelWorkers = workers
		if _, err := d.api(t.Context(), "qqRosterStart", apiRequest{QQ: q}); err == nil || err.Error() != "等级查询并发数应为 1 到 32 的整数" {
			t.Fatal("invalid worker count was accepted or has wrong guidance", workers, err)
		}
		d.qqMu.Lock()
		job := d.qqRoster.job
		d.qqMu.Unlock()
		if job != nil {
			t.Fatal("invalid workers started a job")
		}
	}
	// The HTTP API still rejects non-integer JSON rather than truncating it.
	const host = "127.0.0.1:23917"
	for _, raw := range []string{`1.5`, `"8"`, `true`, `1e2`} {
		body := `{"QQ":{"Confirm":true,"LevelWorkers":` + raw + `}}`
		req := httptest.NewRequest("POST", "http://"+host+"/api/qqRosterStart", strings.NewReader(body))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-Maildesk", "3")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		d.router(host).ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatal("non-integer workers passed HTTP decode", raw, w.Code, w.Body.String())
		}
	}
}

func TestQQLevelWorkersBoundedAndGloballyPaced(t *testing.T) {
	// A small synthetic set observes worker bounds without opening 32 delayed
	// requests or bypassing the production 150ms shared request limiter.
	for _, workers := range []int{1, 8, 32} {
		t.Run(strconv.Itoa(workers), func(t *testing.T) {
			d, f, q := qqPipelineDesk(t, 4)
			q.LevelWorkers = workers
			f.delay = 400 * time.Millisecond
			q = qqRosterTestStart(t, d, q)
			status := qqRosterTestWait(t, d, q, "completed")
			qqPipelineDrain(t, d)
			f.mu.Lock()
			peak, calls := f.peak, f.profiles
			starts := append([]time.Time{}, f.starts...)
			f.mu.Unlock()
			if peak < 1 || peak > min(workers, 4) || calls != 4 || status.FreshChecks != 4 || status.Options.LevelWorkers != workers {
				t.Fatal("manual workers were ignored or exceeded", workers, peak, calls, status)
			}
			if workers > 1 && peak < 2 {
				t.Fatal("parallel execution was not observed", workers, peak)
			}
			sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
			for n := 1; n < len(starts); n++ {
				if starts[n].Sub(starts[n-1]) < 120*time.Millisecond {
					t.Fatal("raising worker capacity weakened shared request pacing", workers, starts[n].Sub(starts[n-1]))
				}
			}
		})
	}
}

func TestQQLevelWorkersMaximumCancelsAndDrains(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 128)
	q.LevelWorkers = maxQQLevelWorkers
	f.gate = make(chan struct{})
	q = qqRosterTestStart(t, d, q)
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		started := f.profiles
		f.mu.Unlock()
		if started >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("high worker pool did not begin synthetic work")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	cancelled, err := d.qqRosterCancel(q)
	if err != nil || cancelled.(qqRosterStatus).State != "cancelled" || cancelled.(qqRosterStatus).SnapshotKey != "" {
		t.Fatal("cancelled high-worker job published a snapshot", cancelled, err)
	}
	if err := d.stopQQRosterAndWait(ctx); err != nil {
		t.Fatal("high worker cancellation did not drain", err)
	}
	qqPipelineDrain(t, d)
	d.qqMu.Lock()
	cleared := d.qqRoster.connection == nil && d.qqRoster.job == nil && d.qqRoster.snapshot == nil && d.qqRoster.preview == nil
	d.qqMu.Unlock()
	if !cleared {
		t.Fatal("shutdown retained high-worker runtime or snapshot")
	}
	deadline = time.Now().Add(time.Second)
	for {
		f.mu.Lock()
		active, peak := f.active, f.peak
		f.mu.Unlock()
		if active == 0 {
			if peak > maxQQLevelWorkers {
				t.Fatal("high-worker limit exceeded", peak)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled HTTP requests remain active", active)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestQQLevelWorkersMaximumKeepsSharedRetryCooldown(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 2)
	q.LevelWorkers = maxQQLevelWorkers
	f.failures = 1
	q = qqRosterTestStart(t, d, q)
	status := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	calls := f.profiles
	starts := append([]time.Time{}, f.starts...)
	f.mu.Unlock()
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	if calls != 3 || status.FreshChecks != 2 || starts[1].Sub(starts[0]) < 900*time.Millisecond {
		t.Fatal("32-worker configuration weakened global Retry-After", calls, status, starts)
	}
}
