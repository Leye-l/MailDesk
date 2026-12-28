package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func qqCustomerTestPerson(qq string, level int, checked time.Time) qqRosterPerson {
	p := qqRosterPerson{QQ: qq, Name: "显示名称", Nickname: "昵称" + qq, Card: "群名片", EmailCandidate: "ignored@attacker.example",
		Groups: []qqRosterMemberSource{{ID: "90001", Name: "最近采集\n来源群", Role: "member"}}, LevelState: "unknown"}
	if level >= 0 {
		p.QQLevel = &level
		p.LevelCheckedAt = checked.UTC().Format(time.RFC3339Nano)
		p.LevelSource, p.LevelState = "fresh", "passed"
	}
	return p
}

func qqCustomerTestSnapshot(key string, people ...qqRosterPerson) *qqRosterSnapshot {
	return &qqRosterSnapshot{Key: key, People: people, Options: qqRosterOptions{CustomerGroup: "采集客户"}}
}

func qqCustomerTestCommit(t *testing.T, db *sql.DB, s *qqRosterSnapshot) qqCustomerSaveReport {
	t.Helper()
	prepared, err := prepareQQRosterCustomerSave(context.Background(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prepared.Rollback() })
	report, err := prepared.Commit()
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func qqCustomerTestList(t *testing.T, db *sql.DB, q customerRequest) map[string]any {
	t.Helper()
	value, err := customerList(db, q)
	if err != nil {
		t.Fatal(err)
	}
	return value.(map[string]any)
}

func qqCustomerTestCounts(t *testing.T, db *sql.DB, wantCustomers, wantProfiles, wantBatches int) {
	t.Helper()
	for table, want := range map[string]int{"customers": wantCustomers, "qq_customer_profiles": wantProfiles, "qq_customer_save_batches": wantBatches} {
		var count int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
			t.Fatalf("%s: count %d want %d err %v", table, count, want, err)
		}
	}
}

func TestQQCustomerSaveDurableProfileAndBatchAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qq-customers.sqlite")
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = initCustomers(db); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Minute).UTC()
	p := qqCustomerTestPerson("12345", 17, when)
	p.Nickname = "第一行\n第二行\t" + strings.Repeat("昵称", 50)
	p.Card = "群\x00名片"
	s := qqCustomerTestSnapshot("durable-batch", p, qqCustomerTestPerson("23456", -1, when))
	s.Options.CustomerGroup = ""
	report := qqCustomerTestCommit(t, db, s)
	if report.BatchID != s.Key || report.Added != 2 || report.Updated != 0 || report.Total != 2 || report.SavedAt == "" {
		t.Fatalf("bad report %+v", report)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = initCustomers(db); err != nil {
		t.Fatal(err)
	}
	list := qqCustomerTestList(t, db, customerRequest{Query: "12345"})
	items := list["items"].([]customerRecord)
	if list["total"] != 1 || len(items) != 1 || items[0].Email != "12345@qq.com" || items[0].Group != "QQ群成员" {
		t.Fatalf("not durable or accepted client email override: %+v", list)
	}
	profile := items[0].QQProfile
	if profile == nil || profile.QQ != "12345" || profile.QQLevel == nil || *profile.QQLevel != 17 ||
		profile.LevelCheckedAt != when.Format(storeTimeFormat) || profile.LevelSource != "fresh" || profile.FirstSeen != report.SavedAt || profile.LastSeen != report.SavedAt ||
		!singleLine(profile.Nickname, 160) || profile.Card != "群 名片" || profile.Groups[0].Name != p.Groups[0].Name {
		t.Fatalf("profile %+v", profile)
	}
	unknown := qqCustomerTestList(t, db, customerRequest{Query: "23456"})["items"].([]customerRecord)[0].QQProfile
	if unknown.QQLevel != nil || unknown.LevelCheckedAt != "" || unknown.LevelSource != "" {
		t.Fatalf("unknown must remain NULL: %+v", unknown)
	}
	var durable qqCustomerSaveReport
	if err = db.QueryRow("SELECT batch_id,added,updated,total,saved_at FROM qq_customer_save_batches WHERE batch_id=?", report.BatchID).
		Scan(&durable.BatchID, &durable.Added, &durable.Updated, &durable.Total, &durable.SavedAt); err != nil || durable != report {
		t.Fatalf("durable report %+v %v", durable, err)
	}
	var taskTables int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('mail_tasks','task_recipients')").Scan(&taskTables); err != nil || taskTables != 0 {
		t.Fatal("save created task schema", taskTables, err)
	}
}

