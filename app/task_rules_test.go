package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

func ruleCustomerIDs(t *testing.T, d *desk) []int64 {
	t.Helper()
	rows, err := d.db.Query("SELECT id FROM customers ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func ruleLevels(t *testing.T, d *desk, values []int) []int64 {
	t.Helper()
	ids := ruleCustomerIDs(t, d)
	for i, value := range values {
		if value < 0 {
			continue
		}
		if _, err := d.db.Exec(`INSERT INTO qq_customer_profiles(customer_id,qq,qq_level,first_seen,last_seen) VALUES(?,?,?,?,?)`, ids[i], fmt.Sprintf("%d", 10000+i), value, timestamp(), timestamp()); err != nil {
			t.Fatal(err)
		}
	}
	return ids
}

func rulePreview(t *testing.T, d *desk, q taskRequest) map[string]any {
	t.Helper()
	raw, err := d.taskAudiencePreview(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return raw.(map[string]any)
}

func ruleItemIDs(items []customerRecord) []int64 {
	ids := []int64{}
	for _, c := range items {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestTaskRulesPreviewOrderNullsLastAndGoalAfterSentFilter(t *testing.T) {
	d, q := taskFixture(t, 1, 5)
	ids := ruleLevels(t, d, []int{16, -1, 99, 16, 0})
	q.UseAllAvailableSenders, q.LevelOrder, q.SentPolicy, q.Goal = true, "level_desc", "unsent", 2
	preview := rulePreview(t, d, q)
	if preview["total"] != 2 || preview["eligibleTotal"] != 5 || preview["eligibleSenderCount"] != 1 || !reflect.DeepEqual(ruleItemIDs(preview["items"].([]customerRecord)), []int64{ids[2], ids[0]}) {
		t.Fatal("bad desc preview", preview)
	}
	// A failed submission is an attempt and cannot consume a Goal slot in an
	// unsent task. Unknown/sending counts share the exact same history CTE.
	var email string
	_ = d.db.QueryRow("SELECT email FROM customers WHERE id=?", ids[2]).Scan(&email)
	deliveryLog(t, d.db, email, "rejected", timestamp())
	preview = rulePreview(t, d, q)
	want := []int64{ids[0], ids[3]}
	if preview["total"] != 2 || preview["eligibleTotal"] != 4 || !reflect.DeepEqual(ruleItemIDs(preview["items"].([]customerRecord)), want) {
		t.Fatal("sent filter must precede goal", preview)
	}
	s := createTestTask(t, d, q)
	if s.State != "draft" || s.Rules == nil || s.Rules.LevelOrder != "level_desc" || s.Rules.SentPolicy != "unsent" || !s.Rules.UseAllAvailableSenders {
		t.Fatal("rules not frozen", s)
	}
	rows, err := d.db.Query("SELECT c.id FROM task_recipients tr JOIN customers c ON c.email=tr.email WHERE tr.task_id=? ORDER BY tr.id", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := []int64{}
	for rows.Next() {
		var id int64
		_ = rows.Scan(&id)
		got = append(got, id)
	}
	rows.Close()
	if !reflect.DeepEqual(got, want) {
		t.Fatal("preview/create mismatch", got, want)
	}
	q.Goal, q.LevelOrder, q.SentPolicy = 0, "level_asc", ""
	preview = rulePreview(t, d, q)
	if !reflect.DeepEqual(ruleItemIDs(preview["items"].([]customerRecord)), []int64{ids[4], ids[0], ids[3], ids[2], ids[1]}) {
		t.Fatal("asc/tie/null order invalid", preview)
	}
}

func TestTaskRulesExplicitIncludeAndUnsentExcludeQueuedLegacyKeepsIt(t *testing.T) {
	d, q := taskFixture(t, 1, 4)
	ids := ruleCustomerIDs(t, d)
	q.Goal = 1
	createTestTask(t, d, q) // queues first ID
	var email string
	_ = d.db.QueryRow("SELECT email FROM customers WHERE id=?", ids[1]).Scan(&email)
	deliveryLog(t, d.db, email, "unknown", timestamp())
	q.Goal, q.SentPolicy = 0, "unsent"
	if p := rulePreview(t, d, q); p["total"] != 2 || !reflect.DeepEqual(ruleItemIDs(p["items"].([]customerRecord)), ids[2:]) {
		t.Fatal("unsent must exclude attempts and queues", p)
	}
	q.SentPolicy = "include"
	if p := rulePreview(t, d, q); p["total"] != 3 || !reflect.DeepEqual(ruleItemIDs(p["items"].([]customerRecord)), ids[1:]) {
		t.Fatal("explicit include must still exclude pending queue", p)
	}
	q.SentPolicy = ""
	if p := rulePreview(t, d, q); p["total"] != 4 {
		t.Fatal("legacy behavior changed", p)
	}
	q.AllCustomers, q.CustomerIDs, q.CustomerGroup = false, []int64{ids[0]}, "different"
	if p := rulePreview(t, d, q); p["total"] != 0 {
		t.Fatal("manual IDs bypassed group scope", p)
	}
}

func TestTaskRulesAutoSenderReplayStableWhenPoolChangesAndCascade(t *testing.T) {
	d, q := taskFixture(t, 2, 2)
	q.CreateKey = "11111111-1111-4111-8111-123456789abc"
	q.UseAllAvailableSenders, q.LevelOrder, q.SentPolicy = true, "level_desc", "include"
	q.SenderIDs = []int64{-123} // never trusted by automatic mode
	s := createTestTask(t, d, q)
	if len(s.Senders) != 2 || s.Senders[0].ID >= s.Senders[1].ID {
		t.Fatal("automatic pool not deterministic", s.Senders)
	}
	d.mu.Lock()
	d.volatile = nil
	d.mu.Unlock()
	q.SenderIDs = []int64{98765}
	again := createTestTask(t, d, q)
	if again.ID != s.ID || !reflect.DeepEqual(again.Senders, s.Senders) {
		t.Fatal("replay re-resolved changed sender pool", again)
	}
	q.SentPolicy = "unsent"
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("changed explicit rule replay accepted")
	}
	q.CreateKey = ""
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("empty automatic pool accepted")
	}
	if _, err := d.db.Exec("DELETE FROM mail_tasks WHERE id=?", s.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM task_rules WHERE task_id=?", s.ID).Scan(&count)
	if count != 0 {
		t.Fatal("rules did not cascade on task delete")
	}
}

func TestTaskRulesLocalSenderPredicateHasNoRefreshOrTransport(t *testing.T) {
	d, q := taskFixture(t, 1, 1)
	var current item
	current.ID = q.SenderIDs[0]
	_ = d.db.QueryRow("SELECT sender FROM items WHERE id=?", current.ID).Scan(&current.Sender)
	row, _, err := d.accountLogin(current)
	if err != nil || !d.taskSenderLocallyUsable(current.Sender, row, time.Now()) {
		t.Fatal("valid SMTP unavailable", err)
	}
	row.State = "reauth"
	if d.taskSenderLocallyUsable(current.Sender, row, time.Now()) {
		t.Fatal("reauth sender included")
	}
	row.State = "remembered"
	row.Content.SMTP.Password = ""
	if d.taskSenderLocallyUsable(current.Sender, row, time.Now()) {
		t.Fatal("invalid SMTP config included")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = d.availableTaskSenders(ctx); err == nil {
		t.Fatal("cancelled pool read succeeded")
	}
}

func TestTaskRulesRenewableSenderPredicateAndPoolLimit(t *testing.T) {
	d := &desk{}
	now := time.Now()
	row := &sessionRow{Sender: "sender@example.org", Mode: "refresh", State: "remembered", Content: savedLogin{
		External: &externalSession{Sender: "sender@example.org", Token: "SYNTHETIC_ACCESS", Transport: "graph", Expires: now.Add(-time.Hour)},
	}}
	if d.taskSenderLocallyUsable(row.Sender, row, now) {
		t.Fatal("expired unrefreshable access-only sender included")
	}
	row.Content.External.Refresh = "SYNTHETIC_REFRESH"
	if !d.taskSenderLocallyUsable(row.Sender, row, now) {
		t.Fatal("structurally renewable sender excluded solely for old access expiry")
	}
	row.Content.External.Sender = "other@example.org"
	if d.taskSenderLocallyUsable(row.Sender, row, now) {
		t.Fatal("external identity mismatch included")
	}
	row.Content = savedLogin{SDK: []byte("synthetic-cache")}
	row.Mode = "msal"
	if d.taskSenderLocallyUsable(row.Sender, row, now) {
		t.Fatal("SDK without silent login adapter included")
	}
	d.sessionLogin = func(context.Context, string, string, string, []byte, bool) (public.AuthResult, []byte, error) {
		t.Fatal("local predicate called silent refresh")
		return public.AuthResult{}, nil, nil
	}
	if !d.taskSenderLocallyUsable(row.Sender, row, now) {
		t.Fatal("renewable SDK excluded")
	}
	d, q := taskFixture(t, 101, 1)
	q.UseAllAvailableSenders, q.Concurrency = true, 1
	p := rulePreview(t, d, q)
	if p["eligibleSenderCount"] != 101 {
		t.Fatal("preview silently truncated senders", p)
	}
	snapshot := createTestTask(t, d, q)
	if len(snapshot.Senders) != 101 || validateTaskSnapshot(snapshot) != nil {
		t.Fatal("101 available senders must no longer be rejected or truncated", snapshot)
	}
	q.UseAllAvailableSenders = false
	q.SenderIDs = make([]int64, maxTaskSenders+1)
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("sender pool exceeded explicit bounded budget")
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM mail_tasks").Scan(&count)
	if count != 1 {
		t.Fatal("rejected sender pool created partial draft")
	}
}

func TestTaskRulesGoalZeroOverLimitRejectsWithoutTruncation(t *testing.T) {
	d, q := taskFixture(t, 1, 1)
	tx, err := d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= maxTaskRecipients; n++ {
		if _, err = tx.Exec("INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)", fmt.Sprintf("extra-%d@example.org", n), "Extra", "test", timestamp()); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	q.Goal, q.SentPolicy, q.LevelOrder = 0, "unsent", "level_desc"
	p := rulePreview(t, d, q)
	if p["total"] != maxTaskRecipients+1 || p["eligibleTotal"] != maxTaskRecipients+1 || len(p["items"].([]customerRecord)) != 20 {
		t.Fatal("over-limit preview truncated count", p["total"], p["eligibleTotal"])
	}
	if _, err = d.createTask(t.Context(), q); err == nil || !strings.Contains(err.Error(), "10000") {
		t.Fatal("Goal zero silently truncated", err)
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM mail_tasks").Scan(&count)
	if count != 0 {
		t.Fatal("over-limit request created task")
	}
	q.Goal = 5
	if s := createTestTask(t, d, q); s.Total != 5 || s.State != "draft" {
		t.Fatal("explicit bounded goal rejected or started", s)
	}
}

func TestTaskRulesFingerprintDistinguishesAllGoalFromExplicitLimit(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(fmt.Sprintf("automatic-%t", automatic), func(t *testing.T) {
			d, q := taskFixture(t, 1, 2)
			q.UseAllAvailableSenders = automatic
			if !automatic {
				q.SentPolicy = "include"
			}
			q.Goal = maxTaskRecipients
			q.CreateKey = "12345678-1234-4234-8234-123456789abc"
			first := createTestTask(t, d, q)
			q.Goal = 0
			if _, err := d.createTask(t.Context(), q); err == nil {
				t.Fatal("Goal=0 replay silently matched explicit 10000")
			}
			q.Goal = maxTaskRecipients
			if again := createTestTask(t, d, q); again.ID != first.ID {
				t.Fatal("identical explicit goal replay failed")
			}
		})
	}
	// Existing empty-rule callers retain the exact old normalization behavior.
	d, q := taskFixture(t, 1, 2)
	q.Goal, q.CreateKey = maxTaskRecipients, "87654321-1234-4234-8234-123456789abc"
	first := createTestTask(t, d, q)
	q.Goal = 0
	if again := createTestTask(t, d, q); again.ID != first.ID || again.Rules != nil {
		t.Fatal("legacy hash/empty rules compatibility changed")
	}
}
