package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Moving an entire group is a separate, two-step operation. The fingerprint
// covers the member identities and revisions plus the destination count, so
// a stale confirmation cannot move a different set, even of the same size.
func changeGroup(db *sql.DB, a action, apply bool) (any, error) {
	source, target := strings.TrimSpace(a.Group), strings.TrimSpace(a.Item.Label)
	if source == "" || source == target || !validLabel(source) || !validLabel(target) {
		return nil, errors.New("请选择一个已有分组，并填写不同的新名称或留空取消分组")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var existing int
	if err = tx.QueryRow("SELECT count(*) FROM items WHERE kind='account' AND label=?", target).Scan(&existing); err != nil {
		return nil, err
	}
	rows, err := tx.Query("SELECT id,updated FROM items INDEXED BY account_labels WHERE kind='account' AND label=? ORDER BY updated DESC,id DESC", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fingerprint := sha256.New()
	fmt.Fprintf(fingerprint, "%q/%q/%d\n", source, target, existing)
	count := 0
	latest := ""
	for rows.Next() {
		var id int64
		var updated string
		if err := rows.Scan(&id, &updated); err != nil {
			return nil, err
		}
		if count == 0 {
			latest = updated
		}
		count++
		fmt.Fprintf(fingerprint, "%d/%q\n", id, updated)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, errors.New("原分组已不存在，请刷新邮箱列表")
	}
	revision := fmt.Sprintf("%x", fingerprint.Sum(nil))
	if !apply {
		return map[string]any{"count": count, "existing": existing, "revision": revision}, nil
	}
	if a.Item.Updated != revision {
		return nil, errors.New("分组成员或目标分组已变更，请返回上一步重新检查")
	}
	result, err := tx.Exec("UPDATE items SET label=?,updated=? WHERE kind='account' AND label=?", target, nextRevision(latest), source)
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != int64(count) {
		return nil, errors.New("分组成员已变更，本次操作已撤销")
	}
	return map[string]any{"count": count, "group": target}, tx.Commit()
}
