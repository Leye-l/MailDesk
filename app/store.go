package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

type item struct {
	ID                                                             int64
	Kind, Sender, Recipient, Subject, Body, Label, Updated, Format string
}

type action struct {
	Item                       item
	Query, Text, Ticket, Group string
	Tenant, Status             string
	Reviewed                   int64
	ReportedAt                 string
	Ungrouped                  bool
	Page                       int
	Remember, Force            bool
}

func openStore(path string) (*sql.DB, error) {
	// SQLite PRAGMAs are connection-local. Apply them via the driver DSN so
	// replacement connections also cascade draft and default-account deletes.
	const options = "?_pragma=busy_timeout(15000)&_pragma=trusted_schema(0)" +
		"&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-32768)"
	db, err := sql.Open("sqlite", path+options)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = initStore(db); err != nil {
		db.Close()
		return nil, err
	}
	if path != ":memory:" && !strings.Contains(path, "mode=memory") {
		_, _ = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA wal_autocheckpoint=1000; PRAGMA mmap_size=134217728;")
	}
	return db, nil
}

func initStore(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0, 2:
		// A fresh file has no user objects. Never initialize over another
		// application's unversioned database just because its file is SQLite.
		var populated, hasItems bool
		err = tx.QueryRow(`SELECT
			EXISTS(SELECT 1 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'),
			EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='items')`).Scan(&populated, &hasItems)
		if err != nil {
			return err
		}
		if !hasItems && (populated || version != 0) {
			return errors.New("所选数据库不是 MailDesk 工作区，原文件已保留")
		}
		// Keep the original table shape until the atomic V3 migration below.
		_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS items(
			id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,
			sender TEXT COLLATE NOCASE DEFAULT '',recipient TEXT DEFAULT '',
			subject TEXT DEFAULT '',body TEXT DEFAULT '',label TEXT DEFAULT '',updated TEXT NOT NULL);
			CREATE UNIQUE INDEX IF NOT EXISTS addresses ON items(sender) WHERE kind='account';
			CREATE TABLE IF NOT EXISTS settings(id INTEGER PRIMARY KEY,client TEXT);
			SELECT id,kind,sender,recipient,subject,body,label,updated FROM items LIMIT 0;
			SELECT id,client FROM settings LIMIT 0;`)
		if err != nil {
			return err
		}
		if err = migrateBodies(tx); err != nil {
			return fmt.Errorf("本地数据库初始化失败：%w", err)
		}
	case 3:
		if err = checkProfile(tx); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持数据库版本 %d，请使用对应版本的 MailDesk", version)
	}
	// A separate singleton keeps the preference stable when an address is
	// corrected. Deleting the account does not touch drafts or send history.
	// Reconcile navigation counts once at startup, then maintain them in the
	// same transaction as the rows. A 200k-address import must not slow down
	// every later visit to the draft, template and history pages.
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS login_options(
		id INTEGER PRIMARY KEY CHECK(id=1),tenant TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS default_account(
		slot INTEGER PRIMARY KEY CHECK(slot=1),
		account_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE);
		CREATE TABLE IF NOT EXISTS item_counts (
			kind TEXT PRIMARY KEY, total INTEGER NOT NULL CHECK(total>=0)) WITHOUT ROWID;
		DELETE FROM item_counts;
		INSERT INTO item_counts SELECT kind,count(*) FROM items GROUP BY kind;
		CREATE TRIGGER IF NOT EXISTS increment_count AFTER INSERT ON items
		BEGIN
			INSERT INTO item_counts(kind,total) VALUES(NEW.kind,1)
				ON CONFLICT(kind) DO UPDATE SET total=total+1;
		END;
		CREATE TRIGGER IF NOT EXISTS decrement_count AFTER DELETE ON items
		BEGIN
			UPDATE item_counts SET total=total-1 WHERE kind=OLD.kind;
		END;
		CREATE TRIGGER IF NOT EXISTS immutable_kind BEFORE UPDATE OF kind ON items
		WHEN OLD.kind<>NEW.kind
		BEGIN
			SELECT RAISE(ABORT,'Record kind cannot change');
		END;`); err != nil {
		return err
	}
	return tx.Commit()
}

const storeTimeFormat = "2006-01-02T15:04:05.000000000Z"