func TestQQCustomerSaveBatchIdempotentAndDoesNotResurrectDeletedCustomer(t *testing.T) {
	db := customerTestStore(t)
	s := qqCustomerTestSnapshot("same-batch", qqCustomerTestPerson("12345", 17, time.Now().Add(-time.Minute)))
	first := qqCustomerTestCommit(t, db, s)
	s.People[0].Nickname = "must not overwrite on replay"
	second := qqCustomerTestCommit(t, db, s)
	if first != second {
		t.Fatalf("replay changed durable report: %+v %+v", first, second)
	}
	item := qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0]
	if item.QQProfile.Nickname != "昵称12345" {
		t.Fatal("replay changed profile", item.QQProfile)
	}
	if _, err := customerDelete(context.Background(), db, customerRequest{Rows: []customerRecord{item}}); err != nil {
		t.Fatal(err)
	}
	qqCustomerTestCounts(t, db, 0, 0, 1)
	if got := qqCustomerTestCommit(t, db, s); got != first {
		t.Fatal("deleted batch report changed", got)
	}
	qqCustomerTestCounts(t, db, 0, 0, 1)
	s.Key = "new-independent-batch"
	if got := qqCustomerTestCommit(t, db, s); got.Added != 1 || got.Updated != 0 {
		t.Fatal("new batch should re-add explicitly selected current member", got)
	}
	qqCustomerTestCounts(t, db, 1, 1, 2)
}

func TestQQCustomerSavePreservesManualFieldsEmailAndDeliveryHistory(t *testing.T) {
	db := deliveryCustomerStore(t)
	value, err := customerSave(context.Background(), db, customerRequest{Email: "12345@QQ.COM", Name: "手工名称", Group: "手工分组"})
	if err != nil {
		t.Fatal(err)
	}
	manual := value.(customerRecord)
	logID := deliveryLog(t, db, manual.Email, "accepted", time.Now().Add(-time.Minute).Format(storeTimeFormat))
	s := qqCustomerTestSnapshot("manual-existing", qqCustomerTestPerson("12345", 17, time.Now().Add(-time.Minute)))
	if got := qqCustomerTestCommit(t, db, s); got.Added != 0 || got.Updated != 1 {
		t.Fatal("candidate address failed to match", got)
	}
	item := qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0]
	if item.ID != manual.ID || item.Email != manual.Email || item.Name != manual.Name || item.Group != manual.Group || item.Updated != manual.Updated ||
		item.QQProfile == nil || !item.Delivery.HasAccepted || item.Delivery.Accepted != 1 {
		t.Fatalf("manual contact/history overwritten %+v", item)
	}
	value, err = customerSave(context.Background(), db, customerRequest{ID: item.ID, Updated: item.Updated, Email: "changed@gmail.com", Name: "再次手改", Group: "最终分组"})
	if err != nil {
		t.Fatal(err)
	}
	changed := value.(customerRecord)
	s.Key = "matched-by-profile"
	s.People[0].Nickname = "新昵称"
	if got := qqCustomerTestCommit(t, db, s); got.Added != 0 || got.Updated != 1 {
		t.Fatal("profile identity failed to match after manual email change", got)
	}
	item = qqCustomerTestList(t, db, customerRequest{Query: "12345"})["items"].([]customerRecord)[0]
	if item.Email != changed.Email || item.Name != changed.Name || item.Group != changed.Group || item.Updated != changed.Updated || item.QQProfile.Nickname != "新昵称" {
		t.Fatalf("manual fields overwritten by new batch: %+v", item)
	}
	var retainedRecipient, state string
	if err = db.QueryRow("SELECT recipient FROM items WHERE id=?", logID).Scan(&retainedRecipient); err != nil || retainedRecipient != manual.Email {
		t.Fatal("source delivery history changed", retainedRecipient, err)
	}
	if err = db.QueryRow("SELECT state FROM delivery_results WHERE log_id=?", logID).Scan(&state); err != nil || state != "accepted" {
		t.Fatal("delivery status changed", state, err)
	}
	qqCustomerTestCounts(t, db, 1, 1, 2)
}

