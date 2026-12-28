package main

import (
	"context"
	"database/sql"
	"errors"
)

// Links are by the original draft ID, never by a subject search. No message
// text, file names or credentials belong here. A missing result after a
// crash means "check Sent Items", never "send again".
func initHistory(db *sql.DB) error {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS delivery_results(
 log_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
 draft_id INTEGER REFERENCES items(id) ON DELETE SET NULL,
 revision TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL CHECK(state IN ('accepted','throttled','unauthorized','rejected','unknown')));
 CREATE INDEX IF NOT EXISTS delivery_by_draft ON delivery_results(draft_id,state,log_id);
 CREATE INDEX IF NOT EXISTS delivery_by_state ON delivery_results(state,log_id);
 CREATE TABLE IF NOT EXISTS delivery_reports(
 log_id INTEGER PRIMARY KEY REFERENCES delivery_results(log_id) ON DELETE CASCADE,
 recorded TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS delivery_channels(
 log_id INTEGER PRIMARY KEY REFERENCES delivery_results(log_id) ON DELETE CASCADE,
 channel TEXT NOT NULL);
 INSERT OR IGNORE INTO delivery_results(log_id,state)
 SELECT id,CASE WHEN label IN ('Graph 已接受','Outlook 已接受','SMTP 已接受') THEN 'accepted'
 WHEN label LIKE '%429%' THEN 'throttled'
 WHEN label LIKE '%HTTP 401%' OR label LIKE '%HTTP 403%' THEN 'unauthorized'
 ELSE 'unknown' END FROM items WHERE kind='log';`)
	return err
}

type outcome struct {
	State      string `json:"state"`
	DraftID    int64  `json:"draftID,omitempty"`
	Revised    bool   `json:"revised,omitempty"`
	ReportedAt string `json:"reportedAt,omitempty"`
	Transport  string `json:"transport,omitempty"`
}

func outcomeFor(db *sql.DB, logID int64) (outcome, error) {
	var out outcome
	err := db.QueryRow(`SELECT x.state, coalesce(d.id,0),coalesce(d.updated<>x.revision,0),coalesce(r.recorded,''),coalesce(c.channel,'')
 FROM delivery_results x LEFT JOIN items d ON d.id=x.draft_id AND d.kind='draft'
 LEFT JOIN delivery_reports r ON r.log_id=x.log_id LEFT JOIN delivery_channels c ON c.log_id=x.log_id WHERE x.log_id=?`, logID).Scan(&out.State, &out.DraftID, &out.Revised, &out.ReportedAt, &out.Transport)
	if errors.Is(err, sql.ErrNoRows) {
		return outcome{State: "unknown"}, nil
	}
	if out.State == "unknown" && out.ReportedAt != "" {
		out.State = "reported"
	}
	return out, err
}

// A user's report of seeing this mail in Sent Items is not a Graph receipt.
// Keep it separate: the original result, time, draft and files stay intact.
// Serialize with approval so a check cannot change during a pending send.
func (d *desk) reportSent(log item, previous string, undo bool) (any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inUseLocked() {
		return nil, errors.New("请先完成或取消正在进行的登录和发送")
	}
	var result sql.Result
	var err error
	if undo {
		result, err = d.db.Exec(`DELETE FROM delivery_reports WHERE log_id=? AND recorded=?
 AND EXISTS(SELECT 1 FROM items WHERE id=? AND kind='log' AND updated=?)`, log.ID, previous, log.ID, log.Updated)
	} else {
		result, err = d.db.Exec(`INSERT INTO delivery_reports(log_id,recorded)
 SELECT l.id,? FROM items l JOIN delivery_results x ON l.id=x.log_id
 WHERE l.id=? AND l.kind='log' AND l.updated=? AND x.state='unknown'
 ON CONFLICT(log_id) DO NOTHING`, timestamp(), log.ID, log.Updated)
	}
	if err != nil {
		return nil, err
	}
	if err = changed(result); err != nil {
		return nil, errors.New("记录或核对状态已变更，请刷新发送记录后再操作")
	}
	return true, nil
}

func linkedDraft(db *sql.DB, log item) (any, error) {
	var i item
	var blob []byte
	var old string
	err := db.QueryRow(`SELECT d.id,d.kind,d.sender,d.recipient,d.subject,d.body,d.label,d.updated,d.format,x.revision
 FROM items l JOIN delivery_results x ON x.log_id=l.id
 JOIN items d ON d.id=x.draft_id
 WHERE l.kind='log' AND l.id=? AND l.updated=? AND d.kind='draft'`, log.ID, log.Updated).Scan(
		&i.ID, &i.Kind, &i.Sender, &i.Recipient, &i.Subject, &blob, &i.Label, &i.Updated, &i.Format, &old)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("记录或关联草稿已变更或删除，请刷新列表后核对")
	}
	if err != nil {
		return nil, err
	}
	i.Body, err = readBody(i, blob)
	if err != nil {
		return nil, err
	}
	i, err = normalizeContent(i)
	if err != nil {
		return nil, err
	}
	return map[string]any{"item": i, "revised": old != i.Updated}, nil
}

type reviewNotice struct {
	ID         int64
	Updated    string
	ReportedAt string `json:",omitempty"`
	Transport  string `json:",omitempty"`
}

func unresolved(db *sql.DB, draftID int64) (*reviewNotice, error) {
	if draftID == 0 {
		return nil, nil
	}
	var n reviewNotice
	// Always prompt on a linked uncertain attempt, even after manual review.
	// An older report is still relevant if a later request was interrupted.
	err := db.QueryRow(`SELECT x.log_id,l.updated,coalesce((
 SELECT max(r.recorded) FROM delivery_results y JOIN delivery_reports r ON r.log_id=y.log_id
 WHERE y.draft_id=x.draft_id AND y.state='unknown'),''),coalesce(c.channel,'')
 FROM delivery_results x JOIN items l ON l.id=x.log_id LEFT JOIN delivery_channels c ON c.log_id=x.log_id
 WHERE x.draft_id=? AND x.state='unknown' ORDER BY x.log_id DESC LIMIT 1`, draftID).Scan(&n.ID, &n.Updated, &n.ReportedAt, &n.Transport)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}
func previewMessageForUser(db *sql.DB, i item, files []attachment) (any, error) {
	i, err := prepareMessage(db, i, files)
	if err != nil {
		return nil, err
	}
	prompt, err := unresolved(db, i.ID)
	if err != nil {
		return nil, err
	}
	if prompt == nil {
		return i, nil
	}
	return struct {
		item
		Review *reviewNotice
	}{i, prompt}, nil
}

// Recheck the account and draft in the same transaction that records the
// in-flight request. Do not start a network operation until it has committed.
func reserveAttempt(ctx context.Context, db *sql.DB, p *approval) (int64, error) {
	i := p.mail
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO items(kind,sender,recipient,subject,label,updated)
 SELECT 'log',?,?,?,?,?
 WHERE EXISTS(SELECT 1 FROM items WHERE kind='account' AND id=? AND sender=?)
 AND (?=0 OR EXISTS(SELECT 1 FROM items WHERE kind='draft' AND id=? AND updated=?))`,
		i.Sender, i.Recipient, i.Subject, "状态待核对", timestamp(), p.accountID, i.Sender, i.ID, i.ID, i.Updated)
	if err != nil {
		return 0, err
	}
	if err = changed(result); err != nil {
		return 0, errors.New("邮箱或草稿已在其他窗口更改或删除。未提交，请重新打开核对")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO delivery_results(log_id,draft_id,revision,state) VALUES(?,nullif(?,0),?,'unknown')", id, i.ID, i.Updated); err != nil {
		return 0, err
	}
	if p.smtp != nil {
		if _, err = tx.ExecContext(ctx, "INSERT INTO delivery_channels(log_id,channel) VALUES(?,'smtp')", id); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}
