package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type qqPipelineFixture struct {
	gateAfter                                               int
	retryAfter                                              string
	mu                                                      sync.Mutex
	count                                                   int
	levels                                                  map[string]int
	delay                                                   time.Duration
	gate                                                    chan struct{}
	starts                                                  []time.Time
	ids                                                     []string
	active, peak, profiles, failures, status, identityCalls int
	identity                                                string
}

func (f *qqPipelineFixture) serve(w http.ResponseWriter, r *http.Request) {
	var q map[string]any
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		http.Error(w, "fixture invalid input", 400)
		return
	}
	var data any
	switch strings.TrimPrefix(r.URL.Path, "/") {
	case "get_login_info":
		f.mu.Lock()
		f.identityCalls++
		identity := f.identity
		f.mu.Unlock()
		if identity == "" {
			identity = "99999"
		}
		data = map[string]any{"user_id": identity, "nickname": "pipeline mock"}
	case "get_group_list":
		data = []any{map[string]any{"group_id": "20001", "group_name": "pipeline synthetic", "member_count": f.count}}
	case "get_group_member_list":
		if q["no_cache"] != true {
			http.Error(w, "list must be fresh", 400)
			return
		}
		members := make([]any, f.count)
		for n := range members {
			members[n] = map[string]any{"user_id": strconv.Itoa(10000 + n), "role": "member", "level": 999, "qq_level": 0}
		}
		data = members
	case "get_group_member_info":
		if q["no_cache"] != false {
			http.Error(w, "profile must reuse roster", 400)
			return
		}
		id, _ := q["user_id"].(string)
		f.mu.Lock()
		f.profiles++
		f.active++
		f.peak = max(f.peak, f.active)
		f.ids = append(f.ids, id)
		f.starts = append(f.starts, time.Now())
		delay, gate := f.delay, f.gate
		if f.gateAfter > 0 && f.profiles <= f.gateAfter {
			gate = nil
		}
		fail := f.failures > 0
		if fail {
			f.failures--
		}
		status := f.status
		retryAfter := f.retryAfter
		level, known := f.levels[id]
		f.mu.Unlock()
		defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
		if fail {
			if retryAfter == "" {
				retryAfter = "1"
			}
			w.Header().Set("Retry-After", retryAfter)
			if status == 0 {
				status = 429
			}
			http.Error(w, "PRIVATE_THROTTLE_BODY", status)
			return
		}
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-r.Context().Done():
				return
			}
		}
		profile := map[string]any{"user_id": id, "group_id": "20001", "level": 999}
		if known {
			profile["qq_level"] = level
		}
		data = profile
	default:
		http.Error(w, "fixture unexpected action", 404)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": data})
}
func qqPipelineDesk(t *testing.T, count int) (*desk, *qqPipelineFixture, qqRosterRequest) {
	t.Helper()
	d := testDesk(t)
	f := &qqPipelineFixture{count: count, levels: map[string]int{}}
	for n := 0; n < count; n++ {
		f.levels[strconv.Itoa(10000+n)] = 16 + n
	}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	t.Cleanup(d.stopQQRoster)
	raw, err := d.qqRosterConnect(t.Context(), qqRosterRequest{Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return d, f, qqRosterRequest{ConnectionID: raw.(map[string]any)["connectionID"].(string), GroupIDs: []string{"20001"}, Confirm: true, MinimumQQLevel: 16}
}
func qqPipelineDrain(t *testing.T, d *desk) {
	t.Helper()
	d.qqMu.Lock()
	done := d.qqRoster.workerDone
	d.qqMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("pipeline worker not drained")
		}
	}
}