func TestQQCustomerSaveUnknownAndOlderCannotEraseKnownLevel(t *testing.T) {
	db := customerTestStore(t)
	when := time.Now().Add(-3 * time.Minute).UTC()
	s := qqCustomerTestSnapshot("known", qqCustomerTestPerson("12345", 17, when))
	first := qqCustomerTestCommit(t, db, s)
	var beforeRevision string
	if err := db.QueryRow("SELECT revision FROM customers_meta WHERE id=1").Scan(&beforeRevision); err != nil {
		t.Fatal(err)
	}
	s.Key = "unknown"
	s.People[0] = qqCustomerTestPerson("12345", -1, when)
	s.People[0].Nickname = "已更新昵称"
	qqCustomerTestCommit(t, db, s)
	s.Key = "older-known"
	s.People[0] = qqCustomerTestPerson("12345", 99, when.Add(-time.Minute))
	s.People[0].LevelSource = "cache"
	qqCustomerTestCommit(t, db, s)
	p := qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0].QQProfile
	if p.QQLevel == nil || *p.QQLevel != 17 || p.LevelCheckedAt != when.Format(storeTimeFormat) || p.LevelSource != "fresh" || p.FirstSeen != first.SavedAt || p.LastSeen <= first.SavedAt {
		t.Fatalf("known observation regressed %+v", p)
	}
	s.Key = "newer-known"
	s.People[0] = qqCustomerTestPerson("12345", 18, when.Add(time.Minute))
	s.People[0].LevelSource = "cache"
	last := qqCustomerTestCommit(t, db, s)
	p = qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0].QQProfile
	if *p.QQLevel != 18 || p.LevelSource != "cache" || p.LevelCheckedAt != when.Add(time.Minute).Format(storeTimeFormat) || p.FirstSeen != first.SavedAt || p.LastSeen != last.SavedAt {
		t.Fatal("newer known observation not applied", p)
	}
	var afterRevision string
	if err := db.QueryRow("SELECT revision FROM customers_meta WHERE id=1").Scan(&afterRevision); err != nil || afterRevision <= beforeRevision {
		t.Fatal("profile update did not invalidate customer previews", beforeRevision, afterRevision, err)
	}
}

func TestQQCustomerSaveSQLFailureRollsBackEverything(t *testing.T) {
	db := customerTestStore(t)
	var revision string
	_ = db.QueryRow("SELECT revision FROM customers_meta WHERE id=1").Scan(&revision)
	if _, err := db.Exec("CREATE TRIGGER reject_second_qq_profile BEFORE INSERT ON qq_customer_profiles WHEN NEW.qq='23456' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END;"); err != nil {
		t.Fatal(err)
	}
	s := qqCustomerTestSnapshot("failing", qqCustomerTestPerson("12345", -1, time.Now()), qqCustomerTestPerson("23456", -1, time.Now()))
	prepared, err := prepareQQRosterCustomerSave(context.Background(), db, s)
	if err == nil || prepared != nil {
		t.Fatal("synthetic SQL failure not returned", prepared, err)
	}
	qqCustomerTestCounts(t, db, 0, 0, 0)
	var after string
	_ = db.QueryRow("SELECT revision FROM customers_meta WHERE id=1").Scan(&after)
	if after != revision {
		t.Fatal("revision escaped rolled-back transaction")
	}
}

