package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func deliveryCustomerStore(t testing.TB) *sql.DB {
	t.Helper()
	db, err := completeStore(filepath.Join(t.TempDir(), "customer-delivery.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = initCustomerDeliveryIndexes(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func deliveryCustomer(t *testing.T, db *sql.DB, email, group string) customerRecord {
	t.Helper()
	value, err := customerSave(context.Background(), db, customerRequest{Email: email, Name: "合成客户", Group: group})
	if err != nil {
		t.Fatal(err)
	}
	return value.(customerRecord)
}

func deliveryLog(t *testing.T, db *sql.DB, email, state, at string) int64 {
	t.Helper()
	r, err := db.Exec("INSERT INTO items(kind,sender,recipient,subject,body,label,updated) VALUES('log',?,?,?,?,?,?)",
		"sender@example.org", email, "Synthetic delivery subject", "PRIVATE_BODY_NEVER_RETURNED", "测试结果", at)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	if _, err = db.Exec("INSERT INTO delivery_results(log_id,state) VALUES(?,?)", id, state); err != nil {
		t.Fatal(err)
	}
	return id
}

func deliveryTask(t testing.TB, db *sql.DB, state string) int64 {
	t.Helper()
	r, err := db.Exec(`INSERT INTO mail_tasks(name,state,subject,body,format,template_name,goal,concurrency,senders,total,created,updated)
 VALUES('合成任务',?,'Synthetic task subject',X'112233','Text','测试模板',10000,1,'[]',1,?,?)`, state, timestamp(), timestamp())
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

func deliveryTaskRow(t *testing.T, db *sql.DB, task int64, email, state, at string, logID int64) {
	t.Helper()
	var log any
	if logID != 0 {
		log = logID
	}
	if _, err := db.Exec("INSERT INTO task_recipients(task_id,email,sender,state,updated,log_id) VALUES(?,?,'sender@example.org',?,?,?)", task, email, state, at, log); err != nil {
		t.Fatal(err)
	}
}

func deliveryList(t *testing.T, db *sql.DB, q customerRequest) map[string]any {
	t.Helper()
	value, err := customerList(db, q)
	if err != nil {
		t.Fatal(err)
	}
	return value.(map[string]any)
}

func TestCustomerDeliveryProvidersAndPagination(t *testing.T) {
	db := deliveryCustomerStore(t)
	for _, provider := range customerProviderDomains {
		for _, domain := range provider.domains {
			email := "client@" + domain
			if got := customerProvider(strings.ToUpper(email)); got != provider.key {
				t.Fatalf("%s classified %s, want %s", email, got, provider.key)
			}
			deliveryCustomer(t, db, email, "原有分组")
		}
	}
	deliveryCustomer(t, db, "client@gmail.com.evil.example", "原有分组")
	deliveryCustomer(t, db, "client@company.example", "独立分组")
	for _, provider := range append(customerProviderDomains, struct {
		key     string
		domains []string
	}{"other", []string{"gmail.com.evil.example", "company.example"}}) {
		list := deliveryList(t, db, customerRequest{Provider: provider.key, PageSize: 1, Page: 999})
		if list["total"] != len(provider.domains) || list["page"] != len(provider.domains) || len(list["items"].([]customerRecord)) != 1 {
			t.Fatalf("provider pagination %s: %+v", provider.key, list)
		}
		for _, row := range list["items"].([]customerRecord) {
			if row.Provider != provider.key || row.Delivery.HasAttempted || row.Delivery.HasAccepted {
				t.Fatalf("provider or empty delivery: %+v", row)
			}
		}
	}
	all := deliveryList(t, db, customerRequest{})
	if all["pageSize"] != 10 || len(all["items"].([]customerRecord)) != 10 {
		t.Fatal("default pagination changed", all)
	}
	groups := all["groups"].([]string)
	if len(groups) != 2 || !strings.Contains(strings.Join(groups, "/"), "原有分组") {
		t.Fatal("providers must not replace actual groups", groups)
	}
	group := deliveryList(t, db, customerRequest{Provider: "other", Group: "独立分组"})
	if group["total"] != 1 || group["items"].([]customerRecord)[0].Email != "client@company.example" {
		t.Fatal("provider + group intersection wrong", group)
	}
	for _, q := range []customerRequest{{Provider: "gmail' OR 1=1 --"}, {DeliveryStatus: "accepted OR 1=1"}, {Provider: "googlemail"}, {Query: "\x00bad"}} {
		if _, err := customerList(db, q); err == nil {
			t.Fatal("unsupported filter accepted", q)
		}
	}
}

func TestCustomerDeliveryMixedHistoryDedupAndRawOutcomes(t *testing.T) {
	db := deliveryCustomerStore(t)
	alpha := deliveryCustomer(t, db, "alpha@gmail.com", "客户")
	beta := deliveryCustomer(t, db, "beta@qq.com", "客户")
	deliveryCustomer(t, db, "waiting@googlemail.com", "客户")
	deliveryCustomer(t, db, "unseen@outlook.com", "客户")
	deliveryCustomer(t, db, "cancelled@company.example", "客户")
	when := func(n int) string { return fmt.Sprintf("2026-12-01T00:00:%02d.000000000Z", n) }
	deliveryLog(t, db, "ALPHA@GMAIL.COM", "accepted", when(1))
	linked := deliveryLog(t, db, alpha.Email, "accepted", when(2))
	completeTask := deliveryTask(t, db, "completed")
	deliveryTaskRow(t, db, completeTask, alpha.Email, "accepted", when(2), linked)
	deliveryLog(t, db, alpha.Email, "rejected", when(3))
	orphan := deliveryTask(t, db, "completed")
	deliveryTaskRow(t, db, orphan, alpha.Email, "unknown", when(4), 0)
	pending := deliveryTask(t, db, "draft")
	deliveryTaskRow(t, db, pending, alpha.Email, "pending", when(5), 0)
	deliveryTaskRow(t, db, pending, "waiting@googlemail.com", "pending", when(5), 0)
	cancelled := deliveryTask(t, db, "cancelled")
	deliveryTaskRow(t, db, cancelled, "cancelled@company.example", "pending", when(6), 0)
	active := deliveryTask(t, db, "running")
	inflightLog := deliveryLog(t, db, beta.Email, "unknown", when(7))
	deliveryTaskRow(t, db, active, beta.Email, "sending", when(7), inflightLog)

	list := deliveryList(t, db, customerRequest{Provider: "gmail", DeliveryStatus: "accepted"})
	if list["total"] != 1 {
		t.Fatal("accepted filter did not preserve earlier successes", list)
	}
	row := list["items"].([]customerRecord)[0]
	d := row.Delivery
	if d.Attempts != 4 || d.Accepted != 2 || d.Failed != 1 || d.Unknown != 1 || d.Queued != 1 || d.Sending != 0 || !d.HasAccepted || !d.HasAttempted {
		t.Fatalf("linked task log must count once, pending not attempted: %+v", d)
	}
	if d.LastState != "unknown" || d.LastAttemptAt != when(4) || d.LastAcceptedAt != when(2) || d.LastSender != "sender@example.org" || d.LastSubject != "Synthetic task subject" {
		t.Fatalf("latest attempt must not be replaced by newer queue plan: %+v", d)
	}
	for filter, expected := range map[string]int{"none": 3, "attempted": 2, "accepted": 1, "failed": 1, "unknown": 1, "sending": 1, "queued": 2} {
		list = deliveryList(t, db, customerRequest{DeliveryStatus: filter})
		if list["total"] != expected {
			t.Fatalf("filter %s total=%v expected=%d", filter, list["total"], expected)
		}
	}
	inflight := deliveryList(t, db, customerRequest{Provider: "qq"})["items"].([]customerRecord)[0].Delivery
	if inflight.Attempts != 1 || inflight.Sending != 1 || inflight.Unknown != 0 || inflight.LastState != "sending" {
		t.Fatal("in-flight queue must replace conservative unknown log", inflight)
	}
	history, err := customerDeliveryHistory(db, customerRequest{ID: alpha.ID})
	if err != nil {
		t.Fatal(err)
	}
	h := history.(map[string]any)
	if h["total"] != 5 || len(h["items"].([]customerDeliveryEvent)) != 5 {
		t.Fatal("history dedup/queued rows", history)
	}
	raw, _ := json.Marshal(h)
	if strings.Contains(string(raw), "PRIVATE_BODY") || strings.Contains(string(raw), "access_token") || strings.Contains(string(raw), "Password") {
		t.Fatal("delivery metadata leaked payload or secrets", string(raw))
	}

	// Deleting the linked log leaves task evidence. Deleting that task later
	// removes only that one retained event, never unrelated manual evidence.
	if _, err = db.Exec("DELETE FROM items WHERE id=?", linked); err != nil {
		t.Fatal(err)
	}
	retained := deliveryList(t, db, customerRequest{Query: alpha.Email})["items"].([]customerRecord)[0].Delivery
	if retained.Attempts != 4 || retained.Accepted != 2 {
		t.Fatal("deleted log erased retained queue evidence", retained)
	}
	if _, err = db.Exec("DELETE FROM mail_tasks WHERE id=?", completeTask); err != nil {
		t.Fatal(err)
	}
	retained = deliveryList(t, db, customerRequest{Query: alpha.Email})["items"].([]customerRecord)[0].Delivery
	if retained.Attempts != 3 || retained.Accepted != 1 {
		t.Fatal("deleted both pieces should remove exactly one event", retained)
	}
}

func TestCustomerDeliveryRetainedLogsIdentityAndManualReport(t *testing.T) {
	db := deliveryCustomerStore(t)
	ctx := context.Background()
	c := deliveryCustomer(t, db, "recreated@example.org", "")
	log := deliveryLog(t, db, c.Email, "unknown", "2026-12-01T00:00:01.000000000Z")
	if _, err := db.Exec("INSERT INTO delivery_reports(log_id,recorded) VALUES(?,?)", log, "2026-12-01T00:01:00.000000000Z"); err != nil {
		t.Fatal(err)
	}
	list := deliveryList(t, db, customerRequest{})
	d := list["items"].([]customerRecord)[0].Delivery
	if d.Unknown != 1 || d.Accepted != 0 || d.LastState != "unknown" || d.LastReportedAt == "" {
		t.Fatal("manual report must not invent service acceptance", d)
	}
	history, err := customerDeliveryHistory(db, customerRequest{ID: c.ID})
	if err != nil || history.(map[string]any)["items"].([]customerDeliveryEvent)[0].ReportedAt == "" {
		t.Fatal("history missing manual report marker", history, err)
	}
	if _, err = customerSave(ctx, db, customerRequest{ID: c.ID, Updated: c.Updated, Email: "changed@example.org"}); err != nil {
		t.Fatal(err)
	}
	if deliveryList(t, db, customerRequest{Query: "changed@"})["items"].([]customerRecord)[0].Delivery.HasAttempted {
		t.Fatal("new email must not inherit old address history")
	}
	recreated := deliveryCustomer(t, db, strings.ToUpper(c.Email), "")
	if !deliveryList(t, db, customerRequest{Query: "recreated@"})["items"].([]customerRecord)[0].Delivery.HasAttempted {
		t.Fatal("history identity is email, not customer row ID")
	}
	if _, err = customerDelete(ctx, db, customerRequest{Rows: []customerRecord{recreated}}); err != nil {
		t.Fatal(err)
	}
	if _, err = customerDeliveryHistory(db, customerRequest{ID: recreated.ID}); err == nil {
		t.Fatal("deleted customer history view accepted stale ID")
	}
	if _, err = customerDeliveryHistory(db, customerRequest{ID: 0}); err == nil {
		t.Fatal("empty history identity accepted")
	}

	// Task deletion may remove provenance, but the independent retained log
	// still constitutes one attempt. We call it history rather than guessing.
	remaining := deliveryCustomer(t, db, "remaining@outlook.com", "")
	task := deliveryTask(t, db, "completed")
	accepted := deliveryLog(t, db, remaining.Email, "accepted", timestamp())
	deliveryTaskRow(t, db, task, remaining.Email, "accepted", timestamp(), accepted)
	if _, err = db.Exec("DELETE FROM mail_tasks WHERE id=?", task); err != nil {
		t.Fatal(err)
	}
	history, err = customerDeliveryHistory(db, customerRequest{ID: remaining.ID})
	events := history.(map[string]any)["items"].([]customerDeliveryEvent)
	if err != nil || len(events) != 1 || events[0].Source != "history" || events[0].State != "accepted" {
		t.Fatal("task deletion erased independent history", history, err)
	}
}

func seedCustomerDeliveryCohort(t testing.TB, db *sql.DB) {
	t.Helper()
	task := deliveryTask(t, db, "paused")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 5000; n++ {
		email := fmt.Sprintf("client%05d@gmail.com", n)
		if _, err = tx.Exec("INSERT INTO customers(email,name,group_name,updated) VALUES(?,'合成客户','规模测试',?)", email, timestamp()); err != nil {
			t.Fatal(err)
		}
		res, e := tx.Exec("INSERT INTO items(kind,sender,recipient,subject,label,updated) VALUES('log','sender@example.org',?,'合成主题','Graph 已接受',?)", email, timestamp())
		if e != nil {
			t.Fatal(e)
		}
		id, _ := res.LastInsertId()
		if _, err = tx.Exec("INSERT INTO delivery_results(log_id,state) VALUES(?,'accepted')", id); err != nil {
			t.Fatal(err)
		}
		if n%2 == 0 {
			_, err = tx.Exec("INSERT INTO task_recipients(task_id,email,sender,state,updated,log_id) VALUES(?,?,'sender@example.org','accepted',?,?)", task, email, timestamp(), id)
		} else {
			_, err = tx.Exec("INSERT INTO task_recipients(task_id,email,state,updated) VALUES(?,?,'pending',?)", task, email, timestamp())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestCustomerDeliveryLargeCohortBoundedQueries(t *testing.T) {
	db := deliveryCustomerStore(t)
	seedCustomerDeliveryCohort(t, db)
	start := time.Now()
	list := deliveryList(t, db, customerRequest{Provider: "gmail", DeliveryStatus: "accepted", PageSize: 20, Page: 250})
	elapsed := time.Since(start)
	if list["total"] != 5000 || list["page"] != 250 || len(list["items"].([]customerRecord)) != 20 {
		t.Fatal("large cohort pagination", list)
	}
	for _, row := range list["items"].([]customerRecord) {
		if row.Delivery.Attempts != 1 || row.Delivery.Accepted != 1 {
			t.Fatal("large linked histories counted twice", row)
		}
	}
	if elapsed > 4*time.Second {
		t.Fatalf("5000-customer snapshot blocked too long: %s", elapsed)
	}
	t.Logf("5000 customers + 5000 logs + 5000 task rows, filtered count/page/detail metadata: %s", elapsed)
	if list = deliveryList(t, db, customerRequest{DeliveryStatus: "queued", Page: 9999}); list["total"] != 2500 || list["page"] != 250 {
		t.Fatal("queued filtering total/page mismatch", list)
	}
	if list = deliveryList(t, db, customerRequest{DeliveryStatus: "failed"}); list["total"] != 0 || list["page"] != 1 || len(list["items"].([]customerRecord)) != 0 {
		t.Fatal("empty page sentinel leaked empty customer row", list)
	}
	var indexes int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='index' AND name IN ('customer_delivery_logs','customer_task_delivery_email','customer_task_delivery_log')").Scan(&indexes); err != nil || indexes != 3 {
		t.Fatal("delivery lookup indexes missing", indexes, err)
	}
}

func TestCustomerDeliveryNormalizedJoinIndexes(t *testing.T) {
	db := deliveryCustomerStore(t)
	tables, err := customerDeliveryTables(db)
	if err != nil {
		t.Fatal(err)
	}
	query := `EXPLAIN QUERY PLAN WITH contacts AS (SELECT id,email,name,group_name,updated,'gmail' AS provider FROM customers),` + customerDeliveryEventCTE(tables) + customerDeliveryAggregates + ` SELECT * FROM enriched`
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var indexedStats, indexedLatest bool
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		indexedStats = indexedStats || strings.Contains(detail, "SEARCH s ") && strings.Contains(detail, "email=?")
		indexedLatest = indexedLatest || strings.Contains(detail, "SEARCH a ") && strings.Contains(detail, "email=?")
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !indexedStats || !indexedLatest {
		t.Fatal("normalized customer keys must index both aggregate and recent-result joins")
	}
}

func TestCustomerDeliveryHistoryFreshSummaryAndPagination(t *testing.T) {
	db := deliveryCustomerStore(t)
	c := deliveryCustomer(t, db, "Fresh@Gmail.com", "")
	listed := deliveryList(t, db, customerRequest{})["items"].([]customerRecord)[0]
	if listed.Delivery.HasAttempted {
		t.Fatal("empty list snapshot has attempts")
	}
	for n := 0; n < 21; n++ {
		deliveryLog(t, db, "fresh@gmail.com", "accepted", fmt.Sprintf("2026-12-01T00:00:%02d.000000000Z", n))
	}
	history, err := customerDeliveryHistory(db, customerRequest{ID: c.ID, Page: 999})
	if err != nil {
		t.Fatal(err)
	}
	h := history.(map[string]any)
	summary := h["delivery"].(customerDeliverySummary)
	if h["page"] != 2 || h["total"] != 21 || len(h["items"].([]customerDeliveryEvent)) != 1 || summary.Attempts != 21 || summary.Accepted != 21 || !summary.HasAttempted || !summary.HasAccepted {
		t.Fatal("history summary must refresh independently of the older list and span all pages", h)
	}
	if summary.LastAttemptAt != "2026-12-01T00:00:20.000000000Z" || summary.LastState != "accepted" {
		t.Fatal("history summary latest metadata mismatch", summary)
	}
}

func BenchmarkCustomerDelivery5000(b *testing.B) {
	db := deliveryCustomerStore(b)
	seedCustomerDeliveryCohort(b, db)
	q := customerRequest{Provider: "gmail", DeliveryStatus: "accepted", PageSize: 20, Page: 250}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		value, err := customerList(db, q)
		if err != nil {
			b.Fatal(err)
		}
		if value.(map[string]any)["total"] != 5000 {
			b.Fatal("benchmark cohort changed")
		}
	}
}
