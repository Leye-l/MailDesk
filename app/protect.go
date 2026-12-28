package main

import (
	"database/sql"
	"errors"
	"fmt"
	"unicode/utf8"
)

const (
	maxBodyBytes = 65536
	// Some Windows profiles have additional key recovery metadata.
	maxSealedBody = maxBodyBytes + 32*1024
	profileTag    = "MailDesk/v3/profile"
	profileCheck  = "MailDesk local storage v3"
)

func bodyContext(i item) string {
	return fmt.Sprintf("MailDesk/v3/%s/%d/%s", i.Kind, i.ID, i.Format)
}

func sealBody(i item) ([]byte, error) {
	// Keep an explicit version byte so an empty draft never uses a zero-length
	// DATA_BLOB. Windows authenticates the row, kind and content type as well.
	if len(i.Body) > maxBodyBytes || !utf8.ValidString(i.Body) {
		return nil, errors.New("正文过长或不是有效 UTF-8")
	}
	data := make([]byte, 1+len(i.Body))
	defer clear(data)
	data[0] = 1
	copy(data[1:], i.Body)
	return winProtect(data, bodyContext(i), false)
}

func readBody(i item, blob []byte) (string, error) {
	plain, err := winProtect(blob, bodyContext(i), true)
	if err != nil {
		return "", err
	}
	defer clear(plain)
	if len(plain) < 1 || plain[0] != 1 || len(plain) > 1+maxBodyBytes || !utf8.Valid(plain[1:]) {
		return "", errors.New("本地正文版本或格式错误")
	}
	return string(plain[1:]), nil
}

func checkProfile(tx *sql.Tx) error {
	var marker []byte
	if err := tx.QueryRow("SELECT marker FROM protection WHERE id=1").Scan(&marker); err != nil {
		return fmt.Errorf("数据库缺少用户保护标记：%w", err)
	}
	data, err := winProtect(marker, profileTag, true)
	if err != nil {
		return err
	}
	defer clear(data)
	if string(data) != profileCheck {
		return errors.New("用户保护标记不匹配")
	}
	return nil
}

// V2 files were not versioned. Upgrade a private copy only. SQLite covers
// schema changes, every body write and the profile marker in one transaction.
// Read each new blob back through SQL and DPAPI before committing anything.
func migrateBodies(tx *sql.Tx) error {
	if _, err := tx.Exec(`
 ALTER TABLE items ADD COLUMN format TEXT NOT NULL DEFAULT 'Text';
 CREATE TABLE protection(id INTEGER PRIMARY KEY CHECK(id=1),marker BLOB NOT NULL);
 DROP INDEX IF EXISTS recency;
 CREATE INDEX recency ON items(kind,updated DESC,id DESC);
 CREATE INDEX account_labels ON items(label,updated DESC,id DESC) WHERE kind='account';
 `); err != nil {
		return err
	}
	marker, err := winProtect([]byte(profileCheck), profileTag, false)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO protection(id,marker) VALUES(1,?)", marker); err != nil {
		return err
	}
	if err = checkProfile(tx); err != nil {
		return err
	}

	var last int64
	for {
		var i item
		var storageType string
		// Traverse rowids once. The recency index would otherwise cause a
		// fresh sort of the remaining drafts for every migrated row.
		err = tx.QueryRow(`SELECT id,kind,body,typeof(body) FROM items NOT INDEXED
			WHERE id>? AND kind IN ('draft','template') ORDER BY id LIMIT 1`, last).Scan(&i.ID, &i.Kind, &i.Body, &storageType)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if storageType != "text" {
			return errors.New("旧版正文类型异常，已取消迁移")
		}
		i.Format = "Text"
		sealed, err := sealBody(i)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE items SET body=? WHERE id=?", sealed, i.ID); err != nil {
			return err
		}
		var stored []byte
		if err = tx.QueryRow("SELECT body FROM items WHERE id=?", i.ID).Scan(&stored); err != nil {
			return err
		}
		plain, err := readBody(i, stored)
		if err != nil {
			return err
		}
		if plain != i.Body {
			return errors.New("新旧正文校验不一致，已取消迁移")
		}
		last = i.ID
	}
	var missed int
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE kind IN ('draft','template') AND (id<=0 OR typeof(body)<>'blob'))").Scan(&missed); err != nil {
		return err
	}
	if missed != 0 {
		return errors.New("旧版正文未完整迁移")
	}
	_, err = tx.Exec("PRAGMA user_version=3")
	return err
}
