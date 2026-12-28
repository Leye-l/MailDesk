package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQQLevelCacheTTLIsolationKnownZeroAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.sqlite")
	db, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	d := &desk{db: db}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	source, login := "http://127.0.0.1:3000", "99999"
	entries := map[string]qqLevelCacheEntry{
		"10001": {Level: 16, VerifiedAt: now.Add(-time.Minute)},
		"10002": {Level: 0, VerifiedAt: now.Add(-2 * time.Minute)},
		"10003": {Level: 17, VerifiedAt: now.Add(-qqLevelCacheTTL)},
	}
	if err = d.qqLevelCacheStore(ctx, source, login, entries, now); err != nil {
		t.Fatal(err)
	}
	got, err := d.qqLevelCacheLoad(ctx, source, login, []string{"10001", "10002", "10003", "10004"}, now)
	if err != nil || len(got) != 2 || got["10001"].Level != 16 || got["10002"].Level != 0 {
		t.Fatal("known zero, TTL boundary and misses must be distinct", got, err)
	}
	for _, other := range []struct{ source, login string }{{"http://127.0.0.1:3001", login}, {source, "99998"}} {
		otherCache, err := d.qqLevelCacheLoad(ctx, other.source, other.login, []string{"10001"}, now)
		if err != nil || len(otherCache) != 0 {
			t.Fatal("source and login cache isolation failed", err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d.db = db
	got, err = d.qqLevelCacheLoad(ctx, source, login, []string{"10001", "10002"}, now.Add(time.Second))
	if err != nil || len(got) != 2 {
		t.Fatal("known cached levels must survive a process/store reopen", err)
	}
	got, err = d.qqLevelCacheLoad(ctx, source, login, []string{"10001", "10002"}, now.Add(qqLevelCacheTTL))
	if err != nil || len(got) != 0 {
		t.Fatal("expired levels must not silently remain current", err)
	}
}

func TestQQLevelCacheRejectsBadDataAndDoesNotRegressTimestamps(t *testing.T) {
	d := &desk{db: customerTestStore(t)}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	source, login := "http://127.0.0.1:3000", "99999"
	put := func(level int, at time.Time) error {
		return d.qqLevelCacheStore(ctx, source, login, map[string]qqLevelCacheEntry{"10001": {Level: level, VerifiedAt: at}}, now)
	}
	if err := put(17, now); err != nil {
		t.Fatal(err)
	}
	if err := put(15, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := d.qqLevelCacheLoad(ctx, source, login, []string{"10001"}, now)
	if err != nil || got["10001"].Level != 17 || !got["10001"].VerifiedAt.Equal(now) {
		t.Fatal("a late older result must not overwrite newer verified data", err)
	}
	for _, input := range []struct {
		level int
		at    time.Time
	}{{-1, now}, {1000, now}, {16, now.Add(time.Second)}, {16, time.Time{}}} {
		if err = put(input.level, input.at); err == nil {
			t.Fatal("invalid cache entry accepted")
		}
	}
	for _, bad := range []string{"http://example.org", "http://127.0.0.1:3000?token=SECRET", "http://user:pass@127.0.0.1:3000"} {
		if _, err = d.qqLevelCacheLoad(ctx, bad, login, []string{"10001"}, now); err == nil {
			t.Fatal("noncanonical or credential-bearing source accepted")
		}
	}
	key, _ := qqLevelCacheSource(source)
	var storedSource string
	if err = d.db.QueryRow("SELECT source FROM qq_level_cache LIMIT 1").Scan(&storedSource); err != nil || storedSource != key || strings.Contains(storedSource, "http") {
		t.Fatal("source fingerprint should not contain a token or address", err)
	}
	if err = d.qqLevelCacheForget(ctx, source, login, []string{"10001"}); err != nil {
		t.Fatal(err)
	}
	got, err = d.qqLevelCacheLoad(ctx, source, login, []string{"10001"}, now)
	if err != nil || len(got) != 0 {
		t.Fatal("force recheck should discard previous known data for selected scope only", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = d.qqLevelCacheLoad(cancelled, source, login, []string{"10001"}, now); err == nil {
		t.Fatal("cancelled cache read should stop")
	}
}
