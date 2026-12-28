package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrentQQRosterMemberPipelineWindow(t *testing.T) {
	var mu sync.Mutex
	var starts []time.Time
	var order []string
	var active, peak atomic.Int32
	second := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			GroupID string `json:"group_id"`
			NoCache bool   `json:"no_cache"`
		}
		if r.URL.Path != "/get_group_member_list" || json.NewDecoder(r.Body).Decode(&q) != nil || !q.NoCache {
			http.Error(w, "unexpected synthetic read", 400)
			return
		}
		n := active.Add(1)
		defer active.Add(-1)
		concurrencyPeak(&peak, n)
		mu.Lock()
		starts = append(starts, time.Now())
		order = append(order, q.GroupID)
		mu.Unlock()
		if q.GroupID == "20001" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": []any{map[string]any{"user_id": "10001", "role": "member", "card": q.GroupID}}})
		if q.GroupID == "20002" {
			close(second)
		}
	}))
	defer server.Close()
	client, err := newQQRosterClient(server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	groups := make([]qqRosterGroup, 6)
	for index := range groups {
		groups[index] = qqRosterGroup{GroupID: fmt.Sprint(20001 + index), MemberCount: 1}
	}
	pipeline := startQQRosterMemberPipeline(t.Context(), client, groups)
	defer pipeline.close()
	concurrentWait(t, second, "second group did not overlap slow first group")
	// The completed second result cannot release a slot by itself. Without any
	// consumer progress, all later groups must remain unstarted.
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	started := len(starts)
	mu.Unlock()
	if started != 2 || peak.Load() != 2 {
		t.Fatal("pipeline accumulated results beyond its two-slot window", started, peak.Load())
	}
	unblock()
	for index, group := range groups {
		members, err := pipeline.next(index)
		if err != nil || len(members) != 1 || members[0].Card != group.GroupID {
			t.Fatal("response was merged in completion order instead of group order", index, err)
		}
		members = nil
		pipeline.release(index)
	}
	pipeline.close()
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 6 || active.Load() != 0 || peak.Load() > 2 {
		t.Fatal("pipeline bound/drain failed", len(starts), active.Load(), peak.Load())
	}
	for index := range starts {
		if order[index] != groups[index].GroupID {
			t.Fatal("new request start order changed", order)
		}
		// Network scheduling adds small timestamp jitter; the service's shared
		// admission interval is350ms, not a separate350ms timer on each worker.
		if index > 0 && starts[index].Sub(starts[index-1]) < 330*time.Millisecond {
			t.Fatal("global group-request interval was multiplied by workers", starts[index].Sub(starts[index-1]))
		}
	}
}

func TestConcurrentQQRosterSourceOrderCancelAndFailure(t *testing.T) {
	for _, scenario := range []string{"success", "cancel", "failure"} {
		t.Run(scenario, func(t *testing.T) {
			d := testDesk(t)
			var active, peak, memberCalls, identityCalls atomic.Int32
			second := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q map[string]any
				if json.NewDecoder(r.Body).Decode(&q) != nil {
					http.Error(w, "invalid fixture", 400)
					return
				}
				var data any
				switch strings.TrimPrefix(r.URL.Path, "/") {
				case "get_login_info":
					identityCalls.Add(1)
					data = map[string]any{"user_id": "99999", "nickname": "合成并发"}
				case "get_group_list":
					var groups []any
					for index := range 3 {
						groups = append(groups, map[string]any{"group_id": fmt.Sprint(20001 + index), "group_name": fmt.Sprintf("原始群%d", index+1), "member_count": 1})
					}
					data = groups
				case "get_group_member_list":
					n := active.Add(1)
					defer active.Add(-1)
					concurrencyPeak(&peak, n)
					if memberCalls.Add(1) == 2 {
						close(second)
					}
					group := q["group_id"].(string)
					if scenario == "cancel" || scenario == "failure" && group == "20001" {
						<-r.Context().Done()
						return
					}
					if scenario == "failure" {
						http.Error(w, "SYNTHETIC_PRIVATE_ERROR", 503)
						return
					}
					if group == "20001" {
						select {
						case <-time.After(850 * time.Millisecond):
						case <-r.Context().Done():
							return
						}
					}
					data = []any{map[string]any{"group_id": group, "user_id": "10001", "role": "member", "card": "原卡片" + group}}
				default:
					http.Error(w, "unexpected read", 404)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": data})
			}))
			defer server.Close()
			defer d.stopQQRoster()
			value, err := d.api(t.Context(), "qqRosterConnect", apiRequest{QQ: qqRosterRequest{Endpoint: server.URL}})
			if err != nil {
				t.Fatal(err)
			}
			q := qqRosterRequest{ConnectionID: value.(map[string]any)["connectionID"].(string), GroupIDs: []string{"20003", "20001", "20002"}, Confirm: true, AutoSaveCustomers: true, CustomerGroup: "合成并发"}
			q = qqRosterTestStart(t, d, q)
			concurrentWait(t, second, "roster requests remained serial")
			if scenario == "cancel" {
				if _, err := d.api(t.Context(), "qqRosterCancel", apiRequest{QQ: q}); err != nil {
					t.Fatal(err)
				}
			}
			want := map[string]string{"success": "completed", "cancel": "cancelled", "failure": "failed"}[scenario]
			status := qqRosterTestWait(t, d, q, want)
			d.qqMu.Lock()
			done := d.qqRoster.workerDone
			d.qqMu.Unlock()
			concurrentWait(t, done, "roster requests leaked after completion/cancellation")
			deadline := time.Now().Add(time.Second)
			for active.Load() != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			var customers int
			if err := d.db.QueryRow("SELECT count(*) FROM customers").Scan(&customers); err != nil {
				t.Fatal(err)
			}
			if active.Load() != 0 || peak.Load() != 2 {
				t.Fatal("roster concurrency/drain incorrect", active.Load(), peak.Load())
			}
			if scenario == "success" {
				if status.Total != 1 || customers != 1 || memberCalls.Load() != 3 || status.RawRows != 3 || identityCalls.Load() < 3 {
					t.Fatal("completed roster lost counts or identity checks", status, customers, identityCalls.Load())
				}
				p := status.Items[0]
				if p.SourceCount != 3 || p.SourceGroupID != "20001" || p.Card != "原卡片20001" || len(p.Groups) != 3 {
					t.Fatal("parallel completion reordered primary source", p)
				}
				for index, group := range p.Groups {
					if group.ID != fmt.Sprint(20001+index) {
						t.Fatal("source group merge order changed", p.Groups)
					}
				}
			} else if customers != 0 || status.SnapshotKey != "" || memberCalls.Load() != 2 || strings.Contains(status.Error, "SYNTHETIC_PRIVATE_ERROR") {
				t.Fatal("canceled/failed reads wrote customers, leaked errors or started later groups", status, customers, memberCalls.Load())
			}
		})
	}
}

func TestConcurrentQQRosterPipelineCanceledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	client := &qqRosterClient{http: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("canceled pipeline reached transport")
		return nil, context.Canceled
	})}}
	pipeline := startQQRosterMemberPipeline(ctx, client, []qqRosterGroup{{GroupID: "20001"}})
	defer pipeline.close()
	if _, err := pipeline.next(0); err != context.Canceled {
		t.Fatal("pre-cancellation not propagated", err)
	}
}
