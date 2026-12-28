package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func qqRosterExtrasTestDesk(t *testing.T) (*desk, qqRosterRequest) {
	t.Helper()
	q := qqRosterRequest{ConnectionID: "SYNTHETIC-CONNECTION", JobID: "SYNTHETIC-JOB", SnapshotKey: "SYNTHETIC-SNAPSHOT", AcceptCandidates: true, Group: "合成分组"}
	s := &qqRosterSnapshot{Key: q.SnapshotKey, JobID: q.JobID, ConnectionID: q.ConnectionID,
		Created: time.Now().UTC().Format(time.RFC3339Nano), Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano),
		Identity: qqRosterIdentity{UserID: "10000", Nickname: "合成账号"},
		Groups:   []qqRosterGroup{{GroupID: "20001", Name: "合成群", MemberCount: 2}},
		RawRows:  2, Warnings: []string{}, People: []qqRosterPerson{
			{QQ: "10003", Name: "\t =HYPERLINK(\"synthetic\")", Nickname: "中文,姓名", Card: "名片\n第二行", Groups: []qqRosterMemberSource{{ID: "20001", Name: "合成群", Role: "member"}}, SourceGroupName: "合成群"},
			{QQ: "10005", Name: "普通成员", Groups: []qqRosterMemberSource{{ID: "20001", Name: "合成群", Role: "member"}}, SourceGroupName: "合成群"},
		}}
	d := &desk{db: customerTestStore(t)}
	d.qqRoster.connection = &qqRosterConnection{id: q.ConnectionID}
	d.qqRoster.job = &qqRosterJob{id: q.JobID, state: "completed"}
	d.qqRoster.snapshot = s
	return d, q
}

func qqRosterExtrasJSON(t *testing.T, value any) map[string]any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err = json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestQQRosterExportAndSnapshotPaging(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	ctx := context.Background()
	q.Format = "txt"
	result, err := d.qqRosterExtras(ctx, "qqRosterExport", q)
	if err != nil || qqRosterExtrasJSON(t, result)["content"] != "10003\n10005\n" {
		t.Fatal("TXT export should contain sorted unique canonical IDs", err)
	}
	q.Format = "csv"
	result, err = d.qqRosterExtras(ctx, "qqRosterExport", q)
	if err != nil {
		t.Fatal(err)
	}
	content := qqRosterExtrasJSON(t, result)["content"].(string)
	if !strings.HasPrefix(content, "\ufeff") {
		t.Fatal("CSV should have UTF-8 BOM")
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(content, "\ufeff"))).ReadAll()
	if err != nil || len(rows) != 3 || !strings.HasPrefix(rows[1][1], "'\t =") || rows[1][2] != "中文,姓名" || rows[1][3] != "名片\n第二行" {
		t.Fatal("CSV should round trip quoting/newline and neutralize formula", err)
	}
	q.Query, q.PageSize, q.Page = "普通", 1, 2000000000
	result, err = d.qqRosterExtras(ctx, "qqRosterList", q)
	if err != nil {
		t.Fatal(err)
	}
	list := qqRosterExtrasJSON(t, result)
	if list["total"] != float64(1) || list["page"] != float64(1) || len(list["items"].([]any)) != 1 {
		t.Fatal("filtered pagination should clamp page")
	}
	q.Format = "json"
	result, err = d.qqRosterExtras(ctx, "qqRosterExport", q)
	if err != nil {
		t.Fatal(err)
	}
	var exported qqRosterSnapshot
	if json.Unmarshal([]byte(qqRosterExtrasJSON(t, result)["content"].(string)), &exported) != nil || len(exported.People) != 2 || exported.People[0].Name != d.qqRoster.snapshot.People[0].Name {
		t.Fatal("JSON export should preserve original names")
	}
	q.SnapshotKey = "stale"
	if _, err = d.qqRosterExtras(ctx, "qqRosterExport", q); err == nil {
		t.Fatal("stale snapshot should be rejected")
	}
}

func TestQQRosterCSVFormulaCells(t *testing.T) {
	for _, value := range []string{"=1", "+1", "-1", "@sum(1)", " \t=1", "\r\n@cmd", "\u00a0+1", "\x00=1"} {
		if got := qqRosterCSVCell(value); got != "'"+value {
			t.Fatalf("formula cell not neutralized: %q", value)
		}
	}
	for _, value := range []string{"普通", "10003", "O'Neil", "a=b", ""} {
		if qqRosterCSVCell(value) != value {
			t.Fatal("ordinary cell changed")
		}
	}
}

