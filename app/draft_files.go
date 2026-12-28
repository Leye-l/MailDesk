package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// A one-time AES-GCM key keeps the DPAPI payload small. The key is wrapped
// under this Windows user and draft revision, never persisted in plaintext.
func fileContext(i item) string { return fmt.Sprintf("MailDesk/v3/files/%d/%s", i.ID, i.Updated) }
func fileBox(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}
func storeDraft(db *sql.DB, i item, files []attachment) (any, error) {
	if i.Kind != "draft" {
		return nil, errors.New("请保存为草稿")
	}
	return saveRequest(db, i, files, "")
}

func draftWriter(files []attachment) func(*sql.Tx, item) error {
	return func(tx *sql.Tx, saved item) error {
		if len(files) == 0 {
			_, err := tx.Exec("DELETE FROM draft_files WHERE draft_id=?", saved.ID)
			return err
		}
		raw, err := json.Marshal(files)
		if err != nil {
			return err
		}
		defer clear(raw)
		key := make([]byte, 32)
		defer clear(key)
		rand.Read(key)
		box, err := fileBox(key)
		if err != nil {
			return err
		}
		wrapped, err := winProtect(key, fileContext(saved), false)
		if err != nil {
			return err
		}
		sealed := box.Seal(nil, nil, raw, []byte(fileContext(saved)))
		_, err = tx.Exec("INSERT OR REPLACE INTO draft_files VALUES(?,?,?,?,?)", saved.ID, saved.Updated, wrapped, sealed, len(files))
		return err
	}
}
func draftFiles(db *sql.DB, i item) ([]attachment, error) {
	var wrapped, ciphertext []byte
	var quantity sql.NullInt64
	var revision sql.NullString
	err := db.QueryRow(`SELECT x.wrapped,x.content,x.quantity,x.revision FROM items d
 LEFT JOIN draft_files x ON d.id=x.draft_id
 WHERE d.kind='draft' AND d.id=? AND d.updated=?`, i.ID, i.Updated).Scan(&wrapped, &ciphertext, &quantity, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("草稿已变更，请刷新后重试")
	}
	if err != nil {
		return nil, err
	}
	if !quantity.Valid {
		return []attachment{}, nil
	}
	if !revision.Valid || revision.String != i.Updated || quantity.Int64 < 1 || quantity.Int64 > 5 {
		return nil, errors.New("附件与草稿版本不一致，请检查备份")
	}
	key, err := winProtect(wrapped, fileContext(i), true)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	box, err := fileBox(key)
	if err != nil {
		return nil, err
	}
	raw, err := box.Open(nil, nil, ciphertext, []byte(fileContext(i)))
	if err != nil {
		return nil, errors.New("附件完整性校验未通过，请恢复备份")
	}
	defer clear(raw)
	var files []attachment
	if json.Unmarshal(raw, &files) != nil || int64(len(files)) != quantity.Int64 {
		return nil, errors.New("附件数据不完整")
	}
	return files, checkFiles(files)
}
