package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func customerTestStore(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openStore(filepath.Join(t.TempDir(), "customers.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = initCustomers(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestCustomersSuffixAndInputParsing(t *testing.T) {
	q := customerRequest{Text: "\ufeff12345\r\nreader@example.org\r\n12345@qq.com\nname@\nx@@example.org\n\nsecond", Suffix: "@QQ.COM", Group: "意向客户"}
	r, err := parseCustomers(q)
	if err != nil || r.Valid != 3 || r.Completed != 2 || r.Duplicates != 1 || len(r.Invalid) != 2 {
		t.Fatalf("unexpected parser result: %+v %v", r, err)
	}
	if r.Rows[0].Email != "12345@qq.com" || r.Rows[1].Email != "reader@example.org" || r.Rows[2].Email != "second@qq.com" || r.Invalid[0].Line != 4 || r.Invalid[1].Line != 5 {
		t.Fatalf("address must only complete missing @, with original line numbers: %+v", r)
	}
	without, err := parseCustomers(customerRequest{Text: "12345\nreader@example.org"})
	if err != nil || without.Valid != 1 || len(without.Invalid) != 1 || without.Completed != 0 {
		t.Fatalf("no explicit suffix means no completion: %+v %v", without, err)
	}
	for _, suffix := range []string{"@", "bad", "a..com", "https://qq.com", "qq.com/path", "a@qq.com", "-bad.example", "a.example-", "q q.com"} {
		if _, err := parseCustomers(customerRequest{Text: "12345", Suffix: suffix}); err == nil {
			t.Fatalf("invalid suffix accepted: %q", suffix)
		}
	}
	for _, q := range []customerRequest{{Text: strings.Repeat("x\n", 10001)}, {Text: strings.Repeat("x", 2<<20+1)}, {Text: "\xff"}, {Text: ""}, {Text: "email\n", Format: "json"}} {
		if _, err := parseCustomers(q); err == nil {
			t.Fatalf("invalid size/encoding/format accepted")
		}
	}
}

func TestCustomersCSVQuotedFieldsAndValidation(t *testing.T) {
	r, err := parseCustomers(customerRequest{Format: "csv", Suffix: "qq.com", Group: "默认组", Text: "\ufeffemail,name,group\r\n12345,\"张三,销售\",新客户\r\nreader@example.org,李四,\r\nname@,坏地址,\r\nwrong@example.org,too,many,columns\n"})
	if err != nil || r.Valid != 2 || r.Completed != 1 || len(r.Invalid) != 2 || r.Rows[0].Name != "张三,销售" || r.Rows[1].Group != "默认组" || r.Rows[0].Group != "新客户" {
		t.Fatalf("CSV result: %+v %v", r, err)
	}
	without, err := parseCustomers(customerRequest{Format: "csv", Text: "one@example.org,One,Group\ntwo@example.org,Two,Group\n"})
	if err != nil || without.Valid != 2 {
		t.Fatalf("headerless supported: %+v %v", without, err)
	}
	for _, raw := range []string{"email,name,password\na@example.org,A,x", "email,name,name\na@example.org,A,B", "email,name,group\n\"unclosed"} {
		if _, err := parseCustomers(customerRequest{Format: "csv", Text: raw}); err == nil {
			t.Fatal("ambiguous header or broken quoting should reject entire file")
		}
	}
}

func TestCustomersPreviewCommitSnapshotAndDuplicates(t *testing.T) {
	db := customerTestStore(t)
	ctx := context.Background()
	q := customerRequest{Text: "12345\nreader@example.org\nREADER@example.org\nbad@", Suffix: "qq.com", Group: "客户"}
	preview, err := customerImport(ctx, db, q, false)
	if err != nil {
		t.Fatal(err)
	}
	p := preview.(customerImportReport)
	if p.Added != 2 || p.Completed != 1 || p.Duplicates != 1 || len(p.Invalid) != 1 || p.PreviewKey == "" {
		t.Fatalf("bad preview %+v", p)
	}
	var count int
	_ = db.QueryRow("SELECT count(*) FROM customers").Scan(&count)
	if count != 0 {
		t.Fatal("preview wrote customers")
	}
	q.PreviewKey = p.PreviewKey
	changed := q
	changed.Suffix = "163.com"
	if _, err = customerImport(ctx, db, changed, true); err == nil {
		t.Fatal("changed confirmation payload accepted")
	}
	out, err := customerImport(ctx, db, q, true)
	if err != nil || out.(customerImportReport).Added != 2 {
		t.Fatalf("import: %+v %v", out, err)
	}
	if _, err = customerImport(ctx, db, q, true); err == nil {
		t.Fatal("old confirmation must not replay a mutation")
	}
	next, err := customerImport(ctx, db, q, false)
	if err != nil || next.(customerImportReport).Added != 0 || next.(customerImportReport).Duplicates != 3 || next.(customerImportReport).Completed != 0 {
		t.Fatalf("existing duplicates: %+v %v", next, err)
	}
	q.Text = "new@example.org"
	p2, _ := customerImport(ctx, db, q, false)
	q.PreviewKey = p2.(customerImportReport).PreviewKey
	if _, err = customerSave(ctx, db, customerRequest{Email: "other@example.org"}); err != nil {
		t.Fatal(err)
	}
	if _, err = customerImport(ctx, db, q, true); err == nil {
		t.Fatal("customer changes must invalidate confirmation")
	}
}

func TestCustomersCRUDRevisionAndAtomicDelete(t *testing.T) {
	db := customerTestStore(t)
	ctx := context.Background()
	a, err := customerSave(ctx, db, customerRequest{Email: "alpha@example.org", Name: "Alpha", Group: "合作"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := customerSave(ctx, db, customerRequest{Email: "beta@example.org", Name: "Beta", Group: "合作"})
	alpha, beta := a.(customerRecord), b.(customerRecord)
	if _, err = customerSave(ctx, db, customerRequest{Email: "ALPHA@example.org"}); err == nil {
		t.Fatal("case-insensitive duplicate accepted")
	}
	changed, err := customerSave(ctx, db, customerRequest{ID: alpha.ID, Updated: alpha.Updated, Email: alpha.Email, Name: "Changed", Group: "新组"})
	if err != nil || changed.(customerRecord).Updated == alpha.Updated {
		t.Fatal("edit did not advance revision", err)
	}
	if _, err = customerSave(ctx, db, customerRequest{ID: alpha.ID, Updated: alpha.Updated, Email: alpha.Email, Name: "Stale"}); err == nil {
		t.Fatal("stale edit accepted")
	}
	if _, err = customerDelete(ctx, db, customerRequest{Rows: []customerRecord{beta, alpha}}); err == nil {
		t.Fatal("stale batch delete accepted")
	}
	var count int
	_ = db.QueryRow("SELECT count(*) FROM customers").Scan(&count)
	if count != 2 {
		t.Fatal("partial batch delete committed")
	}
	listed, err := customerList(db, customerRequest{Query: "changed", PageSize: 1000, Page: 999})
	if err != nil {
		t.Fatal(err)
	}
	list := listed.(map[string]any)
	if list["total"] != 1 || list["page"] != 1 || list["items"].([]customerRecord)[0].Name != "Changed" {
		t.Fatalf("search/pagination %+v", list)
	}
	if _, err = customerDelete(ctx, db, customerRequest{Rows: []customerRecord{changed.(customerRecord), beta}}); err != nil {
		t.Fatal(err)
	}
	listed, err = customerList(db, customerRequest{})
	if err != nil || listed.(map[string]any)["total"] != 0 {
		t.Fatal("delete failed", err)
	}
}

func TestCustomersImportAtomicFailureAndNoRawDiagnostics(t *testing.T) {
	db := customerTestStore(t)
	ctx := context.Background()
	q := customerRequest{Text: "one@example.org\ntwo@example.org\nSYNTHETIC-SECRET----bad"}
	p, err := customerImport(ctx, db, q, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), "SYNTHETIC-SECRET") {
		t.Fatal("raw invalid line echoed")
	}
	q.PreviewKey = p.(customerImportReport).PreviewKey
	if _, err = db.Exec("CREATE TRIGGER fail_second_customer BEFORE INSERT ON customers WHEN NEW.email='two@example.org' BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END;"); err != nil {
		t.Fatal(err)
	}
	if _, err = customerImport(ctx, db, q, true); err == nil {
		t.Fatal("expected transaction failure")
	}
	var count int
	_ = db.QueryRow("SELECT count(*) FROM customers").Scan(&count)
	if count != 0 {
		t.Fatal("partial import committed")
	}
	before, _ := customerImport(ctx, db, q, false)
	if before.(customerImportReport).PreviewKey != q.PreviewKey {
		t.Fatal("failed transaction advanced confirmation revision")
	}
}