func TestQQRosterCustomerPreviewConfirmAndVersionBinding(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	ctx := context.Background()
	count := func() int {
		var n int
		if err := d.db.QueryRow("SELECT count(*) FROM customers").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	q.AcceptCandidates = false
	if _, err := d.qqRosterExtras(ctx, "qqRosterCustomerPreview", q); err == nil {
		t.Fatal("candidate conversion requires acknowledgment")
	}
	q.AcceptCandidates = true
	preview, err := d.qqRosterExtras(ctx, "qqRosterCustomerPreview", q)
	if err != nil || count() != 0 {
		t.Fatal("preview must not write customers", err)
	}
	report := preview.(customerImportReport)
	if report.Added != 2 || report.PreviewKey == "" {
		t.Fatal("preview should show new rows")
	}
	q.PreviewKey = report.PreviewKey
	if _, err = d.qqRosterExtras(ctx, "qqRosterCustomerImport", q); err == nil || count() != 0 {
		t.Fatal("commit requires explicit Confirm")
	}
	q.Confirm = true
	changed := q
	changed.Group = "另一个组"
	if _, err = d.qqRosterExtras(ctx, "qqRosterCustomerImport", changed); err == nil || count() != 0 {
		t.Fatal("changed group must invalidate preview")
	}
	committed, err := d.qqRosterExtras(ctx, "qqRosterCustomerImport", q)
	if err != nil || committed.(customerImportReport).Added != 2 || count() != 2 {
		t.Fatal("confirmed import should add only listed customers", err)
	}
	if _, err = d.qqRosterExtras(ctx, "qqRosterCustomerImport", q); err == nil || count() != 2 {
		t.Fatal("stale/double confirmation must not create duplicates")
	}
	preview, err = d.qqRosterExtras(ctx, "qqRosterCustomerPreview", q)
	if err != nil || preview.(customerImportReport).Added != 0 || preview.(customerImportReport).Duplicates != 2 {
		t.Fatal("existing customer should be skipped", err)
	}
	q.PreviewKey = preview.(customerImportReport).PreviewKey
	d.qqRoster.snapshot.Key = "new-key"
	if _, err = d.qqRosterExtras(ctx, "qqRosterCustomerImport", q); err == nil {
		t.Fatal("changed snapshot must invalidate confirmation")
	}
}

func TestQQRosterCustomerLimitsAndNameNormalization(t *testing.T) {
	s := &qqRosterSnapshot{People: make([]qqRosterPerson, maxCustomerImport+1)}
	if _, err := qqRosterCustomerRequest(s, "group"); err == nil {
		t.Fatal("must not truncate oversized roster")
	}
	name := qqRosterCustomerName("\t第一行\r\n" + strings.Repeat("汉", 100))
	if len(name) > 160 || strings.ContainsAny(name, "\r\n\t") || !singleLine(name, 160) {
		t.Fatal("customer name should be bounded single-line UTF-8")
	}
}

func TestQQRosterPublicRecoveryDoesNotNeedCredentialOrContactSource(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	// This synthetic connection has no HTTP client at all. State recovery must
	// work even when the external local QQ client is no longer available.
	state, err := d.qqRosterExtras(context.Background(), "qqRosterState", qqRosterRequest{})
	if err != nil {
		t.Fatal(err)
	}
	public := qqRosterExtrasJSON(t, state)
	if public["connected"] != true || public["connectionID"] != q.ConnectionID || public["job"].(map[string]any)["snapshotKey"] != q.SnapshotKey {
		t.Fatal("browser reload must recover the same job and snapshot")
	}
	encoded, _ := json.Marshal(public)
	if strings.Contains(string(encoded), "token") || strings.Contains(string(encoded), "endpoint") {
		t.Fatal("recovery must expose only public runtime state")
	}
	d.qqRoster.connection = nil
	state, err = d.qqRosterExtras(context.Background(), "qqRosterState", qqRosterRequest{})
	if err != nil || qqRosterExtrasJSON(t, state)["connected"] != false {
		t.Fatal("disconnected recovery should not recreate a connection")
	}
}

func TestQQRosterLevelsSummaryAndExportKeepFrozenThreshold(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	s := d.qqRoster.snapshot
	zero := 0
	s.People[0].QQLevel = &zero
	s.Options.MinimumQQLevel = 16
	s.LevelTotal, s.LevelChecked, s.ExcludedLowLevel, s.UnknownLevel = 4, 4, 1, 1
	raw, err := d.qqRosterExtras(context.Background(), "qqRosterList", q)
	if err != nil {
		t.Fatal(err)
	}
	listed := qqRosterExtrasJSON(t, raw)
	summary := listed["summary"].(map[string]any)
	if summary["minimumQQLevel"] != float64(16) || summary["levelChecked"] != float64(4) || summary["excludedLowLevel"] != float64(1) || summary["unknownLevel"] != float64(1) || listed["options"].(map[string]any)["minimumQQLevel"] != float64(16) {
		t.Fatal("list summary must reflect frozen snapshot threshold and independent counts")
	}
	items := listed["items"].([]any)
	if items[0].(map[string]any)["qqLevel"] != float64(0) {
		t.Fatal("known account level zero must not be encoded as unknown")
	}
	if _, exists := items[1].(map[string]any)["qqLevel"]; exists {
		t.Fatal("unqueried level must not be fabricated as zero")
	}
	q.Format = "csv"
	raw, err = d.qqRosterExtras(context.Background(), "qqRosterExport", q)
	if err != nil {
		t.Fatal(err)
	}
	content := qqRosterExtrasJSON(t, raw)["content"].(string)
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(content, "\ufeff"))).ReadAll()
	if err != nil || rows[0][7] != "qq_level" || rows[1][7] != "0" || rows[2][7] != "" {
		t.Fatal("CSV must distinguish known zero from level not queried", err)
	}
	key16 := qqRosterCustomerPreviewKey(s, q, "fixed-customer-revision")
	s.Options.MinimumQQLevel = 17
	if key16 == qqRosterCustomerPreviewKey(s, q, "fixed-customer-revision") {
		t.Fatal("preview binding should include immutable filtering options")
	}
}
