package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const sourceTestA = "10001"
const sourceTestB = "10002"
const sourceTestC = "9007199254740993"

func sourceProfile(t *testing.T, d *desk, customerID int64, level any, groups string) {
	t.Helper()
	_, err := d.db.Exec(`INSERT INTO qq_customer_profiles(customer_id,qq,nickname,qq_level,source_groups,first_seen,last_seen)
 VALUES(?,?,?,?,?,?,?) ON CONFLICT(customer_id) DO UPDATE SET qq_level=excluded.qq_level,source_groups=excluded.source_groups,last_seen=excluded.last_seen`, customerID, fmt.Sprintf("%d", 90000+customerID), "Synthetic QQ name", level, groups, timestamp(), timestamp())
	if err != nil {
		t.Fatal(err)
	}
}

func sourceJSON(groups ...qqRosterMemberSource) string {
	value, _ := json.Marshal(groups)
	return string(value)
}

func sourceFixture(t *testing.T) (*desk, taskRequest, []int64) {
	t.Helper()
	d, q := taskFixture(t, 2, 8)
	ids := ruleCustomerIDs(t, d)
	a := qqRosterMemberSource{ID: sourceTestA, Name: "相同群名", Role: "member"}
	b := qqRosterMemberSource{ID: sourceTestB, Name: "相同群名", Role: "member"}
	c := qqRosterMemberSource{ID: sourceTestC, Name: "<群名>\n多行 & \"原样\"", Role: "member"}
	sourceProfile(t, d, ids[0], 20, sourceJSON(a, b))
	sourceProfile(t, d, ids[1], 40, sourceJSON(a))
	sourceProfile(t, d, ids[2], 99, sourceJSON(b))
	sourceProfile(t, d, ids[3], 40, sourceJSON(a, a, c))
	sourceProfile(t, d, ids[4], nil, sourceJSON(a))
	sourceProfile(t, d, ids[5], 10, "[]")
	sourceProfile(t, d, ids[7], 90, sourceJSON(c))
	return d, q, ids
}

func sourceList(t *testing.T, d *desk, q customerRequest) map[string]any {
	t.Helper()
	raw, err := customerList(d.db, q)
	if err != nil {
		t.Fatal(err)
	}
	return raw.(map[string]any)
}

func TestSourceQQGroupListIdentityCountsAndIntersection(t *testing.T) {
	d, _, ids := sourceFixture(t)
	listed := sourceList(t, d, customerRequest{SourceQQGroupID: sourceTestA, PageSize: 100})
	if listed["total"] != 4 || !reflect.DeepEqual(ruleItemIDs(listed["items"].([]customerRecord)), []int64{ids[4], ids[3], ids[1], ids[0]}) {
		t.Fatal("source filter must use membership once/customer", listed)
	}
	groups := listed["sourceQQGroups"].([]sourceQQGroup)
	if len(groups) != 3 {
		t.Fatal("source options incomplete", groups)
	}
	byID := map[string]sourceQQGroup{}
	for _, group := range groups {
		byID[group.ID] = group
	}
	if byID[sourceTestA].Count != 4 || byID[sourceTestB].Count != 2 || byID[sourceTestC].Count != 2 || byID[sourceTestA].Name != byID[sourceTestB].Name || byID[sourceTestC].Name != "<群名>\n多行 & \"原样\"" {
		t.Fatal("same names collapsed, duplicate counts or names damaged", groups)
	}
	for _, customer := range listed["items"].([]customerRecord) {
		if customer.QQProfile == nil || len(customer.QQProfile.Groups) == 0 {
			t.Fatal("list lost source profile", customer.ID)
		}
	}
	for _, id := range []string{sourceTestB, sourceTestC} {
		if got := sourceList(t, d, customerRequest{SourceQQGroupID: id}); got["total"] != 2 {
			t.Fatal("group identity lost or selected by name", id, got)
		}
	}
	for _, q := range []customerRequest{
		{SourceQQGroupID: "77777"},
		{SourceQQGroupID: sourceTestA, Group: "not-the-user-group"},
		{SourceQQGroupID: sourceTestA, Provider: "gmail"},
		{SourceQQGroupID: sourceTestA, Query: "not-a-real-customer"},
	} {
		if got := sourceList(t, d, q); got["total"] != 0 || len(got["items"].([]customerRecord)) != 0 || len(got["sourceQQGroups"].([]sourceQQGroup)) != 3 {
			t.Fatal("empty group scope broadened, or global options disappeared", q, got)
		}
	}
	all := sourceList(t, d, customerRequest{PageSize: 100})
	if all["total"] != 8 {
		t.Fatal("unfiltered legacy result changed")
	}
	for _, item := range all["items"].([]customerRecord) {
		if item.ID == ids[6] && item.QQProfile != nil {
			t.Fatal("invented QQ source for plain email")
		}
	}
}