func timestamp() string { return time.Now().UTC().Format(storeTimeFormat) }

// Treat updated as a compare-and-swap revision, even if the system clock
// moves backwards or two edits complete within the same timer tick.
func nextRevision(prev string) string {
	now := timestamp()
	if now <= prev {
		if t, err := time.Parse(storeTimeFormat, prev); err == nil {
			return t.Add(time.Nanosecond).Format(storeTimeFormat)
		}
	}
	return now
}

// Queries in a list request share a snapshot. Nested *sql.DB queries would
// otherwise block indefinitely while the one pooled connection is reading.
type storeReader interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func readClientID(db storeReader) (string, error) {
	var id string
	err := db.QueryRow("SELECT client FROM settings WHERE id=1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id = os.Getenv("MAILDESK_CLIENT_ID")
		if !clientID.MatchString(id) {
			id = ""
		}
		return id, nil
	}
	if err != nil {
		return "", err
	}
	if id != "" && !clientID.MatchString(id) {
		return "", errors.New("本地客户端 ID 配置格式异常")
	}
	return id, nil
}

func defaultSender(db storeReader) (string, error) {
	var sender string
	err := db.QueryRow(`SELECT sender FROM default_account JOIN items ON items.id=account_id
		WHERE slot=1 AND kind='account'`).Scan(&sender)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return sender, err
}

func readStrings(r storeReader, query string, args ...any) ([]string, error) {
	rows, err := r.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		result = append(result, s)
	}
	return result, rows.Err()
}

func groups(db *sql.DB) ([]string, error) { return readGroups(db) }
func readGroups(r storeReader) ([]string, error) {
	// Jump directly to the next label in the index instead of scanning every
	// address in a large group. The empty label has a dedicated UI filter.
	return readStrings(r, `WITH RECURSIVE names(label) AS (
		SELECT min(label) FROM items INDEXED BY account_labels
			WHERE kind='account' AND label>''
		UNION ALL
		SELECT (SELECT min(label) FROM items INDEXED BY account_labels
			WHERE kind='account' AND label>names.label)
			FROM names WHERE label IS NOT NULL
	) SELECT label FROM names WHERE label IS NOT NULL ORDER BY label`)
}

var escapeLike = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// Autocomplete is a bounded prefix query on the existing NOCASE index.
// Escape LIKE metacharacters so e.g. underscores in addresses are literal.
func suggestions(db *sql.DB, q string) ([]string, error) {
	q = strings.TrimSpace(q)
	if !draftAddress(q) {
		return []string{}, nil
	}
	if q == "" {
		return readStrings(db, "SELECT sender FROM items WHERE kind='account' ORDER BY updated DESC,id DESC LIMIT 10")
	}
	prefix := escapeLike.Replace(q)
	return readStrings(db, "SELECT sender FROM items INDEXED BY addresses WHERE kind='account' AND sender LIKE ? ESCAPE '!' ORDER BY sender LIMIT 10", prefix+"%")
}

func countsByKind(r storeReader) (map[string]int, error) {
	counts := map[string]int{}
	c, err := r.Query("SELECT kind,total FROM item_counts WHERE total>0")
	if err != nil {
		return nil, err
	}
	defer c.Close()
	for c.Next() {
		var key string
		var value int
		if err := c.Scan(&key, &value); err != nil {
			return nil, err
		}
		counts[key] = value
	}
	return counts, c.Err()
}

