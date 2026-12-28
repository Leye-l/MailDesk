package main

import (
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Keep these regressions offline and independent of the desktop user profile.
func redactedImportDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE items(kind TEXT, sender TEXT COLLATE NOCASE, label TEXT, updated TEXT);
		CREATE UNIQUE INDEX addresses ON items(sender) WHERE kind='account';
		INSERT INTO items(kind,sender) VALUES('account','existing@example.org')`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRedactedImportStableOrder(t *testing.T) {
	const batch = "alice@example.org\nbob@example.org----***----***----***\ninvalid|***|***|***\n"
	input := "\ufeffAlice@example.org|***|***|***\r\n\r\n" + strings.Repeat(batch, 1000)
	for _, workers := range []int{1, 2, 8, 32} {
		r, err := importAddresses(strings.NewReader(input), workers)
		if err != nil || r.Duplicates != 1999 || r.Invalid != 1000 ||
			!slices.Equal(r.Addresses, []string{"Alice@example.org", "bob@example.org"}) {
			t.Fatalf("unexpected mixed-list result with %d workers: %s", workers, r.summary())
		}
	}
}

func TestRedactedImportPreviewAndWrite(t *testing.T) {
	db := redactedImportDB(t)
	text := strings.Join([]string{
		"", "EXISTING@example.org|***|***|***", "bad", "one@example.org----***----***----***",
		"ONE@example.org", "not-an-address|***|***|***", "", "two@example.org", "bad----***----***----***",
		"|***|***|***", "bad", "bad", "bad",
	}, "\r\n")
	preview, err := inspectAddresses(db, text)
	want := map[string]any{"new": 2, "duplicates": 2, "invalid": 7, "lines": []int{3, 6, 9, 10, 11, 12}}
	if err != nil || !reflect.DeepEqual(preview, want) {
		t.Fatal("preview counts, physical line numbers or six-line cap changed")
	}
	result, err := addAddresses(db, action{Text: text})
	if err != nil {
		t.Fatal("mixed-list insert failed")
	}
	got := result.(map[string]any)
	if got["added"] != int64(2) || got["duplicates"] != 2 || got["invalid"] != 7 {
		t.Fatal("insert counts disagree with preview")
	}
	var senders string
	if err = db.QueryRow("SELECT group_concat(sender, ',') FROM (SELECT sender FROM items ORDER BY rowid)").Scan(&senders); err != nil ||
		senders != "existing@example.org,one@example.org,two@example.org" {
		t.Fatal("storage must contain just the original and two bare addresses")
	}
}

func TestRedactedImportRejectsWholeBatch(t *testing.T) {
	db := redactedImportDB(t)
	for i, suffix := range []string{
		"|other|***|***", "|***|other|***", "|***|***|other", "----***----other----***",
		"|***|***", "----***----***----***----***", "|***----***|***", "|***|***|****",
		"|***|***|*** ", "----***----***----***\t", ",***,***,***", ";***;***;***",
		"\t***\t***\t***", "|other|***|***|***", "----other|***|***|***", "\t|***|***|***",
		"|***|***|***----***----***----***", "|***|***|***\x00", "|***|***|***\u200b",
	} {
		text := "before@example.org\n\nmarker@example.org" + suffix + "\nafter@example.org"
		for _, check := range []func() (any, error){
			func() (any, error) { return inspectAddresses(db, text) },
			func() (any, error) { return addAddresses(db, action{Text: text}) },
		} {
			result, err := check()
			if err == nil || result != nil || !strings.Contains(err.Error(), "第 3 行") ||
				strings.Contains(err.Error(), "@") || strings.Contains(err.Error(), "other") {
				t.Fatalf("case %d: expected only a line-numbered format error", i)
			}
		}
		var total int
		if err := db.QueryRow("SELECT count(*) FROM items").Scan(&total); err != nil || total != 1 {
			t.Fatalf("case %d: rejected batch changed storage", i)
		}
	}
}

func TestRedactedImportLimits(t *testing.T) {
	maxAddress := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	const suffix = "----***----***----***"
	r, err := importAddresses(strings.NewReader(maxAddress+suffix), 2)
	if err != nil || len(maxAddress) != 254 || !slices.Equal(r.Addresses, []string{maxAddress}) {
		t.Fatal("redaction suffix must not count towards address byte limit")
	}
	for i, excess := range []string{
		maxAddress + "d" + suffix,
		strings.Repeat("x", 5000) + suffix,
		strings.Repeat("a@example.org|***|***|***\n", maxRows),
	} {
		r, err := importAddresses(strings.NewReader("first@example.org\n"+excess), 8)
		if err == nil || len(r.Addresses) != 0 || strings.Contains(err.Error(), "@") {
			t.Fatalf("case %d: limits must reject the entire batch", i)
		}
		if i < 2 && !strings.Contains(err.Error(), "第 2 行") {
			t.Fatalf("case %d: long-line error did not identify the physical line", i)
		}
	}
}