func TestSourceQQGroupValidationAndDamagedJSON(t *testing.T) {
	d, q, ids := sourceFixture(t)
	for _, id := range []string{" 10001", "10001 ", "1e5", "-10001", "10001' OR 1=1--", strings.Repeat("1", 40)} {
		if _, err := customerList(d.db, customerRequest{SourceQQGroupID: id}); err == nil {
			t.Fatal("invalid customer source accepted", id)
		}
		q.SourceQQGroupID = id
		if _, err := d.taskAudiencePreview(t.Context(), q); err == nil {
			t.Fatal("invalid task source accepted", id)
		}
		if _, err := d.createTask(t.Context(), q); err == nil {
			t.Fatal("invalid task source created", id)
		}
	}
	for _, raw := range []string{"{malformed", `42`, `"primitive"`, `null`, `["primitive",42,null,{"id":10001,"name":"numeric id"},{"id":"bad","name":"bad"}]`} {
		sourceProfile(t, d, ids[7], 90, raw)
		groups, err := readSourceQQGroups(d.db)
		if err != nil || len(groups) != 3 {
			t.Fatal("malformed JSON poisoned global source options", raw, groups, err)
		}
		listed := sourceList(t, d, customerRequest{SourceQQGroupID: sourceTestA})
		if listed["total"] != 4 {
			t.Fatal("bad provenance broadened or broke membership", raw)
		}
		q.SourceQQGroupID = sourceTestA
		if preview := rulePreview(t, d, q); preview["total"] != 4 {
			t.Fatal("damaged unrelated profile broke task cohort", raw)
		}
	}
}

func TestSourceQQGroupTaskScopeBeforeOrderSentAndGoal(t *testing.T) {
	d, q, ids := sourceFixture(t)
	q.SourceQQGroupID, q.LevelOrder, q.SentPolicy, q.Goal = sourceTestA, "level_desc", "unsent", 2
	preview := rulePreview(t, d, q)
	want := []int64{ids[1], ids[3]}
	if preview["total"] != 2 || preview["eligibleTotal"] != 4 || !reflect.DeepEqual(ruleItemIDs(preview["items"].([]customerRecord)), want) {
		t.Fatal("source selection must precede level order and goal", preview)
	}
	var attempted string
	_ = d.db.QueryRow("SELECT email FROM customers WHERE id=?", ids[1]).Scan(&attempted)
	deliveryLog(t, d.db, attempted, "unknown", timestamp())
	preview = rulePreview(t, d, q)
	want = []int64{ids[3], ids[0]}
	if preview["eligibleTotal"] != 3 || !reflect.DeepEqual(ruleItemIDs(preview["items"].([]customerRecord)), want) {
		t.Fatal("sent filter must precede goal within source", preview)
	}
	task := createTestTask(t, d, q)
	detail, err := d.taskDetail(taskRequest{ID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, row := range detail.(map[string]any)["items"].([]map[string]any) {
		got = append(got, row["email"].(string))
	}
	wantEmails := []string{}
	for _, id := range want {
		var email string
		_ = d.db.QueryRow("SELECT email FROM customers WHERE id=?", id).Scan(&email)
		wantEmails = append(wantEmails, email)
	}
	if !reflect.DeepEqual(got, wantEmails) || task.Total != 2 {
		t.Fatal("preview/task scope drifted", got, wantEmails)
	}
	q.AllCustomers, q.CustomerIDs, q.Goal, q.SentPolicy = false, []int64{ids[2]}, 0, "include"
	if preview := rulePreview(t, d, q); preview["total"] != 0 {
		t.Fatal("manual IDs bypassed source scope")
	}
	q.CustomerIDs, q.SourceQQGroupID = []int64{ids[7]}, sourceTestC
	if preview := rulePreview(t, d, q); preview["total"] != 1 {
		t.Fatal("manual/source intersection lost exact customer")
	}
	q.AllCustomers, q.SourceQQGroupID, q.CustomerGroup = true, sourceTestA, "another"
	if preview := rulePreview(t, d, q); preview["total"] != 0 {
		t.Fatal("user group/source intersection broadened")
	}
}

func TestSourceQQGroupFrozenTaskRulesAndLegacy(t *testing.T) {
	d, q, ids := sourceFixture(t)
	q.SourceQQGroupID, q.Goal = sourceTestA, 2
	q.CreateKey = "87654321-1234-4234-8234-123456789abc"
	task := createTestTask(t, d, q)
	if task.Rules == nil || task.Rules.SourceQQGroupID != sourceTestA || task.Rules.SourceQQGroupName != "相同群名" {
		t.Fatal("source-only task rule not saved", task.Rules)
	}
	for _, id := range ids {
		if _, err := d.db.Exec("UPDATE qq_customer_profiles SET source_groups='[]' WHERE customer_id=?", id); err != nil {
			t.Fatal(err)
		}
	}
	again := createTestTask(t, d, q)
	if again.ID != task.ID || again.Total != task.Total || again.Rules.SourceQQGroupName != "相同群名" {
		t.Fatal("replay re-resolved source membership/name", again)
	}
	q.SourceQQGroupID = sourceTestB
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("changed source reused same create key")
	}
	listed, err := d.listTasks(taskRequest{})
	if err != nil || listed.(map[string]any)["items"].([]taskSummary)[0].Rules.SourceQQGroupID != sourceTestA {
		t.Fatal("list lost frozen source rule", listed, err)
	}
	q.CreateKey, q.SourceQQGroupID = "", ""
	legacy := createTestTask(t, d, q)
	if legacy.Rules != nil {
		t.Fatal("legacy task acquired invented source rule", legacy.Rules)
	}
	encoded, _ := json.Marshal(legacy)
	if strings.Contains(string(encoded), "sourceQQGroup") {
		t.Fatal("source fields leaked into old response shape")
	}
	if _, err = d.db.Exec("DELETE FROM mail_tasks WHERE id=?", task.ID); err != nil {
		t.Fatal(err)
	}
	var remaining int
	_ = d.db.QueryRow("SELECT count(*) FROM task_source_groups WHERE task_id=?", task.ID).Scan(&remaining)
	if remaining != 0 {
		t.Fatal("task source snapshot did not cascade")
	}
}

func TestSourceQQGroupUnknownAndFailureAtomicity(t *testing.T) {
	d, q, _ := sourceFixture(t)
	q.SourceQQGroupID = "77777"
	if preview := rulePreview(t, d, q); preview["total"] != 0 {
		t.Fatal("unknown group fell back to all customers")
	}
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("unknown group created task")
	}
	q.SourceQQGroupID = sourceTestA
	if _, err := d.db.Exec("CREATE TRIGGER fail_source_snapshot BEFORE INSERT ON task_source_groups BEGIN SELECT RAISE(ABORT,'synthetic source failure'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("failed source snapshot reported success")
	}
	for _, table := range []string{"mail_tasks", "task_rules", "task_source_groups", "task_recipients"} {
		var count int
		_ = d.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count)
		if count != 0 {
			t.Fatal("atomic task creation left partial state", table, count)
		}
	}
	if _, err := d.db.Exec("DROP TRIGGER fail_source_snapshot"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.createTask(ctx, q); err == nil {
		t.Fatal("cancelled source task created")
	}
}