func TestQQCustomerSaveRollbackCancellationAndEmptyBatch(t *testing.T) {
	db := customerTestStore(t)
	s := qqCustomerTestSnapshot("rollback", qqCustomerTestPerson("12345", -1, time.Now()))
	prepared, err := prepareQQRosterCustomerSave(context.Background(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = prepared.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err = prepared.Commit(); !errors.Is(err, sql.ErrTxDone) {
		t.Fatal("rolled-back transaction committed", err)
	}
	qqCustomerTestCounts(t, db, 0, 0, 0)
	ctx, cancel := context.WithCancel(context.Background())
	s.Key = "cancelled"
	prepared, err = prepareQQRosterCustomerSave(ctx, db, s)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err = prepared.Commit(); err == nil {
		t.Fatal("cancelled transaction committed")
	}
	qqCustomerTestCounts(t, db, 0, 0, 0)
	empty := qqCustomerTestSnapshot("empty")
	report := qqCustomerTestCommit(t, db, empty)
	if report.Total != 0 || report.Added != 0 || report.Updated != 0 || report.BatchID != "empty" {
		t.Fatal("empty completed batch should save report only", report)
	}
	qqCustomerTestCounts(t, db, 0, 0, 1)
}

func TestQQCustomerSaveNicknameQQSearchBeforePaginationAndNonQQCompatibility(t *testing.T) {
	db := customerTestStore(t)
	people := []qqRosterPerson{}
	for _, qq := range []string{"12345", "23456", "34567", "45678"} {
		p := qqCustomerTestPerson(qq, -1, time.Now())
		p.Name, p.Card = "人工显示名", ""
		p.Nickname = "公共搜索昵称" + qq
		people = append(people, p)
	}
	qqCustomerTestCommit(t, db, qqCustomerTestSnapshot("search", people...))
	if _, err := customerSave(context.Background(), db, customerRequest{Email: "plain@gmail.com", Name: "普通客户"}); err != nil {
		t.Fatal(err)
	}
	list := qqCustomerTestList(t, db, customerRequest{Query: "公共搜索昵称", PageSize: 1, Page: 999})
	if list["total"] != 4 || list["page"] != 4 || len(list["items"].([]customerRecord)) != 1 || list["items"].([]customerRecord)[0].QQProfile.QQ != "12345" {
		t.Fatal("nickname search ran after page selection", list)
	}
	plain := qqCustomerTestList(t, db, customerRequest{Query: "plain"})["items"].([]customerRecord)[0]
	raw, err := json.Marshal(plain)
	if err != nil || plain.QQProfile != nil || strings.Contains(string(raw), "qqProfile") || plain.Provider != "gmail" {
		t.Fatal("non-QQ customer compatibility changed", string(raw), err)
	}
	if group := qqCustomerTestList(t, db, customerRequest{Query: "12345", Group: "其他分组"}); group["total"] != 0 {
		t.Fatal("QQ search bypassed existing group filter", group)
	}
}

func TestQQCustomerSaveRejectsInvalidSnapshotAndProfileCollisionAtomically(t *testing.T) {
	db := customerTestStore(t)
	when := time.Now().Add(-time.Minute)
	valid := qqCustomerTestPerson("12345", 17, when)
	for name, mutate := range map[string]func(*qqRosterSnapshot){
		"blank key":       func(s *qqRosterSnapshot) { s.Key = "" },
		"invalid QQ":      func(s *qqRosterSnapshot) { s.People[0].QQ = "0012345" },
		"duplicate QQ":    func(s *qqRosterSnapshot) { s.People = append(s.People, s.People[0]) },
		"too many":        func(s *qqRosterSnapshot) { s.People = make([]qqRosterPerson, maxCustomerImport+1) },
		"invalid group":   func(s *qqRosterSnapshot) { s.Options.CustomerGroup = "bad\ngroup" },
		"invalid source":  func(s *qqRosterSnapshot) { s.People[0].Groups[0].ID = "bad" },
		"invalid level":   func(s *qqRosterSnapshot) { level := 1000; s.People[0].QQLevel = &level },
		"invalid checked": func(s *qqRosterSnapshot) { s.People[0].LevelCheckedAt = "bad" },
		"below filter":    func(s *qqRosterSnapshot) { s.Options.MinimumQQLevel = 18 },
	} {
		t.Run(name, func(t *testing.T) {
			s := qqCustomerTestSnapshot("invalid", cloneQQRosterPeople([]qqRosterPerson{valid})...)
			mutate(s)
			if tx, err := prepareQQRosterCustomerSave(context.Background(), db, s); err == nil {
				_ = tx.Rollback()
				t.Fatal("invalid snapshot accepted")
			}
			qqCustomerTestCounts(t, db, 0, 0, 0)
		})
	}
	qqCustomerTestCommit(t, db, qqCustomerTestSnapshot("first", valid))
	item := qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0]
	if _, err := customerSave(context.Background(), db, customerRequest{ID: item.ID, Updated: item.Updated, Email: "23456@qq.com", Name: item.Name, Group: item.Group}); err != nil {
		t.Fatal(err)
	}
	s := qqCustomerTestSnapshot("collision", qqCustomerTestPerson("34567", -1, when), qqCustomerTestPerson("23456", -1, when))
	if prepared, err := prepareQQRosterCustomerSave(context.Background(), db, s); err == nil {
		_ = prepared.Rollback()
		t.Fatal("conflicting QQ/customer association accepted")
	}
	qqCustomerTestCounts(t, db, 1, 1, 1)
	before := qqCustomerTestList(t, db, customerRequest{})["items"].([]customerRecord)[0].QQProfile
	if !reflect.DeepEqual(before.Groups, valid.Groups) || before.QQ != "12345" {
		t.Fatal("profile collision changed original association", before)
	}
}
