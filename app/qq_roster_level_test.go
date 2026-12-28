package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type qqRosterLevelFixture struct {
	mu                          sync.Mutex
	scenario                    string
	levels                      map[string]string
	profileCalls                []string
	profileGroups               []string
	active, peak, identityCalls int
}

func (f *qqRosterLevelFixture) serve(w http.ResponseWriter, r *http.Request) {
	var q map[string]any
	if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer SYNTHETIC_LEVEL_TOKEN" || json.NewDecoder(r.Body).Decode(&q) != nil {
		http.Error(w, "bad synthetic request", 403)
		return
	}
	f.mu.Lock()
	f.active++
	f.peak = max(f.peak, f.active)
	scenario := f.scenario
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	action := strings.TrimPrefix(r.URL.Path, "/")
	var data any
	switch action {
	case "get_login_info":
		f.mu.Lock()
		f.identityCalls++
		identity := "99999"
		if scenario == "identity_after_levels" && len(f.profileCalls) > 0 {
			identity = "99998"
		}
		f.mu.Unlock()
		data = map[string]any{"user_id": identity, "nickname": "等级模拟账号"}
	case "get_group_list":
		data = []any{map[string]any{"group_id": "20001", "group_name": "等级群甲", "member_count": 7}, map[string]any{"group_id": "20002", "group_name": "等级群乙", "member_count": 3}}
	case "get_group_member_list":
		group, _ := q["group_id"].(string)
		if scenario == "cap" {
			members := make([]any, maxQQRosterLevelAccounts+1)
			for n := range members {
				members[n] = map[string]any{"user_id": strconv.Itoa(100000 + n), "role": "member", "level": 999, "qq_level": 0}
			}
			data = members
			break
		}
		if group == "20001" {
			data = []any{
				map[string]any{"user_id": "10001", "role": "member", "level": 999, "qq_level": 0},
				map[string]any{"user_id": "10002", "role": "member", "level": 1, "qq_level": 0},
				map[string]any{"user_id": "10003", "role": "member", "level": 999, "qq_level": 999},
				map[string]any{"user_id": "10004", "role": "member", "level": 999},
				map[string]any{"user_id": "10005", "role": "member", "level": 999},
				map[string]any{"user_id": "99999", "role": "member", "level": 999},
				map[string]any{"user_id": "10006", "role": "member", "is_robot": true, "level": 999},
			}
		} else {
			data = []any{map[string]any{"user_id": "10001", "role": "member", "level": 1}, map[string]any{"user_id": "10002", "role": "member", "level": 999}, map[string]any{"user_id": "10004", "role": "admin", "level": 999}}
		}
	case "get_group_member_info":
		id, idOK := q["user_id"].(string)
		group, groupOK := q["group_id"].(string)
		if !idOK || !groupOK || q["no_cache"] != false {
			http.Error(w, "profile arguments are not fixed canonical strings", 400)
			return
		}
		f.mu.Lock()
		f.profileCalls = append(f.profileCalls, id)
		f.profileGroups = append(f.profileGroups, group)
		level, hasLevel := f.levels[id]
		f.mu.Unlock()
		if scenario == "slow" {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
		if scenario == "http_error" {
			http.Error(w, "PRIVATE_LEVEL_ERROR", 503)
			return
		}
		if scenario == "envelope_error" {
			fmt.Fprint(w, `{"status":"failed","retcode":200,"data":null,"message":"PRIVATE_LEVEL_ERROR"}`)
			return
		}
		profile := map[string]any{"user_id": id, "group_id": group, "level": 999}
		if scenario == "wrong_user" {
			profile["user_id"] = "88888"
		}
		if scenario == "wrong_group" {
			profile["group_id"] = "28888"
		}
		if scenario == "missing_user" {
			delete(profile, "user_id")
		}
		if scenario == "missing_group" {
			delete(profile, "group_id")
		}
		if scenario != "all_unknown" && hasLevel {
			profile["qq_level"] = json.RawMessage(level)
		}
		data = profile
	default:
		http.Error(w, "unexpected level action", 404)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": data})
}
func qqRosterLevelDesk(t *testing.T, scenario string) (*desk, *qqRosterLevelFixture, qqRosterRequest) {
	t.Helper()
	d := testDesk(t)
	f := &qqRosterLevelFixture{scenario: scenario, levels: map[string]string{"10001": "15", "10002": `"16"`, "10003": "0", "10005": "null"}}
	s := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(s.Close)
	t.Cleanup(d.stopQQRoster)
	value, err := d.qqRosterConnect(t.Context(), qqRosterRequest{Endpoint: s.URL, Token: "SYNTHETIC_LEVEL_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	return d, f, qqRosterRequest{ConnectionID: value.(map[string]any)["connectionID"].(string), GroupIDs: []string{"20001", "20002"}, Confirm: true, MinimumQQLevel: 16, SkipSelf: true, SkipBots: true}
}

func TestQQRosterAccountLevelStrictParsing(t *testing.T) {
	for raw, want := range map[string]int{"0": 0, `"0"`: 0, `"0000"`: 0, "16": 16, `"016"`: 16, `"00016"`: 16, "999": 999} {
		got := qqRosterAccountLevel(json.RawMessage(raw))
		if got == nil || *got != want {
			t.Fatal("valid account level rejected", raw)
		}
	}
	for _, raw := range []string{"", `null`, `true`, `false`, `-1`, `16.0`, `1e1`, `"+16"`, `" 16"`, `"16 "`, `"１６"`, `1000`, `"1000"`, `{}`, `[]`} {
		if qqRosterAccountLevel(json.RawMessage(raw)) != nil {
			t.Fatal("invalid account level accepted", raw)
		}
	}
}

func TestQQRosterLevelFilterAfterGlobalExclusionAndDedup(t *testing.T) {
	d, f, q := qqRosterLevelDesk(t, "")
	q = qqRosterTestStart(t, d, q)
	status := qqRosterLevelWait(t, d, q, "completed")
	if status.LevelTotal != 4 || status.LevelChecked != 4 || status.ExcludedLowLevel != 2 || status.UnknownLevel != 1 || status.ExcludedAccounts != 3 || status.Total != 1 || status.Items[0].QQ != "10002" || status.Items[0].QQLevel == nil || *status.Items[0].QQLevel != 16 {
		t.Fatal("account-level counts or threshold equality", status)
	}
	if status.Options.MinimumQQLevel != 16 || len(status.Warnings) == 0 {
		t.Fatal("missing frozen threshold/warning", status)
	}
	f.mu.Lock()
	calls := append([]string{}, f.profileCalls...)
	groups := append([]string{}, f.profileGroups...)
	peak := f.peak
	f.mu.Unlock()
	sort.Strings(calls)
	if !reflect.DeepEqual(calls, []string{"10001", "10002", "10003", "10005"}) || peak < 1 || peak > 2 {
		t.Fatal("profile reads must be unique, sorted and after role/self/bot exclusions", calls, peak)
	}
	for _, group := range groups {
		if group != "20001" {
			t.Fatal("profile did not use first source group", groups)
		}
	}
	q.SnapshotKey = status.SnapshotKey
	snapshot, err := d.qqRosterSnapshot(q)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.LevelTotal != 4 || snapshot.LevelChecked != 4 || snapshot.ExcludedLowLevel != 2 || snapshot.UnknownLevel != 1 || snapshot.Options.MinimumQQLevel != 16 {
		t.Fatal("snapshot level metadata missing")
	}
	*snapshot.People[0].QQLevel = 777
	*status.Items[0].QQLevel = 888
	fresh, err := d.qqRosterSnapshot(q)
	if err != nil || *fresh.People[0].QQLevel != 16 {
		t.Fatal("qqLevel pointer escaped immutable snapshot", err)
	}
	recovery, err := d.qqRosterExtras(t.Context(), "qqRosterState", qqRosterRequest{})
	if err != nil {
		t.Fatal(err)
	}
	public := recovery.(map[string]any)["job"].(qqRosterStatus)
	if public.Options.MinimumQQLevel != 16 || public.LevelChecked != 4 {
		t.Fatal("F5 recovery lost frozen level options")
	}
}

func TestQQRosterLevelDisabledNeverQueriesProfile(t *testing.T) {
	d, f, q := qqRosterLevelDesk(t, "")
	q.MinimumQQLevel = 0
	q = qqRosterTestStart(t, d, q)
	status := qqRosterLevelWait(t, d, q, "completed")
	if status.Total != 4 || status.LevelTotal != 0 || status.LevelChecked != 0 || status.ExcludedLowLevel != 0 || status.UnknownLevel != 0 {
		t.Fatal("disabled threshold altered original roster", status)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.profileCalls) != 0 {
		t.Fatal("disabled threshold requested profiles")
	}
	for _, person := range status.Items {
		if person.QQLevel != nil {
			t.Fatal("list group level was treated as account level")
		}
	}
}

func TestQQRosterKnownZeroNotUnknownAndMissingGroupAccepted(t *testing.T) {
	d, f, q := qqRosterLevelDesk(t, "missing_group")
	q.GroupIDs = []string{"20001"}
	f.mu.Lock()
	for _, id := range []string{"10001", "10002", "10003", "10004", "10005"} {
		f.levels[id] = "0"
	}
	f.mu.Unlock()
	q = qqRosterTestStart(t, d, q)
	status := qqRosterLevelWait(t, d, q, "completed")
	if status.Total != 0 || status.UnknownLevel != 0 || status.ExcludedLowLevel != 5 || status.LevelChecked != 5 {
		t.Fatal("known zero must count as below threshold, not missing", status)
	}
	zero := 0
	encoded, _ := json.Marshal(qqRosterPerson{QQ: "10001", QQLevel: &zero})
	if !strings.Contains(string(encoded), `"qqLevel":0`) {
		t.Fatal("known zero omitted from person JSON")
	}
}

func TestQQRosterLevelErrorsAndAllUnknownRejectSnapshot(t *testing.T) {
	for _, scenario := range []string{"all_unknown", "http_error", "envelope_error", "wrong_user", "wrong_group", "missing_user", "identity_after_levels"} {
		t.Run(scenario, func(t *testing.T) {
			d, _, q := qqRosterLevelDesk(t, scenario)
			q = qqRosterTestStart(t, d, q)
			status := qqRosterLevelWait(t, d, q, "failed")
			if status.SnapshotKey != "" || len(status.Items) != 0 {
				t.Fatal("profile failure published snapshot", status)
			}
			if _, err := d.qqRosterSnapshot(q); err == nil {
				t.Fatal("failed profile snapshot accepted")
			}
			if scenario == "all_unknown" && (status.UnknownLevel != 4 || !strings.Contains(status.Error, "不支持 qq_level")) {
				t.Fatal("all-unknown result should clearly explain incompatibility", status)
			}
			if strings.Contains(status.Error, "PRIVATE") {
				t.Fatal("raw provider error leaked")
			}
		})
	}
}

func TestQQRosterLevelCancellationAndBound(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		d, f, q := qqRosterLevelDesk(t, "slow")
		q = qqRosterTestStart(t, d, q)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			f.mu.Lock()
			called := len(f.profileCalls) > 0
			f.mu.Unlock()
			if called {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := d.qqRosterCancel(q); err != nil {
			t.Fatal(err)
		}
		status := qqRosterLevelWait(t, d, q, "cancelled")
		if status.SnapshotKey != "" {
			t.Fatal("cancelled profile retained snapshot")
		}
		d.qqMu.Lock()
		done := d.qqRoster.job.done
		d.qqMu.Unlock()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("profile request did not cancel")
		}
	})
	t.Run("cap", func(t *testing.T) {
		d, f, q := qqRosterLevelDesk(t, "cap")
		q.GroupIDs = []string{"20001"}
		q = qqRosterTestStart(t, d, q)
		status := qqRosterLevelWait(t, d, q, "failed")
		if !strings.Contains(status.Error, "10000") || status.SnapshotKey != "" {
			t.Fatal("too many profiles was silently truncated", status)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.profileCalls) != 0 {
			t.Fatal("profile cap checked after requests")
		}
	})
	for _, minimum := range []int{-1, 1000} {
		d, _, q := qqRosterLevelDesk(t, "")
		q.MinimumQQLevel = minimum
		if _, err := d.qqRosterStart(t.Context(), q); err == nil {
			t.Fatal("invalid threshold accepted", minimum)
		}
	}
}

// Models only the documented LLBot adapter boundary: no_cache on profile
// lookup refreshes the group-member cache, not the user profile. This has no
// real QQ traffic and no artificial per-request sleep.
func TestQQRosterLevelProfileReusesRosterButNotFreshAccountLevel(t *testing.T) {
	for _, count := range []int{100, 1000} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			var mu sync.Mutex
			rosterCached := false
			groupRefreshes, profileReads, identityReads, levelVersion := 0, 0, 0, 16
			newServer := func() *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var q map[string]any
					if json.NewDecoder(r.Body).Decode(&q) != nil {
						http.Error(w, "bad synthetic request", 400)
						return
					}
					mu.Lock()
					defer mu.Unlock()
					var data any
					switch strings.TrimPrefix(r.URL.Path, "/") {
					case "get_login_info":
						identityReads++
						data = map[string]any{"user_id": "99999", "nickname": "fresh identity"}
					case "get_group_member_list":
						if q["no_cache"] != true {
							http.Error(w, "member list must remain fresh", 400)
							return
						}
						groupRefreshes++
						rosterCached = true
						members := make([]any, count)
						for n := range members {
							members[n] = map[string]any{"group_id": "20001", "user_id": strconv.Itoa(100000 + n), "role": "member", "level": 999, "qq_level": 0}
						}
						data = members
					case "get_group_member_info":
						if q["no_cache"] == true || !rosterCached {
							groupRefreshes++
							rosterCached = true
						}
						profileReads++
						data = map[string]any{"group_id": q["group_id"], "user_id": q["user_id"], "qq_level": levelVersion, "level": 999}
					default:
						http.Error(w, "unexpected synthetic action", 404)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"status": "ok", "retcode": 0, "data": data})
				}))
			}
			server := newServer()
			defer server.Close()
			client, err := newQQRosterClient(server.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			// Old true behavior: each account lookup unnecessarily refreshes group
			// membership despite the cache already being populated.
			rosterCached = true
			for n := 0; n < count; n++ {
				var profile struct {
					QQLevel int `json:"qq_level"`
				}
				if err = client.call(t.Context(), "get_group_member_info", map[string]any{"group_id": "20001", "user_id": strconv.Itoa(100000 + n), "no_cache": true}, &profile); err != nil {
					t.Fatal(err)
				}
			}
			if groupRefreshes != count || profileReads != count {
				t.Fatal("legacy refresh model mismatch", groupRefreshes, profileReads)
			}
			legacyRefreshes := groupRefreshes
			mu.Lock()
			groupRefreshes, profileReads, identityReads = 0, 0, 0
			rosterCached = false
			mu.Unlock()
			identity, err := client.identity(t.Context())
			if err != nil || identity.UserID != "99999" {
				t.Fatal("fresh initial identity failed", err)
			}
			var members []qqRosterMember
			if err = client.call(t.Context(), "get_group_member_list", map[string]any{"group_id": "20001", "no_cache": true}, &members); err != nil || len(members) != count {
				t.Fatal("fresh member list failed", err)
			}
			for n := 0; n < count; n++ {
				level, e := client.accountLevel(t.Context(), "20001", strconv.Itoa(100000+n))
				if e != nil || level == nil || *level != 16 {
					t.Fatal("fresh account level failed", e)
				}
			}
			identity, err = client.identity(t.Context())
			if err != nil || identity.UserID != "99999" {
				t.Fatal("fresh final identity failed", err)
			}
			if groupRefreshes != 1 || profileReads != count || identityReads != 2 {
				t.Fatal("profile refresh should reuse roster only", groupRefreshes, profileReads, identityReads)
			}
			// A second request for the same account observes a changed profile level,
			// proving no_cache=false is not a cache of qq_level inside the client.
			mu.Lock()
			levelVersion = 17
			mu.Unlock()
			fresh, e := client.accountLevel(t.Context(), "20001", "100000")
			if e != nil || fresh == nil || *fresh != 17 || profileReads != count+1 || groupRefreshes != 1 {
				t.Fatal("account level was cached or group refreshed", e)
			}
			t.Logf("accounts=%d legacy_group_refreshes=%d hotfix_group_refreshes=%d fresh_profile_reads=%d identity_reads=%d", count, legacyRefreshes, groupRefreshes, profileReads, identityReads)
		})
	}
}

// Profile requests now honor bounded global retry cooldowns. A temporary 503
// across two workers can legitimately outlive the old five-second helper.
func qqRosterLevelWait(t *testing.T, d *desk, q qqRosterRequest, want string) qqRosterStatus {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		value, err := d.qqRosterAPI(t.Context(), "qqRosterStatus", q)
		if err != nil {
			t.Fatal(err)
		}
		status := value.(qqRosterStatus)
		if status.State == want {
			return status
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("roster did not reach", want, "within bounded retry allowance")
	return qqRosterStatus{}
}
