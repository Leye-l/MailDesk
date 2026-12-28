package main

import (
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// Preview never changes storage. Report bad line numbers, not arbitrary line
// contents. The final INSERT rechecks duplicates in its own transaction.
func inspectAddresses(db *sql.DB, text string) (any, error) {
	if len(text) > 32<<20 || !utf8.ValidString(text) {
		return nil, errors.New("请使用不超过 32 MiB 的 UTF-8 文本")
	}
	r, err := importAddresses(strings.NewReader(text), 8)
	if err != nil {
		return nil, err
	}
	existing := 0
	if len(r.Addresses) > 0 {
		tx, e := db.Begin()
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		for j := 0; j < len(r.Addresses); j += 400 {
			end := min(j+400, len(r.Addresses))
			args := make([]any, end-j)
			for k, v := range r.Addresses[j:end] {
				args[k] = v
			}
			query := "SELECT count(*) FROM items INDEXED BY addresses WHERE kind='account' AND sender IN (?" + strings.Repeat(",?", len(args)-1) + ")"
			var n int
			if err = tx.QueryRow(query, args...).Scan(&n); err != nil {
				return nil, err
			}
			existing += n
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
	}
	return map[string]any{"new": len(r.Addresses) - existing, "duplicates": r.Duplicates + existing, "invalid": r.Invalid, "lines": r.invalidLines}, nil
}
