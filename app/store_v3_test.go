//go:build windows

package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func testStoreV3(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openStore(filepath.Join(t.TempDir(), "数据 # 3.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func storePage(t *testing.T, db *sql.DB, a action) map[string]any {
	t.Helper()
	page, err := listing(db, a)
	if err != nil {
		t.Fatal(err)
	}
	return page.(map[string]any)
}
func listedV3(t *testing.T, db *sql.DB, kind string) []item {
	t.Helper()
	return storePage(t, db, action{Item: item{Kind: kind}})["items"].([]item)
}

func legacyV3Fixture(t *testing.T, path string, bad bool) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
 CREATE TABLE items(id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,
 sender TEXT COLLATE NOCASE DEFAULT '',recipient TEXT DEFAULT '',
 subject TEXT DEFAULT '',body TEXT DEFAULT '',label TEXT DEFAULT '',updated TEXT NOT NULL);
 CREATE UNIQUE INDEX addresses ON items(sender) WHERE kind='account';
 CREATE INDEX recency ON items(kind,updated DESC);
 CREATE TABLE settings(id INTEGER PRIMARY KEY,client TEXT);
 INSERT INTO settings VALUES(1,'00000000-1111-2222-3333-444444444444');
 INSERT INTO items(kind,sender,label,updated) VALUES('account','one@example.com','工作','1');
 INSERT INTO items(kind,body,subject,updated) VALUES('draft','V2-private-text-旧稿','标题','2');
 INSERT INTO items(kind,body,label,updated) VALUES('template','<p>V2-also-private</p>','模板','3');
 INSERT INTO items(kind,body,subject,updated) VALUES('draft','','空白','4');
 INSERT INTO items(kind,sender,subject,updated) VALUES('log','one@example.com','摘要','5');`)
	if err != nil {
		t.Fatal(err)
	}
	if bad {
		if _, err = db.Exec("INSERT INTO items(kind,body,updated) VALUES('draft',x'BAD0','6')"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestV3ProtectedMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacyV3Fixture(t, path, false)
	for range 2 {
		db, err := openStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var count int
		if err = db.QueryRow("SELECT count(*) FROM items WHERE typeof(body)='blob' AND kind IN ('draft','template')").Scan(&count); err != nil || count != 3 {
			t.Fatal("ciphertext", count, err)
		}
		page := storePage(t, db, action{Item: item{Kind: "draft"}})
		rows := page["items"].([]item)
		if len(rows) != 2 || rows[0].Body != "" || rows[1].Body != "V2-private-text-旧稿" || rows[1].Format != "Text" || rows[1].ID != 2 || rows[1].Updated != "2" {
			t.Fatal("draft migration")
		}
		if page["client"] != "00000000-1111-2222-3333-444444444444" {
			t.Fatal("client changed")
		}
		templates := listedV3(t, db, "template")
		if len(templates) != 1 || templates[0].Body != "<p>V2-also-private</p>" || templates[0].Format != "Text" {
			t.Fatal("legacy template must be plain text")
		}
		if len(listedV3(t, db, "account")) != 1 || len(listedV3(t, db, "log")) != 1 {
			t.Fatal("lost metadata")
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("V2-private-text")) || bytes.Contains(raw, []byte("V2-also-private")) {
		t.Fatal("old body left in database", err)
	}
}

func TestV3RejectPartialMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.sqlite")
	legacyV3Fixture(t, path, true)
	if db, err := openStore(path); err == nil {
		db.Close()
		t.Fatal("accepted malformed legacy row")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, marker int
	var body string
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 0 {
		t.Fatal("version changed after rollback", err)
	}
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='protection'").Scan(&marker); err != nil || marker != 0 {
		t.Fatal("DDL survived rollback", err)
	}
	if err = db.QueryRow("SELECT body FROM items WHERE id=2").Scan(&body); err != nil || body != "V2-private-text-旧稿" {
		t.Fatal("partial migration", err)
	}
}

func TestV3ProtectedHTMLAndBinding(t *testing.T) {
	db := testStoreV3(t)
	raw := item{Kind: "template", Sender: "one@example.com", Recipient: "other@example.com", Label: "名称", Format: "HTML", Body: "<p>V3-private-content<strong>正文</strong></p>"}
	v, err := save(db, raw)
	if err != nil {
		t.Fatal(err)
	}
	saved := v.(item)
	if saved.ID == 0 || saved.Sender != "" || saved.Recipient != "" || saved.Body != raw.Body {
		t.Fatal("invalid metadata")
	}
	var ct []byte
	if err = db.QueryRow("SELECT body FROM items WHERE id=?", saved.ID).Scan(&ct); err != nil || len(ct) == 0 || bytes.Contains(ct, []byte("V3-private-content")) {
		t.Fatal("invalid encrypted body", err)
	}
	if got := listedV3(t, db, "template"); len(got) != 1 || got[0] != saved {
		t.Fatal("template did not round-trip")
	}
	for _, wrong := range []item{{ID: saved.ID, Kind: "draft", Format: "HTML"}, {ID: saved.ID + 1, Kind: "template", Format: "HTML"}, {ID: saved.ID, Kind: "template", Format: "Text"}} {
		if _, err := readBody(wrong, ct); err == nil {
			t.Fatal("wrong context accepted")
		}
	}
	if _, err = db.Exec("UPDATE items SET body='plain text' WHERE id=?", saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = listing(db, action{Item: item{Kind: "template"}}); err == nil {
		t.Fatal("unprotected V3 row was accepted")
	}
}

func TestV3ProfileMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.sqlite")
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE protection SET marker=x'01' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if next, err := openStore(path); err == nil {
		next.Close()
		t.Fatal("invalid protection marker accepted")
	}
}

func TestV3RejectUnknownStore(t *testing.T) {
	for _, ddl := range []string{"CREATE TABLE other(id INTEGER)", "CREATE TABLE items(id INTEGER,kind TEXT,sender TEXT)", "PRAGMA user_version=9"} {
		path := filepath.Join(t.TempDir(), "foreign.sqlite")
		f, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if test, err := openStore(path); err == nil {
			test.Close()
			t.Fatal("accepted foreign store")
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("file changed: %s (%v)", ddl, err)
		}
	}
}

func TestV3DraftValidationAndAtomicEdits(t *testing.T) {
	db := testStoreV3(t)
	draft := item{Kind: "draft", Sender: "test@", Recipient: "not-yet-complete", Subject: "part", Body: strings.Repeat("x", maxBodyBytes)}
	if err := validate(draft, true); err == nil {
		t.Fatal("incomplete sender was valid for sending")
	}
	v, err := save(db, draft)
	if err != nil {
		t.Fatal(err)
	}
	saved := v.(item)
	for _, bad := range []string{"a@example.com----fake----fake----fake", "a@example.com\tb@example.com", "a@example.com,b@example.com", "x\ny", strings.Repeat("t", 255)} {
		draft.Recipient = bad
		if _, err = save(db, draft); err == nil || strings.Contains(err.Error(), bad) {
			t.Fatal("invalid address accepted or logged")
		}
	}
	if _, err = save(db, item{Kind: "template", Format: "HTML", Body: "<p><br></p>", Label: "empty"}); err == nil {
		t.Fatal("empty template")
	}
	if _, err = save(db, item{Kind: "draft", Body: strings.Repeat("x", maxBodyBytes+1)}); err == nil {
		t.Fatal("overlong body")
	}
	fail := errors.New("mock write error")
	for _, m := range []item{saved, {Kind: "draft"}} {
		m.Body = "changed before failure"
		_, err = saveWith(db, m, func(tx *sql.Tx, i item) error {
			if i.ID <= 0 {
				t.Fatal("missing draft id")
			}
			if _, err := tx.Exec("INSERT INTO settings (id,client) VALUES(2,'rollback')"); err != nil {
				t.Fatal(err)
			}
			return fail
		})
		if !errors.Is(err, fail) {
			t.Fatal("did not propagate saveWith failure")
		}
		if got := listedV3(t, db, "draft"); len(got) != 1 || got[0] != saved {
			t.Fatal("draft version not rolled back")
		}
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM settings WHERE id=2").Scan(&count); err != nil || count != 0 {
		t.Fatal("extra payload not rolled back", err)
	}
	// Exactly one of two saves is allowed to advance a given revision.
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { _, e := save(db, saved); results <- e })
	}
	wg.Wait()
	e1, e2 := <-results, <-results
	if (e1 == nil) == (e2 == nil) {
		t.Fatal("lost update", e1, e2)
	}
	if nextRevision("2099-01-01T00:00:00.000000000Z") != "2099-01-01T00:00:00.000000001Z" {
		t.Fatal("non-monotone revision")
	}
}

func TestV3ManageAccounts(t *testing.T) {
	db := testStoreV3(t)
	if _, err := addAddresses(db, action{Text: "one@example.com\ntwo@example.com\nuser_1@example.com\nuserA1@example.com", Item: item{Label: "工作"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := addAddresses(db, action{Text: "ungrouped@example.com"}); err != nil {
		t.Fatal(err)
	}
	if got, err := suggestions(db, "USER_"); err != nil || !slices.Equal(got, []string{"user_1@example.com"}) {
		t.Fatal("prefix search", got, err)
	}
	if got, err := groups(db); err != nil || !slices.Equal(got, []string{"工作"}) {
		t.Fatal("distinct labels", got, err)
	}
	if page := storePage(t, db, action{Item: item{Kind: "account"}, Ungrouped: true}); page["total"] != 1 {
		t.Fatal("ungrouped")
	}
	page := storePage(t, db, action{Item: item{Kind: "account"}, Group: "工作", Query: "user"})
	if page["total"] != 2 || page["counts"].(map[string]int)["account"] != 5 {
		t.Fatal("group and search")
	}
	if escaped := storePage(t, db, action{Item: item{Kind: "account"}, Query: "_"}); escaped["total"] != 1 {
		t.Fatal("search must treat wildcard characters as text")
	}
	list := page["items"].([]item)
	original := list[0]
	if _, err := save(db, item{Kind: "draft", Sender: original.Sender, Body: "separate draft"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO items(kind,sender,updated) VALUES('log',?,?)", original.Sender, timestamp()); err != nil {
		t.Fatal(err)
	}
	op := func(name string, rows []item, value item) error {
		_, err := maintainAccounts(db, name, rows, action{Item: value})
		return err
	}
	checkDefault := func(want string) {
		t.Helper()
		got, err := defaultSender(db)
		if err != nil || got != want {
			t.Fatalf("default %q, want %q (%v)", got, want, err)
		}
		if storePage(t, db, action{Item: item{Kind: "account"}})["defaultSender"] != want {
			t.Fatal("default missing from listing")
		}
	}
	checkDefault("")
	if err := op("default", list[:1], item{}); err != nil {
		t.Fatal(err)
	}
	checkDefault(original.Sender)
	if err := op("default", nil, item{}); err != nil {
		t.Fatal(err)
	}
	checkDefault("")
	if err := op("default", list[:1], item{}); err != nil {
		t.Fatal(err)
	}
	if err := op("editAccount", list[:1], item{Sender: "TWO@example.com"}); err == nil {
		t.Fatal("duplicate account")
	}
	if err := op("editAccount", list[:1], item{Sender: "corrected@example.com", Label: "新组"}); err != nil {
		t.Fatal(err)
	}
	checkDefault("corrected@example.com")
	if listedV3(t, db, "draft")[0].Sender != original.Sender || listedV3(t, db, "log")[0].Sender != original.Sender {
		t.Fatal("historical address modified")
	}
	if err := op("default", list[:1], item{}); err == nil {
		t.Fatal("stale revision accepted")
	}
	if err := op("removeAccounts", []item{list[1], original}, item{}); err == nil {
		t.Fatal("stale delete")
	}
	if len(listedV3(t, db, "account")) != 5 {
		t.Fatal("partial delete")
	}
	updated := listedV3(t, db, "account")
	var corrected item
	for _, row := range updated {
		if row.ID == original.ID {
			corrected = row
		}
	}
	if err := op("regroup", []item{corrected, original}, item{Label: "other"}); err == nil {
		t.Fatal("duplicate id")
	}
	if err := op("regroup", []item{list[1], corrected}, item{Label: "合并"}); err != nil {
		t.Fatal(err)
	}
	merged := storePage(t, db, action{Item: item{Kind: "account"}, Group: "合并"})["items"].([]item)
	if len(merged) != 2 {
		t.Fatal("merged group")
	}
	if err := op("removeAccounts", append(merged, original), item{}); err == nil {
		t.Fatal("duplicate remove")
	}
	checkDefault("corrected@example.com")
	if err := op("removeAccounts", merged, item{}); err != nil {
		t.Fatal(err)
	}
	checkDefault("")
	var count int
	if err := db.QueryRow("SELECT count(*) FROM default_account").Scan(&count); err != nil || count != 0 {
		t.Fatal("default not cascaded")
	}
	if len(listedV3(t, db, "account")) != 3 {
		t.Fatal("wrong remaining count")
	}
	if names, err := groups(db); err != nil || !slices.Equal(names, []string{"工作"}) {
		t.Fatal("removed group must disappear", names, err)
	}
	if err := op("removeAccounts", listedV3(t, db, "draft"), item{}); err == nil {
		t.Fatal("non-account row")
	}
	if err := op("regroup", make([]item, 11), item{}); err == nil {
		t.Fatal("large selection accepted")
	}
}

// Exercise the parent/child relationships used by real compose windows.
// Changing a group must not discard the signature; correcting the address
// must never transfer that identity to a different mailbox.
func TestV3AccountIdentityAndDraftIsolation(t *testing.T) {
	db := testStoreV3(t)
	if err := initPreferences(db); err != nil {
		t.Fatal(err)
	}
	if _, err := addAddresses(db, action{Text: "before@example.com"}); err != nil {
		t.Fatal(err)
	}
	mailbox := listedV3(t, db, "account")[0]
	const sign = "仅用于测试的本地签名"
	if _, err := signature(db, action{Item: mailbox, Text: sign}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := signature(db, action{Item: mailbox, Text: "stale"}, true); err == nil {
		t.Fatal("stale signature update")
	}
	var protected []byte
	if err := db.QueryRow("SELECT signature FROM account_details WHERE account_id=?", mailbox.ID).Scan(&protected); err != nil || len(protected) == 0 || bytes.Contains(protected, []byte(sign)) {
		t.Fatal("signature not protected", err)
	}
	mailbox = listedV3(t, db, "account")[0]
	mailbox.Label = "个人"
	if _, err := relabel(db, mailbox); err != nil {
		t.Fatal(err)
	}
	mailbox = listedV3(t, db, "account")[0]
	if got, err := signature(db, action{Item: mailbox}, false); err != nil || got != sign {
		t.Fatal("regroup reset identity", err)
	}
	file := attachment{Name: "备忘.txt", Content: []byte("only the user can read this note")}
	v, err := storeDraft(db, item{Kind: "draft", Sender: mailbox.Sender, Body: "保存附件"}, []attachment{file})
	if err != nil {
		t.Fatal(err)
	}
	saved := v.(item)
	if _, err := maintainAccounts(db, "editAccount", []item{mailbox}, action{Item: item{Sender: "after@example.com"}}); err != nil {
		t.Fatal(err)
	}
	newAddress := listedV3(t, db, "account")[0]
	if got, err := signature(db, action{Item: newAddress}, false); err != nil || got != "" {
		t.Fatal("signature leaked across addresses", err)
	}
	if _, err := maintainAccounts(db, "removeAccounts", []item{newAddress}, action{}); err != nil {
		t.Fatal(err)
	}
	if draft := listedV3(t, db, "draft"); len(draft) != 1 || draft[0] != saved {
		t.Fatal("mailbox deletion affected draft")
	}
	got, err := draftFiles(db, saved)
	if err != nil || len(got) != 1 || got[0].Name != file.Name || !bytes.Equal(got[0].Content, file.Content) {
		t.Fatal("attachment lost", err)
	}
	if _, err = db.Exec("DELETE FROM items WHERE id=?", saved.ID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err = db.QueryRow("SELECT count(*) FROM draft_files").Scan(&left); err != nil || left != 0 {
		t.Fatal("orphaned attachment", err)
	}
	if counts, e := countsByKind(db); e != nil || counts["account"] != 0 || counts["draft"] != 0 {
		t.Fatal("stale counts", e)
	}
}

// Run with -run '^$' -bench '^BenchmarkV3Mailbox200k$' -benchtime=1x.
// Offline only: the sample includes no real accounts and makes no HTTP calls.
func BenchmarkV3Mailbox200k(b *testing.B) {
	b.StopTimer()
	var src strings.Builder
	for i := range 200000 {
		fmt.Fprintf(&src, "bench%06d@example.com\n", i)
	}
	input := action{Text: src.String(), Item: item{Label: "归档"}}
	var insert, inspect, dedup, list, hints time.Duration
	for range b.N {
		db, err := openStore(filepath.Join(b.TempDir(), "bench.sqlite"))
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		start := time.Now()
		got, err := addAddresses(db, input)
		insert += time.Since(start)
		if err != nil || got.(map[string]any)["added"] != int64(200000) {
			b.Fatal("insert", err)
		}
		start = time.Now()
		got, err = inspectAddresses(db, input.Text)
		inspect += time.Since(start)
		if err != nil || got.(map[string]any)["duplicates"] != 200000 {
			b.Fatal("preview", err)
		}
		start = time.Now()
		got, err = addAddresses(db, input)
		dedup += time.Since(start)
		if err != nil || got.(map[string]any)["duplicates"] != 200000 {
			b.Fatal("dedup", err)
		}
		start = time.Now()
		for range 20 {
			got, err = listing(db, action{Item: item{Kind: "account"}})
			if err != nil || got.(map[string]any)["total"] != 200000 {
				b.Fatal("list", err)
			}
		}
		list += time.Since(start)
		start = time.Now()
		for range 20 {
			got, err := suggestions(db, "bench122")
			if err != nil || len(got) != 10 {
				b.Fatal("autocomplete", err)
			}
		}
		hints += time.Since(start)
		b.StopTimer()
		if err = db.Close(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(insert.Microseconds())/float64(b.N)/1000, "ms/import")
	b.ReportMetric(float64(inspect.Microseconds())/float64(b.N)/1000, "ms/inspect")
	b.ReportMetric(float64(dedup.Microseconds())/float64(b.N)/1000, "ms/dedup")
	b.ReportMetric(float64(list.Microseconds())/float64(b.N*20), "us/list")
	b.ReportMetric(float64(hints.Microseconds())/float64(b.N*20), "us/suggest")
}

func TestV3ConnectionPolicy(t *testing.T) {
	db := testStoreV3(t)
	db.SetMaxIdleConns(0)
	for pragma, want := range map[string]int{"foreign_keys": 1, "secure_delete": 1, "trusted_schema": 0, "temp_store": 2} {
		var got int
		if err := db.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil || got != want {
			t.Fatalf("%s=%d, want %d: %v", pragma, got, want, err)
		}
	}
	t.Setenv("MAILDESK_CLIENT_ID", "00000000-1111-2222-3333-444444444444")
	if id, err := readClientID(db); err != nil || id == "" {
		t.Fatal("missing fallback", err)
	}
	db.Close()
	if _, err := readClientID(db); err == nil {
		t.Fatal("failed lookup must not silently use environment fallback")
	}
}