func listing(db *sql.DB, a action) (any, error) {
	q := strings.TrimSpace(a.Query)
	group := strings.TrimSpace(a.Group)
	if !singleLine(q, 512) || !validLabel(group) {
		return nil, errors.New("搜索内容或分组名过长或格式不正确")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts, err := countsByKind(tx)
	if err != nil {
		return nil, err
	}
	labels, err := readGroups(tx)
	if err != nil {
		return nil, err
	}
	client, err := readClientID(tx)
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
	where := " WHERE kind=?"
	args := []any{a.Item.Kind}
	if a.Item.Kind == "log" || a.Item.Kind == "draft" {
		if a.Item.Sender != "" {
			if !address(a.Item.Sender) {
				return nil, errors.New("请检查发件邮箱")
			}
			where += " AND sender=?"
			args = append(args, a.Item.Sender)
		}
		if a.Item.Kind == "log" && a.Status != "" {
			switch a.Status {
			case "accepted", "throttled", "unauthorized", "rejected":
				where += " AND id IN (SELECT log_id FROM delivery_results WHERE state=?)"
				args = append(args, a.Status)
			case "unknown", "reported":
				where += " AND id IN (SELECT log_id FROM delivery_results WHERE state='unknown' AND (log_id IN (SELECT log_id FROM delivery_reports))=?)"
				args = append(args, a.Status == "reported")
			default:
				return nil, errors.New("发送状态无效")
			}
		}
	}
	filterGroup := a.Item.Kind == "account" && (group != "" || a.Ungrouped)
	if a.Item.Kind == "account" && a.Status != "" {
		switch a.Status {
		case "verified":
			where += " AND EXISTS"
		case "unchecked":
			where += " AND NOT EXISTS"
		default:
			return nil, errors.New("核对状态无效")
		}
		where += " (SELECT 1 FROM account_details x WHERE x.account_id=items.id AND x.last_check<>'' AND (x.client=? OR x.client='smtp:smtp' OR EXISTS(SELECT 1 FROM auth_sessions s WHERE s.account_id=x.account_id AND s.mode<>'msal' AND (CASE WHEN s.tenant='common' THEN s.client ELSE s.client||':'||s.tenant END)=x.client)))"
		args = append(args, appIdentity(client, tenant))
	}
	if filterGroup {
		if a.Ungrouped {
			group = ""
		}
		where += " AND label=?"
		args = append(args, group)
	}
	countQuery := "SELECT count(*) FROM items"
	if q != "" && a.Item.Kind == "account" {
		pattern := "%" + escapeLike.Replace(q) + "%"
		where += " AND (sender LIKE ? ESCAPE '!' OR label LIKE ? ESCAPE '!')"
		args = append(args, pattern, pattern)
		// Substring matching cannot use a prefix index. Without a group we
		// avoid 200k random recency-index lookups for the exact result count.
		if !filterGroup {
			countQuery += " NOT INDEXED"
		}
	} else if q != "" {
		where += " AND instr(lower(sender||' '||recipient||' '||subject||' '||label),lower(?))>0"
		args = append(args, q)
	}
	total := counts[a.Item.Kind]
	if len(args) > 1 {
		if err = tx.QueryRow(countQuery+where, args...).Scan(&total); err != nil {
			return nil, err
		}
	}
	page := min(max(1, a.Page), max(1, (total+9)/10))
	rows, err := tx.Query("SELECT id,kind,sender,recipient,subject,body,label,updated,format FROM items"+where+" ORDER BY updated DESC,id DESC LIMIT ? OFFSET ?", append(args, min(10, total), (page-1)*10)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []item{}
	for rows.Next() {
		var i item
		var blob []byte
		if err := rows.Scan(&i.ID, &i.Kind, &i.Sender, &i.Recipient, &i.Subject, &blob, &i.Label, &i.Updated, &i.Format); err != nil {
			return nil, err
		}
		if i.Kind == "draft" || i.Kind == "template" {
			i.Body, err = readBody(i, blob)
			if err != nil {
				return nil, fmt.Errorf("读取记录 %d 失败：%w", i.ID, err)
			}
			i, err = normalizeContent(i)
			if err != nil {
				return nil, err
			}
		}
		items = append(items, i)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{
		"items": items, "total": total, "counts": counts, "page": page,
		"client": client, "tenant": tenant, "groups": labels, "defaultSender": sender,
	}, nil
}

func singleLine(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
func validLabel(s string) bool { return singleLine(s, 80) && !strings.Contains(s, "----") }

func addAddresses(db *sql.DB, a action) (any, error) {
	label := strings.TrimSpace(a.Item.Label)
	if len(a.Text) > 32<<20 || !utf8.ValidString(a.Text) || !validLabel(label) {
		return nil, errors.New("请使用不超过 32 MiB 的 UTF-8 文件和简短的分组名")
	}
	r, err := importAddresses(strings.NewReader(a.Text), 8)
	if err != nil {
		return nil, err
	}
	if len(r.Addresses) == 0 {
		return nil, errors.New("没有有效邮箱，请检查地址格式")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO items(kind,sender,label,updated) VALUES('account',?,?,?)
 ON CONFLICT(sender) WHERE kind='account' DO NOTHING`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	var added int64
	now := timestamp()
	for _, s := range r.Addresses {
		res, err := stmt.Exec(s, label, now)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		added += n
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{
		"added": added, "duplicates": len(r.Addresses) - int(added) + r.Duplicates, "invalid": r.Invalid,
		"message": fmt.Sprintf("新增 %d 个邮箱，重复 %d 个，无效 %d 个", added, len(r.Addresses)-int(added)+r.Duplicates, r.Invalid),
	}, nil
}

func changed(result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("内容已在其他窗口更改或删除，请刷新后重试")
	}
	return nil
}

func relabel(db *sql.DB, i item) (any, error) {
	return maintainAccounts(db, "regroup", []item{i}, action{Item: i})
}

// All selected rows are checked in the same transaction. A stale selection
// rolls back earlier updates, including cascaded changes to the default.
func maintainAccounts(db *sql.DB, op string, rows []item, a action) (any, error) {
	label := strings.TrimSpace(a.Item.Label)
	sender := strings.TrimSpace(a.Item.Sender)
	switch op {
	case "default":
		if len(rows) > 1 {
			return nil, errors.New("只能设置一个默认邮箱")
		}
	case "editAccount":
		if len(rows) != 1 || !draftAddress(sender) || !address(sender) {
			return nil, errors.New("请提供一个有效的邮箱地址")
		}
	case "regroup", "removeAccounts":
		if len(rows) == 0 || len(rows) > 10 {
			return nil, errors.New("请在当前页选择 1 到 10 个邮箱")
		}
	default:
		return nil, errors.New("不支持的邮箱操作")
	}
	if (op == "editAccount" || op == "regroup") && !validLabel(label) {
		return nil, errors.New("分组名过长或格式不正确")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if op == "default" && len(rows) == 0 {
		if a.Item.ID > 0 {
			res, err := tx.Exec(`DELETE FROM default_account WHERE slot=1 AND account_id=?
			  AND EXISTS(SELECT 1 FROM items WHERE id=? AND updated=? AND kind='account')`, a.Item.ID, a.Item.ID, a.Item.Updated)
			if err != nil {
				return nil, err
			}
			if err = changed(res); err != nil {
				return nil, errors.New("默认发件邮箱已变更，请刷新后重试")
			}
		} else if _, err = tx.Exec("DELETE FROM default_account WHERE slot=1"); err != nil {
			return nil, err
		}
	}
	seen := map[int64]bool{}
	for _, i := range rows {
		if i.ID <= 0 || i.Updated == "" || seen[i.ID] || (i.Kind != "" && i.Kind != "account") {
			return nil, errors.New("邮箱选择无效或重复，请刷新后重试")
		}
		seen[i.ID] = true
		var res sql.Result
		switch op {
		case "default":
			res, err = tx.Exec(`INSERT INTO default_account(slot,account_id)
				SELECT 1,id FROM items WHERE kind='account' AND id=? AND updated=?
				ON CONFLICT(slot) DO UPDATE SET account_id=excluded.account_id`, i.ID, i.Updated)
		case "editAccount":
			var duplicate bool
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND sender=? AND id<>?)", sender, i.ID).Scan(&duplicate); err != nil {
				return nil, err
			}
			if duplicate {
				return nil, errors.New("该邮箱已存在，请勿重复添加")
			}
			res, err = tx.Exec(`UPDATE items SET sender=?,label=?,updated=?
				WHERE kind='account' AND id=? AND updated=?`, sender, label, nextRevision(i.Updated), i.ID, i.Updated)
		case "regroup":
			res, err = tx.Exec(`UPDATE items SET label=?,updated=?
				WHERE kind='account' AND id=? AND updated=?`, label, nextRevision(i.Updated), i.ID, i.Updated)
		case "removeAccounts":
			res, err = tx.Exec("DELETE FROM items WHERE kind='account' AND id=? AND updated=?", i.ID, i.Updated)
		}
		if err != nil {
			return nil, err
		}
		if err = changed(res); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if op == "editAccount" {
		return map[string]string{"message": "邮箱已更新，已有草稿和发送记录仍保留原地址"}, nil
	}
	return true, nil
}

// Draft fields may contain incomplete addresses (for example during IME input)
// but never multiple addresses or delimited account records.
func draftAddress(s string) bool {
	return singleLine(s, 254) && !strings.ContainsAny(s, ",;|<>:") && !strings.Contains(s, "----") &&
		strings.Count(s, "@") <= 1 && strings.IndexFunc(s, unicode.IsSpace) < 0
}
func validate(i item, send bool) error {
	if !singleLine(i.Subject, 512) || len(i.Body) > maxBodyBytes || !utf8.ValidString(i.Body) || !validLabel(i.Label) {
		return errors.New("请检查主题、正文或名称长度")
	}
	if i.Format != "" && i.Format != "Text" && !htmlMailFormat(i.Format) {
		return errors.New("不支持的正文格式")
	}
	if !draftAddress(i.Sender) || send && !address(i.Sender) {
		return errors.New("发件地址格式不正确，请选择一个已添加的邮箱")
	}
	if !draftAddress(i.Recipient) || send && !address(i.Recipient) {
		return errors.New("收件地址格式不正确，请填写一个完整的邮箱地址")
	}
	if send && (strings.TrimSpace(i.Subject) == "" || !hasContent(i)) {
		return errors.New("主题和正文不能为空")
	}
	if send && emailHasUnfilledVariables(i) {
		return errors.New("请先填写完整 HTML 邮件的全部模板变量")
	}
	if i.Kind == "template" && (strings.TrimSpace(i.Label) == "" || !hasContent(i)) {
		return errors.New("请填写模板名称和正文")
	}
	return nil
}
func save(db *sql.DB, i item) (any, error) {
	return saveWith(db, i, nil)
}

// Persist related draft data only when the compare-and-swap revision succeeds.
// The callback uses tx, never db: the connection pool has one slot.
func saveWith(db *sql.DB, i item, extra func(*sql.Tx, item) error) (any, error) {
	return saveChecked(db, i, extra, nil)
}

func saveChecked(db *sql.DB, i item, extra func(*sql.Tx, item) error, receipt *saveReceipt) (any, error) {
	if i.Kind != "template" && i.Kind != "draft" {
		return nil, errors.New("类型错误")
	}
	if i.Kind == "template" {
		i.Sender = ""
		i.Recipient = ""
	}
	i.Sender = strings.TrimSpace(i.Sender)
	i.Recipient = strings.TrimSpace(i.Recipient)
	i.Label = strings.TrimSpace(i.Label)
	if i.Format == "" {
		i.Format = "Text"
	}
	if i.ID == 0 {
		i.Updated = ""
	}
	if err := validate(i, false); err != nil {
		return nil, err
	}
	i, err := normalizeContent(i)
	if err != nil {
		return nil, err
	}
	if err = validate(i, false); err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if receipt != nil {
		if previous, ok, err := receipt.replay(tx, i); err != nil {
			return nil, err
		} else if ok {
			return previous, nil
		}
	}
	prev := i.Updated
	i.Updated = nextRevision(prev)
	// Reserve an ID without writing plaintext, then bind it into DPAPI entropy.
	if i.ID == 0 {
		res, err := tx.Exec("INSERT INTO items(kind,updated) VALUES(?,?)", i.Kind, i.Updated)
		if err != nil {
			return nil, err
		}
		i.ID, err = res.LastInsertId()
		if err != nil {
			return nil, err
		}
		prev = i.Updated
	}
	blob, err := sealBody(i)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`UPDATE items SET sender=?,recipient=?,subject=?,body=?,label=?,updated=?,format=?
   WHERE id=? AND kind=? AND updated=?`, i.Sender, i.Recipient, i.Subject, blob, i.Label, i.Updated, i.Format, i.ID, i.Kind, prev)
	if err != nil {
		return nil, err
	}
	if err = changed(res); err != nil {
		if receipt != nil {
			return nil, errSaveConflict
		}
		return nil, err
	}
	if extra != nil {
		if err = extra(tx, i); err != nil {
			return nil, err
		}
	}
	if receipt != nil {
		if err = receipt.record(tx, i); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return i, nil
}