func TestQQRosterPipelinePreviewIsSeparateAndWorkersBounded(t *testing.T) {
	for _, workers := range []int{2, 4} {
		t.Run(strconv.Itoa(workers), func(t *testing.T) {
			d, f, q := qqPipelineDesk(t, 6)
			q.LevelWorkers = workers
			f.delay = 400 * time.Millisecond
			f.gate = make(chan struct{})
			q = qqRosterTestStart(t, d, q)
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				f.mu.Lock()
				n := f.profiles
				f.mu.Unlock()
				if n >= workers {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			preview, err := d.qqRosterPreview(q)
			if err != nil {
				t.Fatal(err)
			}
			if len(preview.People) != 6 || preview.LevelTotal != 6 || preview.PendingLevel != 6 || preview.Options.LevelWorkers != workers {
				t.Fatal("candidate preview not frozen separately", preview)
			}
			for _, p := range preview.People {
				if p.LevelState != "pending" || p.QQLevel != nil {
					t.Fatal("preview invented checked level", p)
				}
			}
			preview.People[0].Name = "MUTATED"
			preview.People[0].Groups[0].Name = "MUTATED"
			preview.Options.GroupIDs[0] = "MUTATED"
			fresh, _ := d.qqRosterPreview(q)
			if fresh.People[0].Name == "MUTATED" || fresh.People[0].Groups[0].Name == "MUTATED" || fresh.Options.GroupIDs[0] == "MUTATED" {
				t.Fatal("preview shares mutable fields")
			}
			if _, err = d.qqRosterSnapshot(q); err == nil {
				t.Fatal("pending preview was treated as importable final snapshot")
			}
			close(f.gate)
			status := qqRosterTestWait(t, d, q, "completed")
			qqPipelineDrain(t, d)
			if status.LevelChecked != 6 || status.FreshChecks != 6 || status.CacheHits != 0 || status.PendingLevel != 0 || !status.CanRefilterLevels {
				t.Fatal("completed pipeline stats wrong", status)
			}
			q.SnapshotKey = status.SnapshotKey
			snapshot, err := d.qqRosterSnapshot(q)
			if err != nil || len(snapshot.EvaluatedPeople) != 6 {
				t.Fatal("evaluated immutable set missing", err)
			}
			for _, p := range snapshot.People {
				if p.LevelState != "passed" || p.LevelSource != "fresh" || p.LevelCheckedAt == "" {
					t.Fatal("fresh provenance missing", p)
				}
			}
			f.mu.Lock()
			peak := f.peak
			starts := append([]time.Time{}, f.starts...)
			f.mu.Unlock()
			if peak > workers || peak < 2 {
				t.Fatal("worker bound/concurrency not observed", peak, workers)
			}
			sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
			for n := 1; n < len(starts); n++ {
				if starts[n].Sub(starts[n-1]) < 120*time.Millisecond {
					t.Fatal("per-worker rather than global rate limit", starts[n].Sub(starts[n-1]))
				}
			}
		})
	}
}

func TestQQRosterPipelineCacheHitsMissingOnlyAndForceRefresh(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 3)
	q = qqRosterTestStart(t, d, q)
	first := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	firstCalls := f.profiles
	f.levels["10000"] = 99
	f.mu.Unlock()
	q = qqRosterTestStart(t, d, q)
	second := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	secondCalls := f.profiles
	f.mu.Unlock()
	if first.FreshChecks != 3 || firstCalls != 3 || secondCalls != 3 || second.CacheHits != 3 || second.FreshChecks != 0 || *second.Items[0].QQLevel != 16 || second.Items[0].LevelSource != "cache" {
		t.Fatal("cache not reused with original timestamp/value", second)
	}
	// Remove one entry: only that missing profile is looked up, not all cached IDs.
	d.qqMu.Lock()
	source := d.qqRoster.connection.client.base
	login := d.qqRoster.connection.identity.UserID
	d.qqMu.Unlock()
	key, err := qqLevelCacheSource(source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.db.Exec("DELETE FROM qq_level_cache WHERE source=? AND login_qq=? AND qq=?", key, login, "10001"); err != nil {
		t.Fatal(err)
	}
	q = qqRosterTestStart(t, d, q)
	missing := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	if missing.CacheHits != 2 || missing.FreshChecks != 1 {
		t.Fatal("missing-only lookup wrong", missing)
	}
	q.ForceLevelRefresh = true
	q = qqRosterTestStart(t, d, q)
	forced := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	if forced.CacheHits != 0 || forced.FreshChecks != 3 || *forced.Items[0].QQLevel != 99 || forced.Items[0].LevelSource != "fresh" {
		t.Fatal("force refresh did not bypass cache", forced)
	}
}

func TestQQRosterPipelineRetryCooldownBoundAndCancel(t *testing.T) {
	t.Run("retry-success", func(t *testing.T) {
		d, f, q := qqPipelineDesk(t, 2)
		f.failures = 1
		q = qqRosterTestStart(t, d, q)
		status := qqRosterTestWait(t, d, q, "completed")
		qqPipelineDrain(t, d)
		if status.FreshChecks != 2 {
			t.Fatal("retry counted as another checked account", status)
		}
		f.mu.Lock()
		calls := f.profiles
		times := append([]time.Time{}, f.starts...)
		f.mu.Unlock()
		sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
		if calls != 3 || times[1].Sub(times[0]) < 900*time.Millisecond {
			t.Fatal("retry-after did not cool all worker starts", calls, times)
		}
	})
	t.Run("max-two-retries", func(t *testing.T) {
		d, f, q := qqPipelineDesk(t, 1)
		f.failures = 9
		f.status = 503
		q = qqRosterTestStart(t, d, q)
		status := qqRosterTestWait(t, d, q, "failed")
		qqPipelineDrain(t, d)
		f.mu.Lock()
		calls := f.profiles
		f.mu.Unlock()
		if calls != 3 || status.SnapshotKey != "" || strings.Contains(status.Error, "PRIVATE") {
			t.Fatal("retry unbounded or error leaked", status, calls)
		}
		if _, err := d.qqRosterPreview(q); err == nil {
			t.Fatal("failed preview retained")
		}
	})
	t.Run("cancel-during-backoff", func(t *testing.T) {
		d, f, q := qqPipelineDesk(t, 1)
		f.failures = 9
		q = qqRosterTestStart(t, d, q)
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			f.mu.Lock()
			n := f.profiles
			f.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := d.stopQQRosterAndWait(ctx); err != nil {
			t.Fatal("shutdown did not cancel retry sleep", err)
		}
	})
}

func TestQQRosterPipelineNoCacheCommitOnIdentityChange(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 2)
	f.gate = make(chan struct{})
	q = qqRosterTestStart(t, d, q)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := f.profiles
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.mu.Lock()
	f.identity = "99998"
	f.mu.Unlock()
	close(f.gate)
	status := qqRosterTestWait(t, d, q, "failed")
	qqPipelineDrain(t, d)
	if status.SnapshotKey != "" {
		t.Fatal("identity change published snapshot")
	}
	d.qqMu.Lock()
	source := d.qqRoster.connection.client.base
	d.qqMu.Unlock()
	entries, err := d.qqLevelCacheLoad(t.Context(), source, "99999", []string{"10000", "10001"}, time.Now())
	if err != nil || len(entries) != 0 {
		t.Fatal("unverified account result entered cache", err, entries)
	}
	for _, workers := range []int{-1, 33, 1000} {
		bad := q
		bad.LevelWorkers = workers
		if _, err = d.qqRosterStart(t.Context(), bad); err == nil {
			t.Fatal(fmt.Sprintf("invalid worker count %d accepted", workers))
		}
	}
}

