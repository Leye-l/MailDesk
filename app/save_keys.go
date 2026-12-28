package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

const recentCreates = 4096

var errSaveConflict = errors.New("保存内容已更改或删除，请重新打开或另存为新副本")

// Keep only the last acknowledgment per live item. A create has no prior
// revision for the usual compare-and-swap check, so remember a bounded set
// of recent creation keys even after an edit, deletion or accepted send.
func initSaveKeys(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS save_keys(
		item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
		key_hash BLOB NOT NULL UNIQUE, request_hash BLOB NOT NULL, revision TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS recent_creates(
		seq INTEGER PRIMARY KEY, key_hash BLOB NOT NULL UNIQUE);`)
	if err != nil {
		return err
	}
	return initTemplateEditConfigs(db)
}

type saveReceipt struct {
	key     [sha256.Size]byte
	request []byte
	create  bool
}

func saveRequest(db *sql.DB, i item, files []attachment, key string) (any, error) {
	return saveRequestWithTemplateConfig(db, i, files, key, nil)
}

func saveRequestWithTemplateConfig(db *sql.DB, i item, files []attachment, key string, config *templateEditConfig) (any, error) {
	var extra func(*sql.Tx, item) error
	if config != nil {
		validated, err := validateTemplateEditConfig(i, config)
		if err != nil {
			return nil, err
		}
		config = validated
		extra = templateEditConfigWriter(config)
	}
	if i.Kind == "draft" {
		if err := checkFiles(files); err != nil {
			return nil, err
		}
		extra = draftWriter(files)
	} else if len(files) > 0 {
		return nil, errors.New("模板只保存主题和正文")
	}
	if key == "" {
		return saveWith(db, i, extra)
	}
	if !clientID.MatchString(key) {
		return nil, errors.New("保存请求标识格式不正确")
	}
	key = strings.ToLower(key)
	// Fingerprint the submitted snapshot, including the original ID, revision,
	// names and bytes. Neither the UUID nor the snapshot is stored verbatim.
	h := sha256.New()
	h.Write([]byte(key))
	enc := json.NewEncoder(h)
	if err := enc.Encode(i); err != nil {
		return nil, err
	}
	if len(files) != 0 {
		if err := enc.Encode(files); err != nil {
			return nil, err
		}
	}
	if config != nil {
		if err := enc.Encode(config); err != nil {
			return nil, err
		}
	}
	return saveChecked(db, i, extra, &saveReceipt{
		key: sha256.Sum256([]byte(key)), request: h.Sum(nil), create: i.ID == 0,
	})
}

func (r *saveReceipt) replay(tx *sql.Tx, i item) (item, bool, error) {
	var hash []byte
	var current string
	err := tx.QueryRow(`SELECT k.item_id,k.revision,k.request_hash,d.updated
		FROM save_keys k JOIN items d ON d.id=k.item_id WHERE k.key_hash=?`,
		r.key[:]).Scan(&i.ID, &i.Updated, &hash, &current)
	if errors.Is(err, sql.ErrNoRows) {
		var retired bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM recent_creates WHERE key_hash=?)", r.key[:]).Scan(&retired); err != nil {
			return item{}, false, err
		}
		if retired {
			return item{}, false, errSaveConflict
		}
		return item{}, false, nil
	}
	if err != nil {
		return item{}, false, err
	}
	if current != i.Updated || !bytes.Equal(hash, r.request) {
		return item{}, false, errSaveConflict
	}
	return i, true, nil
}

func (r *saveReceipt) record(tx *sql.Tx, saved item) error {
	_, err := tx.Exec(`INSERT INTO save_keys(item_id,key_hash,request_hash,revision) VALUES(?,?,?,?)
		ON CONFLICT(item_id) DO UPDATE SET key_hash=excluded.key_hash,
		request_hash=excluded.request_hash,revision=excluded.revision`,
		saved.ID, r.key[:], r.request, saved.Updated)
	if err != nil || !r.create {
		return err
	}
	if _, err = tx.Exec("INSERT INTO recent_creates(key_hash) VALUES(?)", r.key[:]); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM recent_creates WHERE seq<=(SELECT max(seq) FROM recent_creates)-?", recentCreates)
	return err
}
