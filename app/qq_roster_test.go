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
	"sync"
	"testing"
	"time"
)

type qqRosterFixture struct {
	mu           sync.Mutex
	scenario     string
	identity     string
	calls        []string
	active, peak int
}

func (f *qqRosterFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer SYNTHETIC_ROSTER_TOKEN" {
		http.Error(w, "rejected", 403)
		return
	}
	var q map[string]any
	if json.NewDecoder(r.Body).Decode(&q) != nil {
		http.Error(w, "invalid", 400)
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/")
	group, _ := q["group_id"].(string)
	f.mu.Lock()
	f.calls = append(f.calls, action+":"+group)
	scenario, identity := f.scenario, f.identity
	f.active++
	f.peak = max(f.peak, f.active)
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	var data any
	switch action {
	case "get_login_info":
		if identity == "" {
			identity = "99999"
		}
		data = map[string]any{"user_id": identity, "nickname": "合成测试账号"}
	case "get_group_list":
		data = []any{map[string]any{"group_id": "20001", "group_name": "第一测试群", "member_count": 4}, map[string]any{"group_id": 20002, "group_name": "第二测试群", "member_count": 3}}
	case "get_group_member_list":
		if q["no_cache"] != true {
			http.Error(w, "cache flag required", 400)
			return
		}
		if scenario == "failure" && group == "20002" {
			http.Error(w, "SYNTHETIC_PRIVATE_ERROR", 503)
			return
		}
		if scenario == "slow" && group == "20002" {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
		if scenario == "empty" {
			data = []any{}
			break
		}
		if scenario == "wronggroup" {
			data = []any{map[string]any{"group_id": "77777", "user_id": "10001", "role": "member"}}
			break
		}
		if scenario == "invalid" {
			data = []any{map[string]any{"user_id": true, "role": "member"}, map[string]any{"user_id": "10003", "role": "member"}}
			break
		}
		if scenario == "badrole" {
			data = []any{map[string]any{"user_id": "10003", "role": "unexpected"}}
			break
		}
		if group == "20001" {
			data = []any{map[string]any{"user_id": "10001", "role": "member", "card": "成员甲"}, map[string]any{"user_id": "10002", "role": "admin"}, map[string]any{"user_id": "10003", "role": "member", "nickname": "昵称丙"}, map[string]any{"user_id": "010003", "role": "member"}}
		} else {
			data = []any{map[string]any{"user_id": "10001", "role": "owner"}, map[string]any{"user_id": "10002", "role": "member"}, map[string]any{"user_id": "10005", "role": "member", "card": "成员戊"}}
		}
	default:
		http.Error(w, "unexpected action", 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": data})
}
func qqRosterTestConnect(t *testing.T) (*desk, *qqRosterFixture, qqRosterRequest) {
	t.Helper()
	d := testDesk(t)
	f := &qqRosterFixture{}
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	t.Cleanup(d.stopQQRoster)
	value, err := d.api(t.Context(), "qqRosterConnect", apiRequest{QQ: qqRosterRequest{Endpoint: server.URL, Token: "SYNTHETIC_ROSTER_TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(value)
	if strings.Contains(string(encoded), "TOKEN") || strings.Contains(string(encoded), server.URL) {
		t.Fatal("connection receipt exposed credential or endpoint")
	}
	connection := value.(map[string]any)["connectionID"].(string)
	return d, f, qqRosterRequest{ConnectionID: connection, GroupIDs: []string{"20002", "20001"}, Confirm: true}
}
func qqRosterTestStart(t *testing.T, d *desk, q qqRosterRequest) qqRosterRequest {
	t.Helper()
	value, err := d.api(t.Context(), "qqRosterStart", apiRequest{QQ: q})
	if err != nil {
		t.Fatal(err)
	}
	s := value.(qqRosterStatus)
	if s.State != "running" || s.SnapshotKey != "" || len(s.Items) != 0 {
		t.Fatal("start invented completed snapshot", s)
	}
	q.JobID = s.JobID
	return q
}
func qqRosterTestWait(t *testing.T, d *desk, q qqRosterRequest, state string) qqRosterStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		value, err := d.api(t.Context(), "qqRosterStatus", apiRequest{QQ: q})
		if err != nil {
			t.Fatal(err)
		}
		s := value.(qqRosterStatus)
		if s.State == state {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("roster did not reach", state)
	return qqRosterStatus{}
}

func TestQQRosterEndpointAndIDValidation(t *testing.T) {
	for _, good := range []string{"http://127.0.0.1:3000", "http://[::1]:3000", "http://localhost:3000/base-path"} {
		if _, err := normalizeQQRosterEndpoint(good); err != nil {
			t.Fatal(good, err)
		}
	}
	for _, bad := range []string{"https://127.0.0.1:3000", "http://example.org", "http://192.168.1.1:3000", "http://127.0.0.1:3000?access_token=secret", "http://user:pass@127.0.0.1", "http://127.0.0.1/#x", "http://127.0.0.1/../secret", "http://127.0.0.1/%2e%2e", "http://127.0.0.1:0", "http://127.0.0.1:65536", "file:///tmp/test"} {
		if _, err := normalizeQQRosterEndpoint(bad); err == nil {
			t.Fatal("endpoint accepted", bad)
		}
	}
	for _, good := range []string{`"12345"`, `12345`, `"9007199254740991"`, `"9007199254740992"`, `"9223372036854775807"`, `"012345"`, `" 12345"`} {
		if _, err := qqRosterID(json.RawMessage(good)); err != nil {
			t.Fatal(good, err)
		}
	}
	for _, bad := range []string{`"+12345"`, `1.5`, `true`, `null`, `0`, `-1`, `9223372036854775808`} {
		if _, err := qqRosterID(json.RawMessage(bad)); err == nil {
			t.Fatal("invalid ID accepted", bad)
		}
	}
}

func TestQQRosterGlobalRoleExclusionSnapshotAndPagination(t *testing.T) {
	d, f, q := qqRosterTestConnect(t)
	q = qqRosterTestStart(t, d, q)
	s := qqRosterTestWait(t, d, q, "completed")
	if s.Total != 2 || s.Items[0].QQ != "10003" || s.Items[1].QQ != "10005" || s.ExcludedAccounts != 2 || s.RawRows != 7 || s.InvalidRows != 0 || s.SnapshotKey == "" {
		t.Fatal("global exclusion/counts", s)
	}
	q.SnapshotKey = s.SnapshotKey
	copy, err := d.qqRosterSnapshot(q)
	if err != nil {
		t.Fatal(err)
	}
	copy.People[0].Groups[0].Name = "MUTATED"
	copy.People[0].Name = "MUTATED"
	copy.Groups[0].Name = "MUTATED"
	copy.Options.GroupIDs[0] = "MUTATED"
	fresh, err := d.qqRosterSnapshot(q)
	if err != nil || fresh.People[0].Name == "MUTATED" || fresh.People[0].Groups[0].Name == "MUTATED" || fresh.Groups[0].Name == "MUTATED" || fresh.Options.GroupIDs[0] == "MUTATED" {
		t.Fatal("snapshot was not deep cloned", err)
	}
	q.Page, q.PageSize = 99, 1
	value, err := d.api(t.Context(), "qqRosterStatus", apiRequest{QQ: q})
	if err != nil {
		t.Fatal(err)
	}
	last := value.(qqRosterStatus)
	if last.Page != 2 || len(last.Items) != 1 || last.Items[0].QQ != "10005" {
		t.Fatal("status pagination", last)
	}
	for _, bad := range []qqRosterRequest{{ConnectionID: q.ConnectionID, JobID: q.JobID}, {ConnectionID: "stale", JobID: q.JobID, SnapshotKey: q.SnapshotKey}, {ConnectionID: q.ConnectionID, JobID: "stale", SnapshotKey: q.SnapshotKey}} {
		if _, err = d.qqRosterSnapshot(bad); err == nil {
			t.Fatal("stale snapshot accepted")
		}
	}
	f.mu.Lock()
	calls := append([]string{}, f.calls...)
	peak := f.peak
	f.mu.Unlock()
	if peak > qqRosterGroupConcurrency {
		t.Fatal("member reads exceeded the shared concurrency bound", peak)
	}
	for _, call := range calls {
		if !strings.HasPrefix(call, "get_") {
			t.Fatal("non-read action", call)
		}
	}
}

func TestQQRosterAllSourcesAndExplicitRoleInclusion(t *testing.T) {
	d, _, q := qqRosterTestConnect(t)
	no := false
	q.ExcludeAdmins = &no
	q = qqRosterTestStart(t, d, q)
	s := qqRosterTestWait(t, d, q, "completed")
	if s.Total != 4 || s.ExcludedAccounts != 0 || s.Items[0].QQ != "10001" || s.Items[0].SourceCount != 2 || len(s.Items[0].Groups) != 2 {
		t.Fatal("explicit inclusion/multi-source lost", s)
	}
	if s.Items[0].Groups[1].Role != "owner" || s.Items[0].EmailCandidate != "10001@qq.com" {
		t.Fatal("source role or candidate wrong", s.Items[0])
	}
}

func TestQQRosterFailedCancelledAndIdentitySwitchedHaveNoSnapshot(t *testing.T) {
	for _, scenario := range []string{"failure", "empty", "wronggroup", "identity", "slow", "invalid", "badrole"} {
		t.Run(scenario, func(t *testing.T) {
			d, f, q := qqRosterTestConnect(t)
			f.mu.Lock()
			f.scenario = scenario
			if scenario == "identity" {
				f.identity = "99998"
			}
			f.mu.Unlock()
			q = qqRosterTestStart(t, d, q)
			state := "failed"
			if scenario == "slow" {
				time.Sleep(500 * time.Millisecond)
				if _, err := d.api(t.Context(), "qqRosterCancel", apiRequest{QQ: q}); err != nil {
					t.Fatal(err)
				}
				state = "cancelled"
			}
			s := qqRosterTestWait(t, d, q, state)
			if s.SnapshotKey != "" || len(s.Items) != 0 {
				t.Fatal("incomplete extraction published people", s)
			}
			if _, err := d.qqRosterSnapshot(q); err == nil {
				t.Fatal("incomplete snapshot accepted")
			}
			if strings.Contains(s.Error, "PRIVATE") {
				t.Fatal("provider body leaked")
			}
		})
	}
}

func TestQQRosterDisconnectCancelsAndLateResultCannotPublish(t *testing.T) {
	d, f, q := qqRosterTestConnect(t)
	f.mu.Lock()
	f.scenario = "slow"
	f.mu.Unlock()
	q = qqRosterTestStart(t, d, q)
	time.Sleep(400 * time.Millisecond)
	d.qqMu.Lock()
	done := d.qqRoster.job.done
	d.qqMu.Unlock()
	if _, err := d.api(t.Context(), "qqRosterDisconnect", apiRequest{QQ: qqRosterRequest{ConnectionID: q.ConnectionID}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not cancel network read")
	}
	if _, err := d.qqRosterSnapshot(q); err == nil {
		t.Fatal("disconnected snapshot revived")
	}
	d.qqMu.Lock()
	if d.qqRoster.connection != nil || d.qqRoster.snapshot != nil {
		t.Fatal("disconnect retained material")
	}
	d.qqMu.Unlock()
}

func TestQQRosterRequestBoundsAndReadOnlyHTTP(t *testing.T) {
	d, _, q := qqRosterTestConnect(t)
	for _, bad := range []qqRosterRequest{{ConnectionID: q.ConnectionID, GroupIDs: q.GroupIDs}, {ConnectionID: q.ConnectionID, GroupIDs: []string{"20001", "20001"}, Confirm: true}, {ConnectionID: q.ConnectionID, GroupIDs: []string{"999"}, Confirm: true}, {ConnectionID: q.ConnectionID, GroupIDs: make([]string, 201), Confirm: true}} {
		if _, err := d.qqRosterStart(t.Context(), bad); err == nil {
			t.Fatal("invalid start accepted")
		}
	}
	for _, body := range []string{`{"status":"ok","data":[]}`, `{"status":"failed","retcode":0,"data":[]}`, `{"status":"ok","retcode":0,"data":null}`, `{"status":"ok","retcode":0,"data":{}}`, `[]`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		c, err := newQQRosterClient(server.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		var dest []qqRosterGroup
		err = c.call(t.Context(), "get_group_list", struct{}{}, &dest)
		server.Close()
		if err == nil {
			t.Fatal("bad envelope accepted", body)
		}
	}
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer source.Close()
	c, _ := newQQRosterClient(source.URL, "SYNTHETIC_PRIVATE_TOKEN")
	var dest any
	if err := c.call(t.Context(), "get_login_info", struct{}{}, &dest); err == nil || redirected {
		t.Fatal("redirect followed")
	}
	if err := c.call(context.Background(), "send_group_msg", struct{}{}, &dest); err == nil {
		t.Fatal("unapproved action accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.call(ctx, "get_login_info", struct{}{}, &dest); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation lost", err)
	}
}

func TestQQRosterRefreshInvalidatesSnapshotAndWorkerDrainBlocksRestart(t *testing.T) {
	d, _, q := qqRosterTestConnect(t)
	q = qqRosterTestStart(t, d, q)
	s := qqRosterTestWait(t, d, q, "completed")
	q.SnapshotKey = s.SnapshotKey
	if _, err := d.qqRosterGroups(t.Context(), qqRosterRequest{ConnectionID: q.ConnectionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.qqRosterSnapshot(q); err == nil {
		t.Fatal("group refresh left stale import snapshot")
	}
	// An already cancelled worker is not necessarily drained. The independent
	// channel remains guarded even after disconnect clears the connection/job.
	done := make(chan struct{})
	d.qqMu.Lock()
	d.qqRoster.workerDone = done
	d.qqMu.Unlock()
	if _, err := d.qqRosterStart(t.Context(), q); err == nil {
		t.Fatal("started while cancelled worker still draining")
	}
	if _, err := d.qqRosterDisconnect(qqRosterRequest{ConnectionID: q.ConnectionID}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.qqRosterConnect(t.Context(), qqRosterRequest{Endpoint: "http://127.0.0.1:9"}); err == nil || !strings.Contains(err.Error(), "停止") {
		t.Fatal("reconnected while previous worker still draining", err)
	}
	close(done)
}

func TestQQRosterConnectCancellationAndResponseBound(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	d := testDesk(t)
	defer d.stopQQRoster()
	done := make(chan error, 1)
	go func() { _, err := d.qqRosterConnect(t.Context(), qqRosterRequest{Endpoint: server.URL}); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("connect did not start")
	}
	if _, err := d.qqRosterDisconnect(qqRosterRequest{}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled connect published")
		}
	case <-time.After(time.Second):
		t.Fatal("disconnect did not cancel connect")
	}
	large := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat(" ", maxQQRosterBody+1))
	}))
	defer large.Close()
	c, _ := newQQRosterClient(large.URL, "")
	var data any
	if err := c.call(t.Context(), "get_group_list", struct{}{}, &data); err == nil || !strings.Contains(err.Error(), "32 MiB") {
		t.Fatal("oversized response accepted", err)
	}
}
