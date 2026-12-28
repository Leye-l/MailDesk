//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the real read-only copy and publish boundary, not just initStore.
// Never open the user's working database.
func TestInstallCopyAndPublish(t *testing.T) {
	for _, tc := range []string{"normal", "legacy WAL", "malformed V2", "invalid V3", "empty V3"} {
		t.Run(tc, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "安装 升级 #100% '中文'")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			previous := filepath.Join(dir, "desk.sqlite")
			current := filepath.Join(dir, "desk-v3.sqlite")
			legacyV3Fixture(t, previous, tc == "malformed V2")
			if tc == "legacy WAL" {
				// A committed but not checkpointed draft must appear in the snapshot.
				old, err := sql.Open("sqlite", previous)
				if err != nil {
					t.Fatal(err)
				}
				defer old.Close()
				if _, err = old.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; INSERT INTO items(kind,body,subject,updated) VALUES('draft','commit in WAL','WAL','6')"); err != nil {
					t.Fatal(err)
				}
				if wal, err := os.Stat(previous + "-wal"); err != nil || wal.Size() == 0 {
					t.Fatal("missing test WAL")
				}
			}
			invalid := []byte("this is not a workspace")
			if tc == "empty V3" {
				invalid = nil
			}
			if tc == "invalid V3" || tc == "empty V3" {
				if err := os.WriteFile(current, invalid, 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(p string) []byte {
				t.Helper()
				raw, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				return raw
			}
			initial := sha256.Sum256(read(previous))
			db, err := workingStore(dir)
			if db != nil {
				defer db.Close()
			}
			if sha256.Sum256(read(previous)) != initial {
				t.Fatal("legacy database was modified")
			}
			if matches, e := filepath.Glob(filepath.Join(dir, ".upgrade-*")); e != nil || len(matches) != 0 {
				t.Fatalf("unpublished migration retained: %q, %v", matches, e)
			}
			if tc == "malformed V2" {
				if err == nil {
					t.Fatal("malformed database accepted")
				}
				if _, e := os.Stat(current); !os.IsNotExist(e) {
					t.Fatal("incomplete V3 published")
				}
				return
			}
			if tc == "invalid V3" || tc == "empty V3" {
				if err == nil || !bytes.Equal(read(current), invalid) {
					t.Fatal("silently replaced invalid V3 with a stale V2 copy")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			draft := listedV3(t, db, "draft")
			if tc == "legacy WAL" {
				if len(draft) != 3 || draft[0].Body != "commit in WAL" {
					t.Fatal("WAL content lost")
				}
			} else if len(draft) != 2 {
				t.Fatal("missing V2 draft")
			}
			if draft[len(draft)-1].Body != "V2-private-text-旧稿" {
				t.Fatal("legacy content changed")
			}
			var integrity string
			if err = db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
				t.Fatalf("integrity: %q, %v", integrity, err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			if raw := read(current); bytes.Contains(raw, []byte("V2-private-text")) || bytes.Contains(raw, []byte("commit in WAL")) {
				t.Fatal("plaintext retained")
			}
		})
	}
}

func TestInstallSnapshotFailure(t *testing.T) {
	dir := t.TempDir()
	db, err := workingStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// A file in place of the backup directory simulates unavailable storage.
	if err = os.WriteFile(filepath.Join(dir, "backups"), []byte("reserved"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot(t.Context(), db, dir); err == nil {
		t.Fatal("reported success without a backup")
	}
	if _, err = readPreferences(db); err != nil {
		t.Fatal("working store unusable after snapshot failure", err)
	}
	target := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = snapshot(ctx, db, target); err == nil {
		t.Fatal("canceled backup returned success")
	}
	if files, e := os.ReadDir(filepath.Join(target, "backups")); len(files) != 0 || (e != nil && !os.IsNotExist(e)) {
		t.Fatalf("canceled operation left a backup or temp file: %v, %v", files, e)
	}
}