func TestSourceQQGroupLargeSenderPoolSnapshot(t *testing.T) {
	d, q := taskFixture(t, 501, 2)
	ids := ruleCustomerIDs(t, d)
	sourceProfile(t, d, ids[0], 20, sourceJSON(qqRosterMemberSource{ID: sourceTestA, Name: "Large sender pool", Role: "member"}))
	q.UseAllAvailableSenders, q.Concurrency, q.SourceQQGroupID = true, 10, sourceTestA
	preview := rulePreview(t, d, q)
	if preview["eligibleSenderCount"] != 501 || strings.Contains(preview["warning"].(string), "100个") {
		t.Fatal("501 sender pool still blocked", preview["eligibleSenderCount"], preview["warning"])
	}
	task := createTestTask(t, d, q)
	if len(task.Senders) != 501 || task.Concurrency != 10 || task.Total != 1 || validateTaskSnapshot(task) != nil {
		t.Fatal("large pool truncated, increased worker count, or invalidated snapshot", len(task.Senders), task.Concurrency)
	}
	if task.State != "draft" || task.Pending != 1 {
		t.Fatal("creating task must not send", task)
	}
	oversized := task
	oversized.Senders = make([]taskSender, maxTaskSenders+1)
	if validateTaskSnapshot(oversized) == nil {
		t.Fatal("task sender memory bound removed")
	}
	q.UseAllAvailableSenders = false
	q.SenderIDs = make([]int64, maxTaskSenders+1)
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("explicit sender memory bound removed")
	}
}

func TestSourceQQGroupNamesRemainLocalEvidence(t *testing.T) {
	d, _, ids := sourceFixture(t)
	missingNameID := "9223372036854775807"
	sourceProfile(t, d, ids[7], 90, sourceJSON(qqRosterMemberSource{ID: missingNameID, Name: "", Role: "member"}))
	sourceProfile(t, d, ids[0], 20, sourceJSON(qqRosterMemberSource{ID: sourceTestA, Name: "旧群名", Role: "member"}))
	sourceProfile(t, d, ids[1], 40, sourceJSON(qqRosterMemberSource{ID: sourceTestA, Name: "新群名", Role: "member"}))
	if _, err := d.db.Exec("UPDATE qq_customer_profiles SET last_seen='2099-01-01T00:00:00Z' WHERE customer_id=?", ids[1]); err != nil {
		t.Fatal(err)
	}
	groups, err := readSourceQQGroups(d.db)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]sourceQQGroup{}
	for _, group := range groups {
		got[group.ID] = group
	}
	if got[sourceTestA].Name != "新群名" || got[missingNameID].Name != "" || got[missingNameID].Count != 1 {
		t.Fatal("source metadata invented a missing name or ignored latest observed name", groups)
	}
	if !validSourceQQGroupID(missingNameID) || validSourceQQGroupID("9223372036854775808") || validSourceQQGroupID("00010001") {
		t.Fatal("QQ identifier precision/canonical range contract changed")
	}
}
