package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"
)

const qqLevelCacheTTL = 20 * time.Minute
const maxQQLevelCacheEntries = 50000

type qqLevelCacheEntry struct {
	Level      int
	VerifiedAt time.Time
}

// Store only the minimum non-credential profile metadata, never a token,
// nickname, group roster, or connection identifier. Reconnecting with the same
// source and login can reuse a known level until its explicit timestamp expires.
func initQQLevelCache(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS qq_level_cache(
 source TEXT NOT NULL,login_qq TEXT NOT NULL,qq TEXT NOT NULL,
 level INTEGER NOT NULL CHECK(level BETWEEN 0 AND 999),
 verified_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,
 PRIMARY KEY(source,login_qq,qq));
 CREATE INDEX IF NOT EXISTS qq_level_cache_expiry ON qq_level_cache(expires_at);`)
	return err
}

func qqLevelCacheSource(source string) (string, error) {
	normalized, err := normalizeQQRosterEndpoint(source)
	if err != nil {
		return "", errors.New("等级缓存来源地址不适用")
	}
	hash := sha256.Sum256([]byte("onebot.qq-level.v1\n" + normalized))
	return hex.EncodeToString(hash[:]), nil
}

func (d *desk) qqLevelCacheLoad(ctx context.Context, source, login string, ids []string, now time.Time) (map[string]qqLevelCacheEntry, error) {
	result := map[string]qqLevelCacheEntry{}
	key, err := qqLevelCacheSource(source)
	if err != nil || !validQQRosterID(login) || len(ids) > maxQQRosterLevelAccounts {
		return nil, errors.New("等级缓存查询范围不正确")
	}
	if d.db == nil {
		return result, errors.New("当前工作区不支持等级缓存")
	}
	if err = initQQLevelCache(d.db); err != nil {
		return nil, errors.New("等级缓存初始化失败")
	}
	for start := 0; start < len(ids); start += 200 {
		batch := ids[start:min(start+200, len(ids))]
		args := []any{key, login, now.UnixMilli(), now.UnixMilli()}
		for _, id := range batch {
			if !validQQRosterID(id) {
				return nil, errors.New("等级缓存 QQ 标识不正确")
			}
			args = append(args, id)
		}
		rows, err := d.db.QueryContext(ctx, `SELECT qq,level,verified_at FROM qq_level_cache
 WHERE source=? AND login_qq=? AND expires_at>? AND verified_at<=? AND qq IN (`+strings.TrimRight(strings.Repeat("?,", len(batch)), ",")+`)`, args...)
		if err != nil {
			return nil, errors.New("等级缓存读取失败")
		}
		for rows.Next() {
			var id string
			var level int
			var verified int64
			if err = rows.Scan(&id, &level, &verified); err != nil {
				rows.Close()
				return nil, errors.New("等级缓存记录格式异常")
			}
			at := time.UnixMilli(verified).UTC()
			if level >= 0 && level <= 999 && !at.After(now) && now.Sub(at) < qqLevelCacheTTL {
				result[id] = qqLevelCacheEntry{Level: level, VerifiedAt: at}
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, errors.New("等级缓存读取未完成")
		}
	}
	return result, nil
}

func (d *desk) qqLevelCacheStore(ctx context.Context, source, login string, entries map[string]qqLevelCacheEntry, now time.Time) error {
	key, err := qqLevelCacheSource(source)
	if err != nil || !validQQRosterID(login) || len(entries) > maxQQRosterLevelAccounts {
		return errors.New("等级缓存写入范围不正确")
	}
	if d.db == nil {
		return errors.New("当前工作区不支持等级缓存")
	}
	if err = initQQLevelCache(d.db); err != nil {
		return errors.New("等级缓存初始化失败")
	}
	ids := make([]string, 0, len(entries))
	for id, entry := range entries {
		if !validQQRosterID(id) || entry.Level < 0 || entry.Level > 999 || entry.VerifiedAt.IsZero() || entry.VerifiedAt.After(now) {
			return errors.New("等级缓存写入记录不正确")
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return qqRosterLess(ids[i], ids[j]) })
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("等级缓存暂时不可写")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM qq_level_cache WHERE expires_at<=?", now.UnixMilli()); err != nil {
		return errors.New("等级缓存清理失败")
	}
	for _, id := range ids {
		entry := entries[id]
		if now.Sub(entry.VerifiedAt) >= qqLevelCacheTTL {
			continue
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO qq_level_cache(source,login_qq,qq,level,verified_at,expires_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(source,login_qq,qq) DO UPDATE SET
 level=excluded.level,verified_at=excluded.verified_at,expires_at=excluded.expires_at
 WHERE excluded.verified_at>=qq_level_cache.verified_at`, key, login, id, entry.Level, entry.VerifiedAt.UnixMilli(), entry.VerifiedAt.Add(qqLevelCacheTTL).UnixMilli())
		if err != nil {
			return errors.New("等级缓存保存失败")
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM qq_level_cache WHERE rowid IN
 (SELECT rowid FROM qq_level_cache ORDER BY verified_at DESC,source,login_qq,qq LIMIT -1 OFFSET ?)`, maxQQLevelCacheEntries); err != nil {
		return errors.New("等级缓存容量整理失败")
	}
	if err = tx.Commit(); err != nil {
		return errors.New("等级缓存提交失败")
	}
	return nil
}

func (d *desk) qqLevelCacheForget(ctx context.Context, source, login string, ids []string) error {
	key, err := qqLevelCacheSource(source)
	if err != nil || !validQQRosterID(login) || len(ids) > maxQQRosterLevelAccounts || d.db == nil {
		return errors.New("等级缓存清理范围不正确")
	}
	for _, id := range ids {
		if !validQQRosterID(id) {
			return errors.New("等级缓存 QQ 标识不正确")
		}
	}
	if err = initQQLevelCache(d.db); err != nil {
		return errors.New("等级缓存初始化失败")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("等级缓存暂时不可写")
	}
	defer tx.Rollback()
	for start := 0; start < len(ids); start += 200 {
		batch := ids[start:min(start+200, len(ids))]
		args := []any{key, login}
		for _, id := range batch {
			args = append(args, id)
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM qq_level_cache WHERE source=? AND login_qq=? AND qq IN (`+strings.TrimRight(strings.Repeat("?,", len(batch)), ",")+`)`, args...); err != nil {
			return errors.New("等级缓存清理失败")
		}
	}
	if err = tx.Commit(); err != nil {
		return errors.New("等级缓存清理提交失败")
	}
	return nil
}
