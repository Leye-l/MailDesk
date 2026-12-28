package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// QQ profiles supplement customers; they never replace user-maintained names,
// groups, email addresses, or delivery history. Candidate addresses are not
// assertions that a mailbox exists or that it can receive mail.
type qqCustomerProfile struct {
	QQ             string                 `json:"qq"`
	Nickname       string                 `json:"nickname"`
	Card           string                 `json:"card"`
	QQLevel        *int                   `json:"qqLevel"`
	LevelCheckedAt string                 `json:"levelCheckedAt"`
	LevelSource    string                 `json:"levelSource"`
	Groups         []qqRosterMemberSource `json:"groups"`
	FirstSeen      string                 `json:"firstSeen"`
	LastSeen       string                 `json:"lastSeen"`
}

type qqCustomerSaveReport struct {
	BatchID string `json:"batchID"`
	Added   int    `json:"added"`
	Updated int    `json:"updated"`
	Total   int    `json:"total"`
	SavedAt string `json:"savedAt"`
}

func initQQCustomers(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS qq_customer_profiles(
 customer_id INTEGER PRIMARY KEY REFERENCES customers(id) ON DELETE CASCADE,
 qq TEXT NOT NULL UNIQUE,
 nickname TEXT NOT NULL DEFAULT '',card TEXT NOT NULL DEFAULT '',
 qq_level INTEGER CHECK(qq_level IS NULL OR qq_level BETWEEN 0 AND 999),
 level_checked_at TEXT NOT NULL DEFAULT '',level_source TEXT NOT NULL DEFAULT '',
 source_groups TEXT NOT NULL DEFAULT '[]',first_seen TEXT NOT NULL,last_seen TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS qq_customer_save_batches(
 batch_id TEXT PRIMARY KEY,added INTEGER NOT NULL CHECK(added>=0),
 updated INTEGER NOT NULL CHECK(updated>=0),total INTEGER NOT NULL CHECK(total=added+updated),saved_at TEXT NOT NULL);`)
	if err != nil {
		return err
	}
	return initQQFetchedGroups(db)
}

// Prepare performs every query and write outside qqMu. The caller must validate
// the same live job/snapshot under qqMu, then Commit and publish while still
// holding that lock. An invalidated job instead calls Rollback. SQLite exposes
// no staged customers or report until that single commit succeeds.
type qqCustomerSaveTx struct {
	mu        sync.Mutex
	tx        *sql.Tx
	report    qqCustomerSaveReport
	committed bool
	closed    bool
}

func (t *qqCustomerSaveTx) Commit() (qqCustomerSaveReport, error) {
	if t == nil {
		return qqCustomerSaveReport{}, errors.New("客户保存事务不存在")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.committed {
		return t.report, nil
	}
	if t.closed {
		return qqCustomerSaveReport{}, sql.ErrTxDone
	}
	t.closed = true
	if err := t.tx.Commit(); err != nil {
		return qqCustomerSaveReport{}, err
	}
	t.committed = true
	return t.report, nil
}

func (t *qqCustomerSaveTx) Rollback() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	err := t.tx.Rollback()
	if errors.Is(err, sql.ErrTxDone) {
		return nil
	}
	return err
}

type qqCustomerSavePerson struct {
	qq, name, nickname, card, checkedAt, source, groups string
	level                                               *int
}

func qqCustomerSavePeople(s *qqRosterSnapshot) ([]qqCustomerSavePerson, string, error) {
	if s == nil || s.Key == "" || !singleLine(s.Key, 200) || len(s.People) > maxCustomerImport {
		return nil, "", fmt.Errorf("客户保存快照无效或超过 %d 条，请缩小选群范围后重试", maxCustomerImport)
	}
	group := strings.TrimSpace(s.Options.CustomerGroup)
	if group == "" {
		group = "QQ群成员"
	}
	if !validLabel(group) {
		return nil, "", errors.New("客户分组须为单行，且不超过 80 字节")
	}
	seen := make(map[string]bool, len(s.People))
	people := make([]qqCustomerSavePerson, 0, len(s.People))
	for _, p := range s.People {
		if !validQQRosterID(p.QQ) || seen[p.QQ] || len(p.Groups) > maxQQRosterGroups {
			return nil, "", errors.New("客户保存快照包含无效或重复 QQ 标识")
		}
		seen[p.QQ] = true
		// Normalize only the single-line customer/profile labels. Original
		// source group names stay lossless in JSON and are escaped by the UI.
		v := qqCustomerSavePerson{qq: p.QQ,
			name:     qqRosterCustomerName(strings.ToValidUTF8(p.Name, "�")),
			nickname: qqRosterCustomerName(strings.ToValidUTF8(p.Nickname, "�")),
			card:     qqRosterCustomerName(strings.ToValidUTF8(p.Card, "�"))}
		if !validCustomerFields(p.QQ+"@qq.com", v.name, group) {
			return nil, "", errors.New("客户保存快照包含无效客户资料")
		}
		if v.name == "" {
			v.name = v.card
			if v.name == "" {
				v.name = v.nickname
			}
		}
		groups := append([]qqRosterMemberSource{}, p.Groups...)
		if len(groups) == 0 && p.SourceGroupID != "" {
			groups = append(groups, qqRosterMemberSource{ID: p.SourceGroupID, Name: p.SourceGroupName, Role: p.Role})
		}
		groupIDs := map[string]bool{}
		for _, source := range groups {
			if !validQQRosterID(source.ID) || groupIDs[source.ID] || len(source.Name) > 4096 ||
				(source.Role != "member" && source.Role != "admin" && source.Role != "owner") {
				return nil, "", errors.New("客户保存快照包含无效来源群资料")
			}
			groupIDs[source.ID] = true
		}
		encoded, err := json.Marshal(groups)
		if err != nil {
			return nil, "", err
		}
		v.groups = string(encoded)
		if p.QQLevel != nil && p.LevelState != "unknown" && p.LevelState != "pending" {
			if *p.QQLevel < 0 || *p.QQLevel > 999 || (p.LevelSource != "fresh" && p.LevelSource != "cache") {
				return nil, "", errors.New("客户保存快照包含无效 QQ 等级资料")
			}
			checked, err := time.Parse(time.RFC3339Nano, p.LevelCheckedAt)
			if err != nil || checked.IsZero() || checked.After(time.Now().Add(time.Second)) {
				return nil, "", errors.New("客户保存快照包含无效等级核对时间")
			}
			level := *p.QQLevel
			v.level = &level
			v.checkedAt = checked.UTC().Format(storeTimeFormat)
			v.source = p.LevelSource
		}
		if s.Options.MinimumQQLevel > 0 && (v.level == nil || *v.level < s.Options.MinimumQQLevel || p.LevelState != "passed") {
			return nil, "", errors.New("客户保存快照包含未通过等级筛选的成员")
		}
		people = append(people, v)
	}
	return people, group, nil
}

func prepareQQRosterCustomerSave(ctx context.Context, db *sql.DB, s *qqRosterSnapshot) (_ *qqCustomerSaveTx, err error) {
	people, group, err := qqCustomerSavePeople(s)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return nil, errors.New("客户数据库尚未打开")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	prepared := &qqCustomerSaveTx{tx: tx}
	err = tx.QueryRowContext(ctx, "SELECT batch_id,added,updated,total,saved_at FROM qq_customer_save_batches WHERE batch_id=?", s.Key).
		Scan(&prepared.report.BatchID, &prepared.report.Added, &prepared.report.Updated, &prepared.report.Total, &prepared.report.SavedAt)
	if err == nil {
		// Replaying a completed batch must not recreate subsequently deleted
		// customers, nor change an earlier batch's durable counts.
		return prepared, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var revision string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM customers_meta WHERE id=1").Scan(&revision); err != nil {
		return nil, err
	}
	now := nextRevision(revision)
	prepared.report = qqCustomerSaveReport{BatchID: s.Key, Total: len(people), SavedAt: now}
	findProfile, err := tx.PrepareContext(ctx, "SELECT customer_id FROM qq_customer_profiles WHERE qq=?")
	if err != nil {
		return nil, err
	}
	defer findProfile.Close()
	findCustomer, err := tx.PrepareContext(ctx, "SELECT id FROM customers WHERE email=?")
	if err != nil {
		return nil, err
	}
	defer findCustomer.Close()
	insertCustomer, err := tx.PrepareContext(ctx, "INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)")
	if err != nil {
		return nil, err
	}
	defer insertCustomer.Close()
	// An unknown or older observation never erases a known level. All
	// timestamps written here have fixed-width UTC format for SQL ordering.
	upsertProfile, err := tx.PrepareContext(ctx, `INSERT INTO qq_customer_profiles
 (customer_id,qq,nickname,card,qq_level,level_checked_at,level_source,source_groups,first_seen,last_seen)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(customer_id) DO UPDATE SET
 nickname=excluded.nickname,card=excluded.card,source_groups=excluded.source_groups,last_seen=excluded.last_seen,
 qq_level=CASE WHEN excluded.qq_level IS NOT NULL AND (qq_customer_profiles.qq_level IS NULL OR excluded.level_checked_at>=qq_customer_profiles.level_checked_at) THEN excluded.qq_level ELSE qq_customer_profiles.qq_level END,
 level_checked_at=CASE WHEN excluded.qq_level IS NOT NULL AND (qq_customer_profiles.qq_level IS NULL OR excluded.level_checked_at>=qq_customer_profiles.level_checked_at) THEN excluded.level_checked_at ELSE qq_customer_profiles.level_checked_at END,
 level_source=CASE WHEN excluded.qq_level IS NOT NULL AND (qq_customer_profiles.qq_level IS NULL OR excluded.level_checked_at>=qq_customer_profiles.level_checked_at) THEN excluded.level_source ELSE qq_customer_profiles.level_source END
 WHERE qq_customer_profiles.qq=excluded.qq`)
	if err != nil {
		return nil, err
	}
	defer upsertProfile.Close()
	for _, p := range people {
		var customerID int64
		err = findProfile.QueryRowContext(ctx, p.qq).Scan(&customerID)
		if errors.Is(err, sql.ErrNoRows) {
			err = findCustomer.QueryRowContext(ctx, p.qq+"@qq.com").Scan(&customerID)
		}
		if errors.Is(err, sql.ErrNoRows) {
			var result sql.Result
			result, err = insertCustomer.ExecContext(ctx, p.qq+"@qq.com", p.name, group, now)
			if err != nil {
				return nil, err
			}
			customerID, err = result.LastInsertId()
			if err != nil {
				return nil, err
			}
			prepared.report.Added++
		} else if err != nil {
			return nil, err
		} else {
			prepared.report.Updated++
		}
		var level any
		if p.level != nil {
			level = *p.level
		}
		result, writeErr := upsertProfile.ExecContext(ctx, customerID, p.qq, p.nickname, p.card, level, p.checkedAt, p.source, p.groups, now, now)
		if writeErr != nil {
			err = writeErr
			return nil, err
		}
		if err = changed(result); err != nil {
			return nil, errors.New("候选邮箱已关联另一个 QQ 标识，客户资料未保存")
		}
	}
	if len(people) > 0 {
		if _, err = tx.ExecContext(ctx, "UPDATE customers_meta SET revision=? WHERE id=1", now); err != nil {
			return nil, err
		}
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO qq_customer_save_batches(batch_id,added,updated,total,saved_at) VALUES(?,?,?,?,?)",
		prepared.report.BatchID, prepared.report.Added, prepared.report.Updated, prepared.report.Total, prepared.report.SavedAt)
	if err != nil {
		return nil, err
	}
	if err = recordFetchedQQGroupsTx(ctx, tx, s, now); err != nil {
		return nil, err
	}
	return prepared, nil
}

// One bounded query enriches the already-selected page inside the same read
// transaction. Non-QQ contacts retain a nil profile and the original API shape.
func attachQQCustomerProfiles(db storeReader, items []customerRecord) error {
	if len(items) == 0 {
		return nil
	}
	args := make([]any, len(items))
	byID := make(map[int64]int, len(items))
	for i := range items {
		args[i] = items[i].ID
		byID[items[i].ID] = i
	}
	rows, err := db.Query(`SELECT customer_id,qq,nickname,card,qq_level,level_checked_at,level_source,source_groups,first_seen,last_seen
 FROM qq_customer_profiles WHERE customer_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(items)), ",")+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p qqCustomerProfile
		var level sql.NullInt64
		var groups string
		if err = rows.Scan(&id, &p.QQ, &p.Nickname, &p.Card, &level, &p.LevelCheckedAt, &p.LevelSource, &groups, &p.FirstSeen, &p.LastSeen); err != nil {
			return err
		}
		p.Groups = []qqRosterMemberSource{}
		if err = json.Unmarshal([]byte(groups), &p.Groups); err != nil {
			return errors.New("客户来源群资料格式异常")
		}
		if level.Valid {
			v := int(level.Int64)
			p.QQLevel = &v
		}
		if i, ok := byID[id]; ok {
			items[i].QQProfile = &p
		}
	}
	return rows.Err()
}
