package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A v2 installation may still be open. SQLite reads a consistent snapshot.
// Only publish the new database after the entire DPAPI migration has succeeded.
func workingStore(dir string) (*sql.DB, error) {
	dst := filepath.Join(dir, "desk-v3.sqlite")
	src := filepath.Join(dir, "desk.sqlite")
	if info, err := os.Stat(dst); err == nil {
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, errors.New("现有 V3 数据文件为空或类型错误，请检查备份；未覆盖原文件")
		}
		return completeStore(dst)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".upgrade-*.sqlite")
	if err != nil {
		return nil, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(src); err == nil {
		if err = copyLegacy(src, name); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	db, err := completeStore(name)
	if err != nil {
		return nil, err
	}
	var integrity string
	err = db.QueryRow("PRAGMA quick_check").Scan(&integrity)
	closeErr := db.Close()
	if err != nil || integrity != "ok" || closeErr != nil {
		return nil, errors.New("创建或升级检查未通过，旧版数据库未改动")
	}
	if _, err = os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("升级目标已存在，请重新打开 MailDesk")
	}
	if err = os.Rename(name, dst); err != nil {
		return nil, err
	}
	return completeStore(dst)
}

func copyLegacy(src, name string) error {
	source, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	path := filepath.ToSlash(source)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	prev, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer prev.Close()
	prev.SetMaxOpenConns(1)
	if _, err = prev.Exec("PRAGMA busy_timeout=5000; PRAGMA trusted_schema=OFF;"); err != nil {
		return err
	}
	if _, err = prev.Exec("SELECT kind,body,subject FROM items LIMIT 0"); err != nil {
		return fmt.Errorf("无法读取旧版数据，原文件已保留：%w", err)
	}
	if _, err = prev.Exec("VACUUM INTO ?", name); err != nil {
		return fmt.Errorf("旧版数据库快照失败：%w", err)
	}
	return nil
}
func completeStore(path string) (*sql.DB, error) {
	db, err := openStore(path)
	if err != nil {
		return nil, err
	}
	if err = initPreferences(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type preferences struct {
	Theme       string
	Motion      int
	Autosave    bool
	DefaultLink string `json:",omitempty"`
}

func initPreferences(db *sql.DB) error {
	if err := initCustomers(db); err != nil {
		return err
	}
	if err := initQQLevelCache(db); err != nil {
		return err
	}
	if err := initTasks(db); err != nil {
		return err
	}
	if err := initSessions(db); err != nil {
		return err
	}
	if err := initHistory(db); err != nil {
		return err
	}
	if err := initCustomerDeliveryIndexes(db); err != nil {
		return err
	}
	if err := initSaveKeys(db); err != nil {
		return err
	}
	if err := initInbox(db); err != nil {
		return err
	}
	if err := initExternalAPI(db); err != nil {
		return err
	}
	if err := initCopyLibrary(db); err != nil {
		return err
	}
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS preferences (
 id INTEGER PRIMARY KEY CHECK(id=1), theme TEXT NOT NULL, motion INTEGER NOT NULL, autosave INTEGER NOT NULL);
 INSERT OR IGNORE INTO preferences VALUES(1,'system',75,1);
 CREATE TABLE IF NOT EXISTS template_defaults (
 id INTEGER PRIMARY KEY CHECK(id=1), default_link TEXT NOT NULL DEFAULT '');
 INSERT OR IGNORE INTO template_defaults VALUES(1,'');
 CREATE TABLE IF NOT EXISTS draft_files (
 draft_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
 revision TEXT NOT NULL, wrapped BLOB NOT NULL, content BLOB NOT NULL, quantity INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS account_details(
 account_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
 last_check TEXT NOT NULL DEFAULT '', client TEXT NOT NULL DEFAULT '', signature BLOB);
 CREATE TRIGGER IF NOT EXISTS reset_identity AFTER UPDATE OF sender ON items
 WHEN OLD.kind='account' AND OLD.sender<>NEW.sender
 BEGIN DELETE FROM account_details WHERE account_id=OLD.id; END;`)
	return err
}
func readPreferences(db *sql.DB) (preferences, error) {
	var p preferences
	err := db.QueryRow("SELECT theme,motion,autosave FROM preferences WHERE id=1").Scan(&p.Theme, &p.Motion, &p.Autosave)
	if err != nil {
		return p, err
	}
	err = db.QueryRow("SELECT default_link FROM template_defaults WHERE id=1").Scan(&p.DefaultLink)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	return p, err
}
func writePreferences(db *sql.DB, p preferences) (preferences, error) {
	if (p.Theme != "system" && p.Theme != "light" && p.Theme != "dark") || p.Motion < 0 || p.Motion > 100 {
		return p, errors.New("外观设置无效")
	}
	p.DefaultLink = strings.TrimSpace(p.DefaultLink)
	if p.DefaultLink != "" && !emailHTTPS(p.DefaultLink) {
		return p, errors.New("默认访问链接必须为完整且不含凭据的 HTTPS 网址")
	}
	tx, err := db.Begin()
	if err != nil {
		return p, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE preferences SET theme=?,motion=?,autosave=? WHERE id=1", p.Theme, p.Motion, p.Autosave); err != nil {
		return p, err
	}
	if _, err = tx.Exec("INSERT INTO template_defaults(id,default_link) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET default_link=excluded.default_link", p.DefaultLink); err != nil {
		return p, err
	}
	return p, tx.Commit()
}
func workspace(db *sql.DB) (any, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts, err := countsByKind(tx)
	if err != nil {
		return nil, err
	}
	id, err := readClientID(tx)
	if err != nil {
		return nil, err
	}
	tenant, err := readDirectory(tx)
	if err != nil {
		return nil, err
	}
	sender, err := defaultSender(tx)
	if err != nil {
		return nil, err
	}
	names, err := readGroups(tx)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	p, err := readPreferences(db)
	if err != nil {
		return nil, err
	}
	return map[string]any{"client": id, "tenant": tenant, "counts": counts, "defaultSender": sender, "groups": names, "prefs": p}, nil
}

// Enrich only visible rows. Counts, never attachment contents, belong in list responses.
func visibleRows(db *sql.DB, a action) (any, error) {
	switch a.Item.Kind {
	case "account", "draft", "template", "log":
	default:
		return nil, errors.New("无效的列表")
	}
	raw, err := listing(db, a)
	if err != nil {
		return nil, err
	}
	result := raw.(map[string]any)
	checks := map[int64]string{}
	signatures := map[int64]bool{}
	quantities := map[int64]int{}
	outcomes := map[int64]outcome{}
	for _, i := range result["items"].([]item) {
		switch i.Kind {
		case "log":
			outcomes[i.ID], err = outcomeFor(db, i.ID)
		case "account":
			var s, client string
			var signed bool
			identity := appIdentity(result["client"].(string), result["tenant"].(string))
			err = db.QueryRow("SELECT last_check,client,signature IS NOT NULL FROM account_details WHERE account_id=?", i.ID).Scan(&s, &client, &signed)
			if err == nil && s != "" && client != identity && client != "smtp:smtp" {
				// Imported refresh-token logins keep their own client registration.
				var own bool
				err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE account_id=? AND mode<>'msal'
				 AND (CASE WHEN tenant='common' THEN client ELSE client||':'||tenant END)=?)`, i.ID, client).Scan(&own)
				if err != nil || !own {
					s = ""
				}
			}
			if err == nil && s != "" {
				checks[i.ID] = s
			}
			if err == nil && signed {
				signatures[i.ID] = true
			}
		case "draft":
			var n int
			err = db.QueryRow("SELECT quantity FROM draft_files WHERE draft_id=? AND revision=?", i.ID, i.Updated).Scan(&n)
			if err == nil {
				quantities[i.ID] = n
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	result["checks"] = checks
	result["signatures"] = signatures
	result["outcomes"] = outcomes
	result["fileCounts"] = quantities
	return result, nil
}

// Read the identity revision and its protected signature in one snapshot.
// The composer can then create a missing signature without overwriting an
// edit made while its own dialog was open.
type signatureSnapshot struct {
	Item item   `json:"item"`
	Text string `json:"text"`
}

func signatureInfo(db *sql.DB, sender string) (signatureSnapshot, error) {
	var out signatureSnapshot
	var encrypted []byte
	err := db.QueryRow(`SELECT i.id,i.updated,i.kind,i.sender,x.signature FROM items i
 LEFT JOIN account_details x ON i.id=x.account_id
 WHERE i.kind='account' AND i.sender=?`, sender).Scan(&out.Item.ID, &out.Item.Updated, &out.Item.Kind, &out.Item.Sender, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errors.New("请先选择已添加的发件邮箱")
	}
	if err != nil || len(encrypted) == 0 {
		return out, err
	}
	raw, err := winProtect(encrypted, fmt.Sprintf("MailDesk/signature/%d", out.Item.ID), true)
	if err != nil {
		return out, err
	}
	defer clear(raw)
	out.Text = string(raw)
	return out, nil
}

func signature(db *sql.DB, a action, update bool) (any, error) {
	if !update {
		out, err := signatureInfo(db, a.Item.Sender)
		return out.Text, err
	}
	var id int64
	var revision string
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	err = tx.QueryRow("SELECT id,updated FROM items WHERE kind='account' AND sender=?", a.Item.Sender).Scan(&id, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("请先选择已添加的发件邮箱")
	}
	if err != nil {
		return nil, err
	}
	if a.Item.ID != id || revision != a.Item.Updated {
		return nil, errors.New("邮箱信息已更新，请刷新后编辑签名")
	}
	v := strings.TrimSpace(a.Text)
	if len(v) > 4096 || strings.ContainsRune(v, 0) {
		return nil, errors.New("签名请控制在 4 KiB 以内")
	}
	var encrypted []byte
	if v != "" {
		encrypted, err = winProtect([]byte(v), fmt.Sprintf("MailDesk/signature/%d", id), false)
		if err != nil {
			return nil, err
		}
	}
	_, err = tx.Exec("INSERT INTO account_details(account_id,signature) VALUES(?,?) ON CONFLICT(account_id) DO UPDATE SET signature=excluded.signature", id, encrypted)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec("UPDATE items SET updated=? WHERE id=? AND updated=?", nextRevision(revision), id, revision)
	if err != nil {
		return nil, err
	}
	if err = changed(res); err != nil {
		return nil, err
	}
	return true, tx.Commit()
}

// Save a transactionally consistent local snapshot without accepting paths from the browser.
func snapshot(ctx context.Context, db *sql.DB, dir string) (string, error) {
	dest := filepath.Join(dir, "backups")
	if err := os.MkdirAll(dest, 0700); err != nil {
		return "", err
	}
	out := filepath.Join(dest, "MailDesk-"+time.Now().Format("20060102-150405.000000000")+".sqlite")
	tmp, err := os.CreateTemp(dest, ".snapshot-*")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return "", errors.New("创建备份失败，请检查可用空间")
	}
	verify, err := sql.Open("sqlite", path)
	if err != nil {
		return "", err
	}
	var ok string
	err = verify.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&ok)
	closeErr := verify.Close()
	if err != nil || ok != "ok" || closeErr != nil {
		return "", errors.New("数据库快照检查失败，请不要使用本次备份")
	}
	if err = os.Rename(path, out); err != nil {
		return "", err
	}
	return out, nil
}