func TestQQRosterPipelineCancelledKnownLevelsPersistOnlyAfterIdentityCheck(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(strconv.FormatBool(changed), func(t *testing.T) {
			d, f, q := qqPipelineDesk(t, 4)
			f.gate = make(chan struct{})
			f.gateAfter = 1
			q = qqRosterTestStart(t, d, q)
			deadline := time.Now().Add(2 * time.Second)
			checked := false
			for time.Now().Before(deadline) {
				status, err := d.qqRosterAPI(t.Context(), "qqRosterStatus", q)
				if err != nil {
					t.Fatal(err)
				}
				if status.(qqRosterStatus).LevelChecked >= 1 {
					checked = true
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if !checked {
				t.Fatal("no known completed profile before cancellation")
			}
			if changed {
				f.mu.Lock()
				f.identity = "99998"
				f.mu.Unlock()
			}
			if _, err := d.qqRosterCancel(q); err != nil {
				t.Fatal(err)
			}
			qqPipelineDrain(t, d)
			d.qqMu.Lock()
			source := d.qqRoster.connection.client.base
			d.qqMu.Unlock()
			entries, err := d.qqLevelCacheLoad(t.Context(), source, "99999", []string{"10000", "10001", "10002", "10003"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if changed && len(entries) != 0 {
				t.Fatal("changed identity retained cancelled result", entries)
			}
			if !changed && len(entries) != 1 {
				t.Fatal("verified known cancelled progress was lost", entries)
			}
			if _, err = d.qqRosterPreview(q); err == nil {
				t.Fatal("cancelled preview must not remain importable")
			}
		})
	}
}
func TestQQRosterPipelineLongRetryAfterDoesNotRetryEarly(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 1)
	f.failures = 9
	f.retryAfter = "120"
	q = qqRosterTestStart(t, d, q)
	status := qqRosterTestWait(t, d, q, "failed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	calls := f.profiles
	f.mu.Unlock()
	if calls != 1 || !strings.Contains(status.Error, "等待时间超过") {
		t.Fatal("long provider cooldown truncated or retried early", calls, status)
	}
}

func TestQQRosterPipelineForceUnknownDoesNotReviveOldCache(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 1)
	q = qqRosterTestStart(t, d, q)
	qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	delete(f.levels, "10000")
	f.mu.Unlock()
	q.ForceLevelRefresh = true
	q = qqRosterTestStart(t, d, q)
	forced := qqRosterTestWait(t, d, q, "failed")
	qqPipelineDrain(t, d)
	if forced.UnknownLevel != 1 {
		t.Fatal("force unknown must remain unknown", forced)
	}
	d.qqMu.Lock()
	source := d.qqRoster.connection.client.base
	d.qqMu.Unlock()
	cache, err := d.qqLevelCacheLoad(t.Context(), source, "99999", []string{"10000"}, time.Now())
	if err != nil || len(cache) != 0 {
		t.Fatal("force unknown left old known cache", err, cache)
	}
	q.ForceLevelRefresh = false
	q = qqRosterTestStart(t, d, q)
	later := qqRosterTestWait(t, d, q, "failed")
	qqPipelineDrain(t, d)
	if later.CacheHits != 0 || later.UnknownLevel != 1 || later.FreshChecks != 1 {
		t.Fatal("normal run revived removed known level", later)
	}
}
func TestQQRosterPipelineHugeRetryAfterIsNeverShortened(t *testing.T) {
	for _, header := range []string{"9999999999", "99999999999999999999999999999999"} {
		if qqRosterRetryAfter(header) <= 30*time.Second {
			t.Fatal("huge retry-after was shortened", header)
		}
	}
	d, f, q := qqPipelineDesk(t, 1)
	f.failures = 9
	f.retryAfter = "9999999999"
	q = qqRosterTestStart(t, d, q)
	status := qqRosterTestWait(t, d, q, "failed")
	qqPipelineDrain(t, d)
	f.mu.Lock()
	calls := f.profiles
	f.mu.Unlock()
	if calls != 1 || !strings.Contains(status.Error, "等待时间超过") {
		t.Fatal("huge cooldown retried early", calls, status)
	}
}
