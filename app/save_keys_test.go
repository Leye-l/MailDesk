//go:build windows

package main

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

const (
	createKey = "f52563a4-e0f1-4156-80cd-06aba14c5bd6"
	editKey   = "9a7fce17-1bbf-4efb-890a-9ea88af46d5c"
)

func keyStore(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = initSaveKeys(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func keyedSave(t *testing.T, db *sql.DB, original item, files []attachment, key string) item {
	t.Helper()
	v, err := saveRequest(db, original, files, key)
	if err != nil {
		t.Fatal(err)
	}
	return v.(item)
}

func TestSaveKeyHTTPRetry(t *testing.T) {
	d := testDesk(t)
	const host = "127.0.0.1:23456"
	router := d.router(host)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://"+host+"/api/save", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Maildesk", "3")
		req.Header.Set("Origin", "http://"+host)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	const snapshot = `{"Item":{"Kind":"draft","Body":"hello"},"SaveKey":"` + createKey + `","Files":[{"Name":"file.txt","Content":"YWJj"}]}`
	first := post(snapshot)
	retry := post(snapshot)
	if first.Code != 200 || retry.Code != 200 || first.Body.String() != retry.Body.String() {
		t.Fatal("retry changed response", first.Code, retry.Code)
	}
	bad := post(strings.Replace(snapshot, "hello", "other", 1))
	if bad.Code != 400 || !strings.Contains(bad.Body.String(), "已更改或删除") {
		t.Fatal("missing user-facing conflict", bad.Code)
	}
	drafts := listedV3(t, d.db, "draft")
	if len(drafts) != 1 || drafts[0].Body != "hello" {
		t.Fatal("unexpected draft after HTTP retry")
	}
	if files, err := draftFiles(d.db, drafts[0]); err != nil || len(files) != 1 || string(files[0].Content) != "abc" {
		t.Fatal("missing HTTP attachment", err)
	}
}

func TestSaveKeyConcurrentRetryAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "retry.sqlite")
	db := keyStore(t, path)
	msg := item{Kind: "draft", Sender: " writer@example.org ", Format: "HTML", Body: `<p class="note">private-draft-marker</p>`}
	files := []attachment{{"private-name-marker.txt", []byte("private-attachment-marker")}}
	var wg sync.WaitGroup
	replies := make([]item, 12)
	start := make(chan struct{})
	for n := range replies {
		wg.Go(func() {
			<-start
			v, err := saveRequest(db, msg, files, createKey)
			if err != nil {
				t.Error(err)
				return
			}
			replies[n] = v.(item)
		})
	}
	close(start)
	wg.Wait()
	saved := replies[0]
	if saved.ID <= 0 || saved.Updated == "" || saved.Body != "<p>private-draft-marker</p>" || saved.Sender != "writer@example.org" {
		t.Fatal("invalid normalized response")
	}
	for _, response := range replies {
		if response != saved {
			t.Fatal("retry changed ID or revision")
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range [][]byte{[]byte(createKey), []byte("private-draft-marker"), []byte(files[0].Name), files[0].Content} {
		if bytes.Contains(raw, part) {
			t.Fatal("plaintext in retry metadata")
		}
	}
	db = keyStore(t, path)
	changes := func() int {
		var count int
		if err := db.QueryRow("SELECT total_changes()").Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	before := changes()
	if got := keyedSave(t, db, msg, files, strings.ToUpper(createKey)); got != saved || changes() != before {
		t.Fatal("replay rewrote the draft or its attachments")
	}
	changedBody := msg
	changedBody.Body = "<p>different</p>"
	for _, tc := range []struct {
		i item
		f []attachment
	}{
		{changedBody, files}, {msg, nil},
		{msg, []attachment{{"different.txt", files[0].Content}}},
		{msg, []attachment{{files[0].Name, []byte("different")}}},
		{item{Kind: "template", Label: "name", Body: msg.Body}, nil},
	} {
		if _, err := saveRequest(db, tc.i, tc.f, createKey); !errors.Is(err, errSaveConflict) {
			t.Fatal("accepted different snapshot under the same key", err)
		}
	}
	if got := listedV3(t, db, "draft"); len(got) != 1 || got[0] != saved {
		t.Fatal("unexpected persisted drafts")
	}
	if got, err := draftFiles(db, saved); err != nil || !reflect.DeepEqual(got, files) {
		t.Fatal("original attachments changed", err)
	}
}

func TestSaveKeyEditAndDelete(t *testing.T) {
	for _, kind := range []string{"template", "draft"} {
		t.Run(kind, func(t *testing.T) {
			db := keyStore(t, filepath.Join(t.TempDir(), "edit.sqlite"))
			original := item{Kind: kind, Label: "样例", Body: "first"}
			edited := keyedSave(t, db, original, nil, createKey)
			edited.Body = "second"
			current := keyedSave(t, db, edited, nil, editKey)
			if got := keyedSave(t, db, edited, []attachment{}, editKey); got != current || current.ID != edited.ID || current.Updated == edited.Updated {
				t.Fatal("edit replay changed the saved revision")
			}
			if _, err := saveRequest(db, original, nil, createKey); !errors.Is(err, errSaveConflict) {
				t.Fatal("first save recreated a changed item", err)
			}
			current.Body = "third"
			latest := keyedSave(t, db, current, nil, "")
			if _, err := saveRequest(db, edited, nil, editKey); !errors.Is(err, errSaveConflict) {
				t.Fatal("replay after legacy edit", err)
			}
			if got := listedV3(t, db, kind); len(got) != 1 || got[0] != latest {
				t.Fatal("newer version overwritten")
			}
			if _, err := db.Exec("DELETE FROM items WHERE id=?", latest.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := saveRequest(db, original, nil, createKey); !errors.Is(err, errSaveConflict) {
				t.Fatal("deleted item recreated", err)
			}
			if _, err := saveRequest(db, edited, nil, editKey); !errors.Is(err, errSaveConflict) {
				t.Fatal("deleted edit recreated", err)
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM save_keys").Scan(&count); err != nil || count != 0 || len(listedV3(t, db, kind)) != 0 {
				t.Fatal("orphaned receipt or item", err)
			}
		})
	}
}

func TestSaveKeyTransactionAndBound(t *testing.T) {
	db := keyStore(t, filepath.Join(t.TempDir(), "atomic.sqlite"))
	msg := item{Kind: "draft", Body: "first"}
	files := []attachment{{"test.txt", []byte("first")}}
	if _, err := saveRequest(db, msg, files, "bad key"); err == nil {
		t.Fatal("malformed key accepted")
	}
	if _, err := saveRequest(db, item{Kind: "template", Label: "name", Body: "first"}, files, createKey); err == nil {
		t.Fatal("template attachments accepted")
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_save BEFORE INSERT ON recent_creates
		BEGIN SELECT RAISE(ABORT,'simulated save failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := saveRequest(db, msg, files, createKey); err == nil {
		t.Fatal("receipt failure ignored")
	}
	var count int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM save_keys)+(SELECT count(*) FROM items)
		+(SELECT count(*) FROM draft_files)+(SELECT count(*) FROM recent_creates)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial save after rollback", err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_save"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?)
		INSERT INTO recent_creates(key_hash) SELECT randomblob(32) FROM n`, recentCreates); err != nil {
		t.Fatal(err)
	}
	saved := keyedSave(t, db, msg, files, createKey)
	if err := db.QueryRow("SELECT count(*) FROM recent_creates").Scan(&count); err != nil || count != recentCreates {
		t.Fatal("unbounded creation history", err)
	}
	if _, err := db.Exec("DELETE FROM items WHERE id=?", saved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := saveRequest(db, msg, files, createKey); !errors.Is(err, errSaveConflict) {
		t.Fatal("newest tombstone lost", err)
	}
}
