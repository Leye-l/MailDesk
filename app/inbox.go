package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	outlookReadScopes       = "https://outlook.office.com/Mail.Read offline_access"
	graphReadScopes         = "https://graph.microsoft.com/Mail.Read https://graph.microsoft.com/User.Read offline_access"
	imapOAuthScopes         = "https://outlook.office.com/IMAP.AccessAsUser.All offline_access"
	outlookIMAPHost         = "outlook.office365.com"
	outlookIMAPPort         = 993
	maxInboxSyncConcurrency = 64
	defaultInboxConcurrency = 16
	maxInboxBodyStoreBytes  = 200 << 10 // safely under winProtect's 256 KiB limit
)

type inboxSyncAccountResult struct {
	protocol string
	fetched  int
}

type inboxRequest struct {
	AccountID     int64
	AccountIDs    []int64
	MessageID     int64
	Email         string
	Folder        string
	Group         string
	Query         string
	OnlyConnected bool
	RefreshBody   bool
	Page          int
	PageSize      int
	Limit         int
	Concurrency   int
}

type inboxCachedToken struct {
	token   string
	expires time.Time
}

type inboxSyncError struct {
	AccountID int64  `json:"accountId"`
	Email     string `json:"email"`
	Error     string `json:"error"`
}

type inboxSyncSnapshot struct {
	Running         bool             `json:"running"`
	Folder          string           `json:"folder"`
	Concurrency     int              `json:"concurrency"`
	Total           int              `json:"total"`
	Completed       int              `json:"completed"`
	Succeeded       int              `json:"succeeded"`
	Failed          int              `json:"failed"`
	MessagesFetched int              `json:"messagesFetched"`
	StartedAt       string           `json:"startedAt,omitempty"`
	FinishedAt      string           `json:"finishedAt,omitempty"`
	Cancelled       bool             `json:"cancelled"`
	Errors          []inboxSyncError `json:"errors"`
}

type inboxSyncRuntime struct {
	snapshot inboxSyncSnapshot
	cancel   context.CancelFunc
	done     chan struct{}
}

type inboxAccountSummary struct {
	ID           int64  `json:"id"`
	Email        string `json:"email"`
	Group        string `json:"group"`
	Connected    bool   `json:"connected"`
	Mode         string `json:"mode,omitempty"`
	State        string `json:"state"`
	Protocol     string `json:"protocol,omitempty"`
	LastSync     string `json:"lastSync,omitempty"`
	LastError    string `json:"lastError,omitempty"`
	MessageCount int    `json:"messageCount"`
	UnreadCount  int    `json:"unreadCount"`
}

type inboxMessageSummary struct {
	ID             int64  `json:"id"`
	AccountID      int64  `json:"accountId"`
	AccountEmail   string `json:"accountEmail"`
	Folder         string `json:"folder"`
	RemoteID       string `json:"remoteId"`
	FromName       string `json:"fromName"`
	FromEmail      string `json:"fromEmail"`
	ToText         string `json:"toText"`
	Subject        string `json:"subject"`
	Snippet        string `json:"snippet"`
	ReceivedAt     string `json:"receivedAt"`
	IsRead         bool   `json:"isRead"`
	HasAttachments bool   `json:"hasAttachments"`
	Protocol       string `json:"protocol"`
	BodyLoaded     bool   `json:"bodyLoaded"`
	SyncedAt       string `json:"syncedAt"`
	ExtractedCode  string `json:"extractedCode,omitempty"`
}

type inboxMessageDetail struct {
	inboxMessageSummary
	BodyText string `json:"bodyText"`
	BodyHTML string `json:"bodyHtml"`
}

func initInbox(db *sql.DB) error {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS inbox_messages(
   id INTEGER PRIMARY KEY AUTOINCREMENT,
   account_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
   account_email TEXT COLLATE NOCASE NOT NULL,
   folder TEXT NOT NULL DEFAULT 'inbox',
   remote_id TEXT NOT NULL,
   from_name TEXT NOT NULL DEFAULT '',
   from_email TEXT NOT NULL DEFAULT '',
   to_text TEXT NOT NULL DEFAULT '',
   subject TEXT NOT NULL DEFAULT '',
   snippet TEXT NOT NULL DEFAULT '',
   received_at TEXT NOT NULL DEFAULT '',
   is_read INTEGER NOT NULL DEFAULT 0,
   has_attachments INTEGER NOT NULL DEFAULT 0,
   protocol TEXT NOT NULL DEFAULT '',
   body_text BLOB,
   body_html BLOB,
   body_loaded INTEGER NOT NULL DEFAULT 0,
   synced_at TEXT NOT NULL,
   UNIQUE(account_id, folder, remote_id)
 );
 CREATE INDEX IF NOT EXISTS inbox_messages_account_folder_time ON inbox_messages(account_id, folder, received_at DESC, id DESC);
 CREATE INDEX IF NOT EXISTS inbox_messages_email_folder_time ON inbox_messages(account_email, folder, received_at DESC, id DESC);
 CREATE INDEX IF NOT EXISTS inbox_messages_folder_time ON inbox_messages(folder, received_at DESC, id DESC);
 CREATE INDEX IF NOT EXISTS auth_sessions_state ON auth_sessions(state);
 CREATE TABLE IF NOT EXISTS inbox_sync_state(
   account_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
   folder TEXT NOT NULL DEFAULT 'inbox',
   protocol TEXT NOT NULL DEFAULT '',
   last_sync TEXT NOT NULL DEFAULT '',
   last_error TEXT NOT NULL DEFAULT '',
   message_count INTEGER NOT NULL DEFAULT 0,
   unread_count INTEGER NOT NULL DEFAULT 0,
   PRIMARY KEY(account_id, folder)
 );
 CREATE INDEX IF NOT EXISTS inbox_sync_state_folder_sync ON inbox_sync_state(folder, last_sync DESC);
 CREATE TRIGGER IF NOT EXISTS reset_inbox_identity AFTER UPDATE OF sender ON items
 WHEN OLD.kind='account' AND OLD.sender<>NEW.sender
 BEGIN
   DELETE FROM inbox_messages WHERE account_id=OLD.id;
   DELETE FROM inbox_sync_state WHERE account_id=OLD.id;
 END;`)
	if err != nil {
		return err
	}
	// Migrate existing v3.29-v3.33 databases that lacked unread_count on inbox_sync_state.
	rows, err := db.Query("PRAGMA table_info(inbox_sync_state)")
	if err != nil {
		return err
	}
	hasUnread := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if scanErr := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); scanErr == nil && name == "unread_count" {
			hasUnread = true
		}
	}
	rows.Close()
	if !hasUnread {
		if _, err = db.Exec("ALTER TABLE inbox_sync_state ADD COLUMN unread_count INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		_, err = db.Exec(`UPDATE inbox_sync_state SET
 message_count=(SELECT count(*) FROM inbox_messages m WHERE m.account_id=inbox_sync_state.account_id AND m.folder=inbox_sync_state.folder),
 unread_count=(SELECT count(*) FROM inbox_messages m WHERE m.account_id=inbox_sync_state.account_id AND m.folder=inbox_sync_state.folder AND m.is_read=0)`)
		return err
	}
	return nil
}

func normalizeInboxFolder(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "inbox":
		return "inbox", nil
	case "junk", "spam":
		return "junk", nil
	case "sent":
		return "sent", nil
	default:
		return "", errors.New("文件夹仅支持 inbox（收件箱）、junk（垃圾箱）或 sent（已发送）")
	}
}

func inboxBodyEntropy(accountID int64, folder, remoteID, kind string) string {
	return fmt.Sprintf("MailDesk/inbox/v1/%d/%s/%s/%s", accountID, folder, kind, remoteID)
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s[:maxBytes])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func (d *desk) clearInboxTokensFor(accountIDs ...int64) {
	for _, id := range accountIDs {
		d.sendCredCache.evict(id)
	}
	d.inboxMu.Lock()
	defer d.inboxMu.Unlock()
	if len(d.inboxTokens) == 0 {
		return
	}
	for _, id := range accountIDs {
		prefix := fmt.Sprintf("%d:", id)
		for k := range d.inboxTokens {
			if strings.HasPrefix(k, prefix) {
				delete(d.inboxTokens, k)
			}
		}
	}
}

func (d *desk) inboxAPI(ctx context.Context, op string, q inboxRequest) (any, error) {
	switch op {
	case "inboxAccounts":
		return d.listInboxAccounts(q)
	case "inboxMessages":
		return d.listInboxMessages(q)
	case "inboxMessageDetail":
		return d.getInboxMessageDetail(ctx, q.MessageID, q.RefreshBody)
	case "inboxSyncOne":
		return d.syncInboxAccount(ctx, q)
	case "inboxSyncAllStart":
		return d.startInboxBatchSync(q)
	case "inboxSyncStatus":
		return d.inboxBatchStatus(), nil
	case "inboxSyncCancel":
		return d.cancelInboxBatchSync(), nil
	default:
		return nil, errors.New("不支持的收信箱操作")
	}
}

func (d *desk) inboxBatchStatus() inboxSyncSnapshot {
	d.inboxMu.Lock()
	defer d.inboxMu.Unlock()
	if d.inboxSync == nil {
		return inboxSyncSnapshot{Folder: "inbox", Concurrency: defaultInboxConcurrency, Errors: []inboxSyncError{}}
	}
	snap := d.inboxSync.snapshot
	snap.Errors = append([]inboxSyncError{}, snap.Errors...)
	return snap
}

func (d *desk) cancelInboxBatchSync() inboxSyncSnapshot {
	d.inboxMu.Lock()
	if d.inboxSync != nil && d.inboxSync.snapshot.Running {
		d.inboxSync.snapshot.Cancelled = true
		if d.inboxSync.cancel != nil {
			d.inboxSync.cancel()
		}
	}
	d.inboxMu.Unlock()
	return d.inboxBatchStatus()
}

func (d *desk) stopInboxSync(ctx context.Context) error {
	d.inboxMu.Lock()
	if d.inboxSync == nil || !d.inboxSync.snapshot.Running {
		d.inboxMu.Unlock()
		return nil
	}
	d.inboxSync.snapshot.Cancelled = true
	if d.inboxSync.cancel != nil {
		d.inboxSync.cancel()
	}
	done := d.inboxSync.done
	d.inboxMu.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *desk) listInboxAccounts(q inboxRequest) (any, error) {
	folder, err := normalizeInboxFolder(q.Folder)
	if err != nil {
		return nil, err
	}
	query := strings.TrimSpace(q.Query)
	group := strings.TrimSpace(q.Group)
	if !singleLine(query, 256) || !validLabel(group) {
		return nil, errors.New("筛选条件过长或格式不正确")
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 50
	}
	pageSize = min(pageSize, 100)

	// Capture volatile sessions in memory too.
	d.mu.Lock()
	volatileSnap := make(map[int64]sessionRow, len(d.volatile))
	for k, v := range d.volatile {
		volatileSnap[k] = v
	}
	d.mu.Unlock()

	where := " WHERE i.kind='account'"
	args := []any{}
	if group != "" {
		where += " AND i.label=?"
		args = append(args, group)
	}
	if query != "" {
		pattern := "%" + escapeLike.Replace(query) + "%"
		where += " AND (i.sender LIKE ? ESCAPE '!' OR i.label LIKE ? ESCAPE '!')"
		args = append(args, pattern, pattern)
	}
	if q.OnlyConnected {
		if len(volatileSnap) == 0 {
			where += " AND s.account_id IS NOT NULL AND s.state<>'reauth'"
		} else {
			holders := make([]string, 0, len(volatileSnap))
			for id := range volatileSnap {
				holders = append(holders, "?")
				args = append(args, id)
			}
			where += " AND ((s.account_id IS NOT NULL AND s.state<>'reauth') OR i.id IN (" + strings.Join(holders, ",") + "))"
		}
	}

	var total int
	if err = d.db.QueryRow("SELECT count(*) FROM items i LEFT JOIN auth_sessions s ON s.account_id=i.id"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	page := min(max(1, q.Page), max(1, (total+pageSize-1)/pageSize))

	sqlArgs := append([]any{folder}, args...)
	sqlArgs = append(sqlArgs, pageSize, (page-1)*pageSize)
	// Reads pre-aggregated message_count & unread_count from inbox_sync_state so
	// listing accounts stays O(pageSize) even with 100k+ cached inbox messages.
	rows, err := d.db.Query(`SELECT i.id,i.sender,i.label,
 coalesce(s.mode,''),coalesce(s.state,''),
 coalesce(st.protocol,''),coalesce(st.last_sync,''),coalesce(st.last_error,''),
 coalesce(st.message_count,0),coalesce(st.unread_count,0)
 FROM items i
 LEFT JOIN auth_sessions s ON s.account_id=i.id
 LEFT JOIN inbox_sync_state st ON st.account_id=i.id AND st.folder=?`+where+`
 ORDER BY coalesce(st.last_sync,'') DESC, coalesce(st.message_count,0) DESC, i.id ASC
 LIMIT ? OFFSET ?`, sqlArgs...)
	if err != nil {
		return nil, err
	}
	items := []inboxAccountSummary{}
	for rows.Next() {
		var a inboxAccountSummary
		if err = rows.Scan(&a.ID, &a.Email, &a.Group, &a.Mode, &a.State, &a.Protocol, &a.LastSync, &a.LastError, &a.MessageCount, &a.UnreadCount); err != nil {
			rows.Close()
			return nil, err
		}
		if v, ok := volatileSnap[a.ID]; ok && strings.EqualFold(v.Sender, a.Email) {
			a.Mode = v.Mode
			a.State = v.State
		}
		if a.State == "" {
			a.State = "none"
		}
		a.Connected = a.State != "none" && a.State != "reauth"
		items = append(items, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	var connectedTotal, totalMessages int
	_ = d.db.QueryRow("SELECT count(*) FROM auth_sessions WHERE state<>'reauth'").Scan(&connectedTotal)
	for id, v := range volatileSnap {
		if v.State != "reauth" {
			var inDB bool
			_ = d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE account_id=? AND state<>'reauth')", id).Scan(&inDB)
			if !inDB {
				connectedTotal++
			}
		}
	}
	_ = d.db.QueryRow("SELECT count(*) FROM inbox_messages WHERE folder=?", folder).Scan(&totalMessages)
	groupList, _ := readGroups(d.db)

	return map[string]any{
		"items":          items,
		"total":          total,
		"page":           page,
		"pageSize":       pageSize,
		"folder":         folder,
		"connectedTotal": connectedTotal,
		"totalMessages":  totalMessages,
		"groups":         groupList,
		"sync":           d.inboxBatchStatus(),
	}, nil
}

func (d *desk) listInboxMessages(q inboxRequest) (any, error) {
	folder, err := normalizeInboxFolder(q.Folder)
	if err != nil {
		return nil, err
	}
	query := strings.TrimSpace(q.Query)
	if !singleLine(query, 256) {
		return nil, errors.New("搜索条件过长")
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 30
	}
	pageSize = min(pageSize, 100)

	where := " WHERE folder=?"
	args := []any{folder}
	if q.AccountID > 0 {
		where += " AND account_id=?"
		args = append(args, q.AccountID)
	} else if strings.TrimSpace(q.Email) != "" {
		where += " AND account_email=?"
		args = append(args, strings.TrimSpace(q.Email))
	}
	if query != "" {
		where += " AND instr(lower(subject||' '||from_name||' '||from_email||' '||snippet||' '||account_email),lower(?))>0"
		args = append(args, query)
	}

	var total int
	if err = d.db.QueryRow("SELECT count(*) FROM inbox_messages"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	page := min(max(1, q.Page), max(1, (total+pageSize-1)/pageSize))
	sqlArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
	rows, err := d.db.Query(`SELECT id,account_id,account_email,folder,remote_id,
 from_name,from_email,to_text,subject,snippet,received_at,is_read,has_attachments,protocol,body_loaded,synced_at
 FROM inbox_messages`+where+` ORDER BY received_at DESC, id DESC LIMIT ? OFFSET ?`, sqlArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []inboxMessageSummary{}
	for rows.Next() {
		var m inboxMessageSummary
		if err = rows.Scan(&m.ID, &m.AccountID, &m.AccountEmail, &m.Folder, &m.RemoteID,
			&m.FromName, &m.FromEmail, &m.ToText, &m.Subject, &m.Snippet, &m.ReceivedAt,
			&m.IsRead, &m.HasAttachments, &m.Protocol, &m.BodyLoaded, &m.SyncedAt); err != nil {
			return nil, err
		}
		m.ExtractedCode = extractVerificationCode(m.Subject, m.Snippet)
		items = append(items, m)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"items":    items,
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
		"folder":   folder,
	}, nil
}

func (d *desk) getInboxMessageDetail(ctx context.Context, messageID int64, refreshBody bool) (inboxMessageDetail, error) {
	var detail inboxMessageDetail
	if messageID <= 0 {
		return detail, errors.New("请选择要查看的邮件")
	}
	var textBlob, htmlBlob []byte
	err := d.db.QueryRow(`SELECT id,account_id,account_email,folder,remote_id,
 from_name,from_email,to_text,subject,snippet,received_at,is_read,has_attachments,protocol,body_text,body_html,body_loaded,synced_at
 FROM inbox_messages WHERE id=?`, messageID).Scan(
		&detail.ID, &detail.AccountID, &detail.AccountEmail, &detail.Folder, &detail.RemoteID,
		&detail.FromName, &detail.FromEmail, &detail.ToText, &detail.Subject, &detail.Snippet,
		&detail.ReceivedAt, &detail.IsRead, &detail.HasAttachments, &detail.Protocol,
		&textBlob, &htmlBlob, &detail.BodyLoaded, &detail.SyncedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return detail, errors.New("邮件不存在或已被清理")
	}
	if err != nil {
		return detail, err
	}
	if detail.BodyLoaded && !refreshBody {
		if len(textBlob) > 0 {
			if plain, e := winProtect(textBlob, inboxBodyEntropy(detail.AccountID, detail.Folder, detail.RemoteID, "text"), true); e == nil {
				detail.BodyText = string(plain)
				clear(plain)
			}
		}
		if len(htmlBlob) > 0 {
			if plain, e := winProtect(htmlBlob, inboxBodyEntropy(detail.AccountID, detail.Folder, detail.RemoteID, "html"), true); e == nil {
				detail.BodyHTML = string(plain)
				clear(plain)
			}
		}
		detail.ExtractedCode = extractVerificationCode(detail.Subject, detail.BodyText+"\n"+detail.Snippet)
		return detail, nil
	}

	// Fetch live full body from the remote server and cache encrypted.
	acc := item{ID: detail.AccountID, Kind: "account", Sender: detail.AccountEmail}
	row, persist, err := d.accountLogin(acc)
	if err != nil {
		return detail, err
	}
	fetched, err := d.fetchRemoteMessageBody(ctx, acc, row, persist, detail.Folder, detail.RemoteID, detail.Protocol)
	if err != nil {
		return detail, err
	}
	detail.BodyText = truncateUTF8Bytes(fetched.BodyText, maxInboxBodyStoreBytes)
	detail.BodyHTML = truncateUTF8Bytes(fetched.BodyHTML, maxInboxBodyStoreBytes)
	if detail.BodyText == "" && detail.BodyHTML != "" {
		detail.BodyText = truncateUTF8Bytes(htmlToPlainText(detail.BodyHTML), maxInboxBodyStoreBytes)
	}
	if detail.Snippet == "" && detail.BodyText != "" {
		detail.Snippet = makeSnippet(detail.BodyText)
	}
	detail.BodyLoaded = true
	detail.SyncedAt = timestamp()
	if fetched.Protocol != "" {
		detail.Protocol = fetched.Protocol
	}
	if fetched.Subject != "" && detail.Subject == "" {
		detail.Subject = fetched.Subject
	}

	var encText, encHTML []byte
	if detail.BodyText != "" {
		encText, err = winProtect([]byte(detail.BodyText), inboxBodyEntropy(detail.AccountID, detail.Folder, detail.RemoteID, "text"), false)
		if err != nil {
			return detail, err
		}
	}
	if detail.BodyHTML != "" {
		encHTML, err = winProtect([]byte(detail.BodyHTML), inboxBodyEntropy(detail.AccountID, detail.Folder, detail.RemoteID, "html"), false)
		if err != nil {
			return detail, err
		}
	}
	_, _ = d.db.Exec(`UPDATE inbox_messages SET body_text=?,body_html=?,body_loaded=1,snippet=?,protocol=?,synced_at=? WHERE id=?`,
		encText, encHTML, detail.Snippet, detail.Protocol, detail.SyncedAt, detail.ID)
	detail.ExtractedCode = extractVerificationCode(detail.Subject, detail.BodyText+"\n"+detail.Snippet)
	return detail, nil
}

func (d *desk) syncInboxAccount(ctx context.Context, q inboxRequest) (map[string]any, error) {
	folder, err := normalizeInboxFolder(q.Folder)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 50)

	var acc item
	acc.Kind = "account"
	if q.AccountID > 0 {
		err = d.db.QueryRow("SELECT id,sender,updated,label FROM items WHERE id=? AND kind='account'", q.AccountID).Scan(&acc.ID, &acc.Sender, &acc.Updated, &acc.Label)
	} else if strings.TrimSpace(q.Email) != "" {
		err = d.db.QueryRow("SELECT id,sender,updated,label FROM items WHERE sender=? AND kind='account'", strings.TrimSpace(q.Email)).Scan(&acc.ID, &acc.Sender, &acc.Updated, &acc.Label)
	} else {
		return nil, errors.New("请指定要同步的邮箱账号")
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("未找到该邮箱账号")
	}
	if err != nil {
		return nil, err
	}
	row, persist, err := d.accountLogin(acc)
	if err != nil {
		return nil, err
	}
	protocol, fetchedCount, syncErr := d.syncSingleAccountWithRow(ctx, acc, row, persist, folder, limit)
	if syncErr != nil {
		return nil, syncErr
	}
	return map[string]any{
		"accountId": acc.ID,
		"email":     acc.Sender,
		"folder":    folder,
		"protocol":  protocol,
		"fetched":   fetchedCount,
		"syncedAt":  timestamp(),
	}, nil
}

func (d *desk) startInboxBatchSync(q inboxRequest) (inboxSyncSnapshot, error) {
	folder, err := normalizeInboxFolder(q.Folder)
	if err != nil {
		return inboxSyncSnapshot{}, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 15
	}
	limit = min(limit, 50)
	concurrency := q.Concurrency
	if concurrency <= 0 {
		concurrency = defaultInboxConcurrency
	}
	concurrency = min(concurrency, maxInboxSyncConcurrency)
	group := strings.TrimSpace(q.Group)
	if !validLabel(group) {
		return inboxSyncSnapshot{}, errors.New("分组筛选格式不正确")
	}

	d.inboxMu.Lock()
	if d.inboxSync != nil && d.inboxSync.snapshot.Running {
		snap := d.inboxSync.snapshot
		snap.Errors = append([]inboxSyncError{}, snap.Errors...)
		d.inboxMu.Unlock()
		return snap, errors.New("收信箱批量同步正在运行中，请等待完成或先停止")
	}
	d.inboxMu.Unlock()

	entries, err := d.loadAccountSessionsFiltered(context.Background(), group, q.AccountIDs)
	if err != nil {
		return inboxSyncSnapshot{}, err
	}
	filterIDs := map[int64]bool{}
	for _, id := range q.AccountIDs {
		if id > 0 {
			filterIDs[id] = true
		}
	}
	targets := make([]accountSessionEntry, 0, len(entries))
	for _, entry := range entries {
		if len(filterIDs) == 0 && (entry.Row == nil || entry.Row.State == "reauth") {
			continue
		}
		targets = append(targets, entry)
	}
	if len(targets) == 0 {
		return inboxSyncSnapshot{}, errors.New("当前没有已连接的可用邮箱可供同步")
	}

	baseCtx := context.Background()
	if d.stopping != nil {
		baseCtx = d.stopping
	}
	syncCtx, cancel := context.WithCancel(baseCtx)
	rt := &inboxSyncRuntime{
		snapshot: inboxSyncSnapshot{
			Running:     true,
			Folder:      folder,
			Concurrency: min(concurrency, len(targets)),
			Total:       len(targets),
			StartedAt:   timestamp(),
			Errors:      []inboxSyncError{},
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}

	d.inboxMu.Lock()
	if d.inboxSync != nil && d.inboxSync.snapshot.Running {
		cancel()
		d.inboxMu.Unlock()
		return d.inboxBatchStatus(), errors.New("收信箱批量同步正在运行中")
	}
	d.inboxSync = rt
	snap := rt.snapshot
	d.inboxMu.Unlock()

	go d.runInboxBatchSync(syncCtx, rt, targets, folder, limit)
	return snap, nil
}

func (d *desk) runInboxBatchSync(ctx context.Context, rt *inboxSyncRuntime, targets []accountSessionEntry, folder string, limit int) {
	defer close(rt.done)
	defer rt.cancel()

	jobs := make(chan accountSessionEntry, len(targets))
	for _, t := range targets {
		jobs <- t
	}
	close(jobs)

	workerCount := max(1, rt.snapshot.Concurrency)
	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range jobs {
				if ctx.Err() != nil {
					return
				}
				var fetched int
				var err error
				if entry.Err != nil {
					err = entry.Err
				} else {
					_, fetched, err = d.syncSingleAccountWithRow(ctx, entry.Account, entry.Row, entry.Persist, folder, limit)
				}
				d.inboxMu.Lock()
				rt.snapshot.Completed++
				if err != nil {
					rt.snapshot.Failed++
					if len(rt.snapshot.Errors) < 100 {
						rt.snapshot.Errors = append(rt.snapshot.Errors, inboxSyncError{
							AccountID: entry.Account.ID,
							Email:     entry.Account.Sender,
							Error:     err.Error(),
						})
					}
				} else {
					rt.snapshot.Succeeded++
					rt.snapshot.MessagesFetched += fetched
				}
				d.inboxMu.Unlock()
			}
		}()
	}
	wg.Wait()

	d.inboxMu.Lock()
	rt.snapshot.Running = false
	rt.snapshot.FinishedAt = timestamp()
	d.inboxMu.Unlock()
}

func (d *desk) syncSingleAccountWithRow(ctx context.Context, acc item, row *sessionRow, persist bool, folder string, limit int) (string, int, error) {
	flightKey := fmt.Sprintf("%d:%s", acc.ID, folder)
	res, err := d.syncFlight.Do(ctx, flightKey, func(syncCtx context.Context) (inboxSyncAccountResult, error) {
		var preferredProtocol string
		_ = d.db.QueryRow("SELECT protocol FROM inbox_sync_state WHERE account_id=? AND folder=?", acc.ID, folder).Scan(&preferredProtocol)

		messages, protocol, fetchErr := d.fetchRemoteMessageListWithRetry(syncCtx, acc, row, persist, folder, limit, preferredProtocol)
		now := timestamp()
		if fetchErr != nil {
			_, _ = d.db.Exec(`INSERT INTO inbox_sync_state(account_id,folder,protocol,last_sync,last_error,message_count,unread_count)
 VALUES(?,?,?,?,?,
   coalesce((SELECT count(*) FROM inbox_messages WHERE account_id=? AND folder=?),0),
   coalesce((SELECT count(*) FROM inbox_messages WHERE account_id=? AND folder=? AND is_read=0),0))
 ON CONFLICT(account_id,folder) DO UPDATE SET last_sync=excluded.last_sync,last_error=excluded.last_error`,
				acc.ID, folder, preferredProtocol, now, fetchErr.Error(), acc.ID, folder, acc.ID, folder)
			return inboxSyncAccountResult{}, fetchErr
		}

		tx, txErr := d.db.BeginTx(syncCtx, nil)
		if txErr != nil {
			return inboxSyncAccountResult{}, txErr
		}
		defer tx.Rollback()
		stmt, prepErr := tx.PrepareContext(syncCtx, `INSERT INTO inbox_messages(
 account_id,account_email,folder,remote_id,from_name,from_email,to_text,subject,snippet,received_at,is_read,has_attachments,protocol,synced_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(account_id,folder,remote_id) DO UPDATE SET
   account_email=excluded.account_email,
   from_name=CASE WHEN excluded.from_name<>'' THEN excluded.from_name ELSE inbox_messages.from_name END,
   from_email=CASE WHEN excluded.from_email<>'' THEN excluded.from_email ELSE inbox_messages.from_email END,
   to_text=CASE WHEN excluded.to_text<>'' THEN excluded.to_text ELSE inbox_messages.to_text END,
   subject=CASE WHEN excluded.subject<>'' THEN excluded.subject ELSE inbox_messages.subject END,
   snippet=CASE WHEN excluded.snippet<>'' THEN excluded.snippet ELSE inbox_messages.snippet END,
   received_at=CASE WHEN excluded.received_at<>'' THEN excluded.received_at ELSE inbox_messages.received_at END,
   is_read=excluded.is_read,
   has_attachments=excluded.has_attachments,
   protocol=excluded.protocol,
   synced_at=excluded.synced_at`)
		if prepErr != nil {
			return inboxSyncAccountResult{}, prepErr
		}
		for _, m := range messages {
			if m.RemoteID == "" {
				continue
			}
			var isRead, hasAtt int
			if m.IsRead {
				isRead = 1
			}
			if m.HasAttachments {
				hasAtt = 1
			}
			if _, txErr = stmt.ExecContext(syncCtx,
				acc.ID, acc.Sender, folder, m.RemoteID, m.FromName, m.FromEmail, m.ToText,
				m.Subject, m.Snippet, m.ReceivedAt, isRead, hasAtt, protocol, now); txErr != nil {
				stmt.Close()
				return inboxSyncAccountResult{}, txErr
			}
		}
		stmt.Close()
		var totalCount, unreadCount int
		_ = tx.QueryRowContext(syncCtx, "SELECT count(*),coalesce(sum(CASE WHEN is_read=0 THEN 1 ELSE 0 END),0) FROM inbox_messages WHERE account_id=? AND folder=?", acc.ID, folder).Scan(&totalCount, &unreadCount)
		if _, txErr = tx.ExecContext(syncCtx, `INSERT INTO inbox_sync_state(account_id,folder,protocol,last_sync,last_error,message_count,unread_count)
 VALUES(?,?,?,?,'',?,?)
 ON CONFLICT(account_id,folder) DO UPDATE SET protocol=excluded.protocol,last_sync=excluded.last_sync,last_error='',message_count=excluded.message_count,unread_count=excluded.unread_count`,
			acc.ID, folder, protocol, now, totalCount, unreadCount); txErr != nil {
			return inboxSyncAccountResult{}, txErr
		}
		if txErr = tx.Commit(); txErr != nil {
			return inboxSyncAccountResult{}, txErr
		}
		return inboxSyncAccountResult{protocol: protocol, fetched: len(messages)}, nil
	})
	return res.protocol, res.fetched, err
}

func transientInboxError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "连接") || strings.Contains(msg, "HTTP 5") || strings.Contains(msg, "握手失败") || strings.Contains(msg, "不可用")
}

func (d *desk) fetchRemoteMessageListWithRetry(ctx context.Context, acc item, row *sessionRow, persist bool, folder string, limit int, preferred string) ([]fetchedInboxMessage, string, error) {
	msgs, proto, err := d.fetchRemoteMessageList(ctx, acc, row, persist, folder, limit, preferred)
	if err == nil || !transientInboxError(err) || ctx.Err() != nil {
		return msgs, proto, err
	}
	timer := time.NewTimer(350 * time.Millisecond)
	select {
	case <-timer.C:
	case <-ctx.Done():
		timer.Stop()
		return nil, "", ctx.Err()
	}
	return d.fetchRemoteMessageList(ctx, acc, row, persist, folder, limit, preferred)
}

// Protocol orchestration: Outlook REST -> Microsoft Graph -> IMAP XOAUTH2 -> IMAP LOGIN

func (d *desk) acquireReadToken(ctx context.Context, acc item, row *sessionRow, persist bool, scopeKind, scope string) (string, error) {
	cacheKey := fmt.Sprintf("%d:%s", acc.ID, scopeKind)
	d.inboxMu.Lock()
	if cached, ok := d.inboxTokens[cacheKey]; ok && cached.token != "" && cached.expires.After(time.Now().Add(45*time.Second)) {
		d.inboxMu.Unlock()
		return cached.token, nil
	}
	d.inboxMu.Unlock()

	return d.tokenFlight.Do(ctx, cacheKey, func(flightCtx context.Context) (string, error) {
		d.inboxMu.Lock()
		if cached, ok := d.inboxTokens[cacheKey]; ok && cached.token != "" && cached.expires.After(time.Now().Add(45*time.Second)) {
			d.inboxMu.Unlock()
			return cached.token, nil
		}
		d.inboxMu.Unlock()

		if row == nil || row.Content.External == nil || row.Content.External.Refresh == "" {
			return "", errors.New("缺少可刷新令牌")
		}
		ext := row.Content.External
		form := url.Values{
			"client_id":     {row.Client},
			"grant_type":    {"refresh_token"},
			"refresh_token": {ext.Refresh},
			"scope":         {scope},
		}
		resp, err := tokenRequest(flightCtx, d.identityTransport, row.Tenant, form)
		if err != nil {
			return "", err
		}
		seconds, _ := strconv.ParseInt(string(resp.Expiry), 10, 64)
		exp := time.Now().Add(time.Duration(seconds) * time.Second)
		d.inboxMu.Lock()
		if d.inboxTokens == nil {
			d.inboxTokens = map[string]inboxCachedToken{}
		}
		// Keep memory bounded across thousands of accounts.
		if len(d.inboxTokens) > 512 {
			now := time.Now()
			for k, v := range d.inboxTokens {
				if !v.expires.After(now.Add(45 * time.Second)) {
					delete(d.inboxTokens, k)
				}
			}
		}
		d.inboxTokens[cacheKey] = inboxCachedToken{token: resp.Access, expires: exp}
		d.inboxMu.Unlock()

		// Persist rotated refresh token silently if Microsoft issued a new one.
		if resp.Refresh != "" && resp.Refresh != ext.Refresh {
			d.saveRotatedRefreshToken(flightCtx, acc, *row, persist, resp.Refresh)
		}
		return resp.Access, nil
	})
}

func (d *desk) saveRotatedRefreshToken(ctx context.Context, acc item, prior sessionRow, persist bool, newRefresh string) {
	if prior.Content.External == nil || newRefresh == "" {
		return
	}
	next := prior
	extCopy := *prior.Content.External
	extCopy.Refresh = newRefresh
	next.Content.External = &extCopy
	if acc.Updated == "" {
		_ = d.db.QueryRow("SELECT updated FROM items WHERE id=? AND kind='account'", acc.ID).Scan(&acc.Updated)
	}
	if acc.Updated == "" {
		return
	}
	_, _, _ = d.replaceAuthorization(ctx, acc, prior, persist, next, false)
}

func (d *desk) buildIMAPConfig(host string, port int, username, password, accessToken string, sendID bool) imapAuthConfig {
	cfg := imapAuthConfig{
		Host:        host,
		Port:        port,
		Username:    username,
		Password:    password,
		AccessToken: accessToken,
		SendID:      sendID,
		Dial:        d.imapDial,
	}
	if d.imapHostOverride != "" {
		cfg.Host = d.imapHostOverride
	}
	if d.imapPortOverride > 0 {
		cfg.Port = d.imapPortOverride
	}
	if d.imapRoots != nil {
		cfg.TLSConfig = tlsConfigRoots{roots: d.imapRoots, serverName: cfg.Host}.build()
	}
	return cfg
}

type tlsConfigRoots struct {
	roots      *x509.CertPool
	serverName string
}

func (t tlsConfigRoots) build() *tls.Config {
	return &tls.Config{ServerName: t.serverName, MinVersion: tls.VersionTLS12, RootCAs: t.roots}
}

func (d *desk) protocolOrderFor(row *sessionRow, preferred string) []string {
	if row.Mode == "smtp" {
		return []string{"imap-login"}
	}
	base := []string{"outlook", "imap-xoauth2", "graph"}
	if row.Content.External != nil && row.Content.External.Transport != "outlook" {
		base = []string{"graph", "outlook", "imap-xoauth2"}
	}
	if preferred == "" {
		return base
	}
	ordered := []string{preferred}
	for _, p := range base {
		if p != preferred {
			ordered = append(ordered, p)
		}
	}
	return ordered
}

func (d *desk) fetchRemoteMessageList(ctx context.Context, acc item, row *sessionRow, persist bool, folder string, limit int, preferred string) ([]fetchedInboxMessage, string, error) {
	if row == nil {
		return nil, "", errors.New("该邮箱未连接授权或 SMTP，请先在邮箱管理连接")
	}
	if row.State == "reauth" {
		return nil, "", errors.New("该邮箱授权已失效，请在邮箱管理重新授权")
	}
	if row.Mode == "smtp" {
		if row.Content.SMTP == nil {
			return nil, "", errors.New("SMTP 配置不可用")
		}
		q, err := validateSMTP(*row.Content.SMTP)
		if err != nil {
			return nil, "", err
		}
		host, port, sendID, ok := imapServerForSMTP(q)
		if !ok {
			return nil, "", errors.New("无法从当前 SMTP 服务器推断 IMAP 地址")
		}
		cfg := d.buildIMAPConfig(host, port, q.Username, q.Password, "", sendID)
		release, acqErr := d.hostPool.Acquire(ctx, host)
		if acqErr != nil {
			return nil, "imap-login", acqErr
		}
		defer release()
		msgs, err := fetchIMAPList(ctx, cfg, folder, limit, "imap-login")
		return msgs, "imap-login", err
	}
	if row.Content.External != nil {
		ext := row.Content.External
		if ext.Refresh == "" {
			if !ext.Expires.After(time.Now().Add(5 * time.Second)) {
				return nil, "", errors.New("Access Token 已过期，请重新导入")
			}
			if ext.Transport == "outlook" {
				msgs, err := fetchOutlookRESTList(ctx, d.transport, ext.Token, folder, limit)
				return msgs, "outlook", err
			}
			msgs, err := fetchGraphList(ctx, d.transport, ext.Token, folder, limit)
			return msgs, "graph", err
		}
		var lastErr error
		for _, proto := range d.protocolOrderFor(row, preferred) {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			switch proto {
			case "outlook":
				tok, err := d.acquireReadToken(ctx, acc, row, persist, "outlook-read", outlookReadScopes)
				if err != nil {
					lastErr = err
					continue
				}
				msgs, err := fetchOutlookRESTList(ctx, d.transport, tok, folder, limit)
				if err == nil {
					return msgs, "outlook", nil
				}
				lastErr = err
			case "graph":
				tok, err := d.acquireReadToken(ctx, acc, row, persist, "graph-read", graphReadScopes)
				if err != nil {
					lastErr = err
					continue
				}
				msgs, err := fetchGraphList(ctx, d.transport, tok, folder, limit)
				if err == nil {
					return msgs, "graph", nil
				}
				lastErr = err
			case "imap-xoauth2":
				tok, err := d.acquireReadToken(ctx, acc, row, persist, "imap-oauth", imapOAuthScopes)
				if err != nil {
					lastErr = err
					continue
				}
				cfg := d.buildIMAPConfig(outlookIMAPHost, outlookIMAPPort, acc.Sender, "", tok, false)
				release, acqErr := d.hostPool.Acquire(ctx, outlookIMAPHost)
				if acqErr != nil {
					lastErr = acqErr
					continue
				}
				msgs, err := fetchIMAPList(ctx, cfg, folder, limit, "imap-xoauth2")
				release()
				if err == nil {
					return msgs, "imap-xoauth2", nil
				}
				lastErr = err
			}
		}
		if lastErr != nil {
			return nil, "", lastErr
		}
		return nil, "", errors.New("收信同步失败，请检查邮箱授权权限")
	}
	if row.Mode == "msal" && len(row.Content.SDK) > 0 && d.sessionLogin != nil {
		if acc.Updated == "" {
			_ = d.db.QueryRow("SELECT updated FROM items WHERE id=? AND kind='account'", acc.ID).Scan(&acc.Updated)
		}
		fresh, err := d.renewAuthorization(ctx, acc, *row, persist)
		if err != nil {
			return nil, "", err
		}
		msgs, err := fetchGraphList(ctx, d.transport, fresh.Token, folder, limit)
		if err != nil {
			return nil, "", errors.New("网页登录缓存未包含 Mail.Read 收信权限，请改用含收信权限的 Refresh Token 或 SMTP 授权码")
		}
		return msgs, "graph", nil
	}
	return nil, "", errors.New("该邮箱缺少可用于收信的授权凭据")
}

func (d *desk) fetchRemoteMessageBody(ctx context.Context, acc item, row *sessionRow, persist bool, folder, remoteID, protocol string) (fetchedInboxMessage, error) {
	if row == nil || row.State == "reauth" {
		return fetchedInboxMessage{}, errors.New("该邮箱未连接或授权已失效，无法拉取邮件正文")
	}
	if row.Mode == "smtp" {
		if row.Content.SMTP == nil {
			return fetchedInboxMessage{}, errors.New("SMTP 配置不可用")
		}
		q, err := validateSMTP(*row.Content.SMTP)
		if err != nil {
			return fetchedInboxMessage{}, err
		}
		host, port, sendID, ok := imapServerForSMTP(q)
		if !ok {
			return fetchedInboxMessage{}, errors.New("无法推断 IMAP 服务器地址")
		}
		cfg := d.buildIMAPConfig(host, port, q.Username, q.Password, "", sendID)
		release, acqErr := d.hostPool.Acquire(ctx, host)
		if acqErr != nil {
			return fetchedInboxMessage{}, acqErr
		}
		defer release()
		return fetchIMAPMessageBody(ctx, cfg, folder, remoteID, "imap-login")
	}
	if row.Content.External != nil {
		ext := row.Content.External
		if ext.Refresh == "" {
			if protocol == "outlook" || ext.Transport == "outlook" {
				return fetchOutlookRESTDetail(ctx, d.transport, ext.Token, remoteID)
			}
			return fetchGraphDetail(ctx, d.transport, ext.Token, remoteID)
		}
		switch protocol {
		case "outlook":
			tok, err := d.acquireReadToken(ctx, acc, row, persist, "outlook-read", outlookReadScopes)
			if err != nil {
				return fetchedInboxMessage{}, err
			}
			return fetchOutlookRESTDetail(ctx, d.transport, tok, remoteID)
		case "imap-xoauth2":
			tok, err := d.acquireReadToken(ctx, acc, row, persist, "imap-oauth", imapOAuthScopes)
			if err != nil {
				return fetchedInboxMessage{}, err
			}
			cfg := d.buildIMAPConfig(outlookIMAPHost, outlookIMAPPort, acc.Sender, "", tok, false)
			release, acqErr := d.hostPool.Acquire(ctx, outlookIMAPHost)
			if acqErr != nil {
				return fetchedInboxMessage{}, acqErr
			}
			defer release()
			return fetchIMAPMessageBody(ctx, cfg, folder, remoteID, "imap-xoauth2")
		default:
			tok, err := d.acquireReadToken(ctx, acc, row, persist, "graph-read", graphReadScopes)
			if err != nil {
				return fetchedInboxMessage{}, err
			}
			return fetchGraphDetail(ctx, d.transport, tok, remoteID)
		}
	}
	if row.Mode == "msal" && len(row.Content.SDK) > 0 && d.sessionLogin != nil {
		if acc.Updated == "" {
			_ = d.db.QueryRow("SELECT updated FROM items WHERE id=? AND kind='account'", acc.ID).Scan(&acc.Updated)
		}
		fresh, err := d.renewAuthorization(ctx, acc, *row, persist)
		if err != nil {
			return fetchedInboxMessage{}, err
		}
		return fetchGraphDetail(ctx, d.transport, fresh.Token, remoteID)
	}
	return fetchedInboxMessage{}, errors.New("该邮箱不支持拉取邮件正文")
}

// Outlook REST v2.0 & Microsoft Graph v1.0 JSON readers

func outlookFolderSegment(folder string) string {
	switch folder {
	case "junk":
		return "JunkEmail"
	case "sent":
		return "SentItems"
	default:
		return "Inbox"
	}
}

func graphFolderSegment(folder string) string {
	switch folder {
	case "junk":
		return "junkemail"
	case "sent":
		return "sentitems"
	default:
		return "inbox"
	}
}

func inboxHTTPGetJSON(ctx context.Context, transport http.RoundTripper, endpoint, token string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	c := http.Client{
		Transport:     transport,
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("连接微软收信接口失败，请检查网络")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return fmt.Errorf("微软收信接口拒绝访问（HTTP %d），可能缺少 Mail.Read 权限", res.StatusCode)
	}
	if res.StatusCode == http.StatusTooManyRequests {
		return errors.New("微软接口限流（429），请降低并发数后稍后再试")
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("微软收信接口返回异常状态（HTTP %d）", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20+1))
	if err != nil || len(raw) > 4<<20 {
		return errors.New("收信接口返回内容过大或不完整")
	}
	if json.Unmarshal(raw, dest) != nil {
		return errors.New("收信接口返回格式异常")
	}
	return nil
}

type outlookMessageJSON struct {
	ID               string `json:"Id"`
	Subject          string `json:"Subject"`
	BodyPreview      string `json:"BodyPreview"`
	ReceivedDateTime string `json:"ReceivedDateTime"`
	IsRead           bool   `json:"IsRead"`
	HasAttachments   bool   `json:"HasAttachments"`
	From             *struct {
		EmailAddress struct {
			Name    string `json:"Name"`
			Address string `json:"Address"`
		} `json:"EmailAddress"`
	} `json:"From"`
	ToRecipients []struct {
		EmailAddress struct {
			Name    string `json:"Name"`
			Address string `json:"Address"`
		} `json:"EmailAddress"`
	} `json:"ToRecipients"`
	Body *struct {
		ContentType string `json:"ContentType"`
		Content     string `json:"Content"`
	} `json:"Body"`
}

func convertOutlookMessage(m outlookMessageJSON, withBody bool) fetchedInboxMessage {
	out := fetchedInboxMessage{
		RemoteID:       m.ID,
		Subject:        sanitizeUTF8(m.Subject),
		Snippet:        makeSnippet(sanitizeUTF8(m.BodyPreview)),
		ReceivedAt:     normalizeISO8601(m.ReceivedDateTime),
		IsRead:         m.IsRead,
		HasAttachments: m.HasAttachments,
		Protocol:       "outlook",
	}
	if m.From != nil {
		out.FromName = sanitizeUTF8(m.From.EmailAddress.Name)
		out.FromEmail = strings.TrimSpace(m.From.EmailAddress.Address)
	}
	if len(m.ToRecipients) > 0 {
		addrs := make([]string, 0, len(m.ToRecipients))
		for _, r := range m.ToRecipients {
			if addr := strings.TrimSpace(r.EmailAddress.Address); addr != "" {
				addrs = append(addrs, addr)
			}
		}
		out.ToText = strings.Join(addrs, ", ")
	}
	if withBody && m.Body != nil {
		out.BodyLoaded = true
		if strings.EqualFold(m.Body.ContentType, "HTML") {
			out.BodyHTML = sanitizeUTF8(m.Body.Content)
			out.BodyText = htmlToPlainText(out.BodyHTML)
		} else {
			out.BodyText = sanitizeUTF8(m.Body.Content)
		}
		if out.Snippet == "" && out.BodyText != "" {
			out.Snippet = makeSnippet(out.BodyText)
		}
	}
	return out
}

func fetchOutlookRESTList(ctx context.Context, transport http.RoundTripper, token, folder string, limit int) ([]fetchedInboxMessage, error) {
	endpoint := fmt.Sprintf("https://outlook.office.com/api/v2.0/me/mailfolders/%s/messages?$top=%d&$orderby=ReceivedDateTime%%20desc&$select=Id,Subject,From,ToRecipients,ReceivedDateTime,IsRead,HasAttachments,BodyPreview",
		outlookFolderSegment(folder), limit)
	var resp struct {
		Value []outlookMessageJSON `json:"value"`
	}
	if err := inboxHTTPGetJSON(ctx, transport, endpoint, token, &resp); err != nil {
		return nil, err
	}
	out := make([]fetchedInboxMessage, 0, len(resp.Value))
	for _, m := range resp.Value {
		out = append(out, convertOutlookMessage(m, false))
	}
	return out, nil
}

func fetchOutlookRESTDetail(ctx context.Context, transport http.RoundTripper, token, remoteID string) (fetchedInboxMessage, error) {
	endpoint := fmt.Sprintf("https://outlook.office.com/api/v2.0/me/messages/%s?$select=Id,Subject,From,ToRecipients,ReceivedDateTime,IsRead,HasAttachments,BodyPreview,Body",
		url.PathEscape(remoteID))
	var resp outlookMessageJSON
	if err := inboxHTTPGetJSON(ctx, transport, endpoint, token, &resp); err != nil {
		return fetchedInboxMessage{}, err
	}
	return convertOutlookMessage(resp, true), nil
}

type graphMessageJSON struct {
	ID               string `json:"id"`
	Subject          string `json:"subject"`
	BodyPreview      string `json:"bodyPreview"`
	ReceivedDateTime string `json:"receivedDateTime"`
	IsRead           bool   `json:"isRead"`
	HasAttachments   bool   `json:"hasAttachments"`
	From             *struct {
		EmailAddress struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		} `json:"emailAddress"`
	} `json:"from"`
	ToRecipients []struct {
		EmailAddress struct {
			Name    string `json:"name"`
			Address string `json:"address"`
		} `json:"emailAddress"`
	} `json:"toRecipients"`
	Body *struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

func convertGraphMessage(m graphMessageJSON, withBody bool) fetchedInboxMessage {
	out := fetchedInboxMessage{
		RemoteID:       m.ID,
		Subject:        sanitizeUTF8(m.Subject),
		Snippet:        makeSnippet(sanitizeUTF8(m.BodyPreview)),
		ReceivedAt:     normalizeISO8601(m.ReceivedDateTime),
		IsRead:         m.IsRead,
		HasAttachments: m.HasAttachments,
		Protocol:       "graph",
	}
	if m.From != nil {
		out.FromName = sanitizeUTF8(m.From.EmailAddress.Name)
		out.FromEmail = strings.TrimSpace(m.From.EmailAddress.Address)
	}
	if len(m.ToRecipients) > 0 {
		addrs := make([]string, 0, len(m.ToRecipients))
		for _, r := range m.ToRecipients {
			if addr := strings.TrimSpace(r.EmailAddress.Address); addr != "" {
				addrs = append(addrs, addr)
			}
		}
		out.ToText = strings.Join(addrs, ", ")
	}
	if withBody && m.Body != nil {
		out.BodyLoaded = true
		if strings.EqualFold(m.Body.ContentType, "html") {
			out.BodyHTML = sanitizeUTF8(m.Body.Content)
			out.BodyText = htmlToPlainText(out.BodyHTML)
		} else {
			out.BodyText = sanitizeUTF8(m.Body.Content)
		}
		if out.Snippet == "" && out.BodyText != "" {
			out.Snippet = makeSnippet(out.BodyText)
		}
	}
	return out
}

func fetchGraphList(ctx context.Context, transport http.RoundTripper, token, folder string, limit int) ([]fetchedInboxMessage, error) {
	endpoint := fmt.Sprintf("https://graph.microsoft.com/v1.0/me/mailFolders/%s/messages?$top=%d&$orderby=receivedDateTime%%20desc&$select=id,subject,from,toRecipients,receivedDateTime,isRead,hasAttachments,bodyPreview",
		graphFolderSegment(folder), limit)
	var resp struct {
		Value []graphMessageJSON `json:"value"`
	}
	if err := inboxHTTPGetJSON(ctx, transport, endpoint, token, &resp); err != nil {
		return nil, err
	}
	out := make([]fetchedInboxMessage, 0, len(resp.Value))
	for _, m := range resp.Value {
		out = append(out, convertGraphMessage(m, false))
	}
	return out, nil
}

func fetchGraphDetail(ctx context.Context, transport http.RoundTripper, token, remoteID string) (fetchedInboxMessage, error) {
	endpoint := fmt.Sprintf("https://graph.microsoft.com/v1.0/me/messages/%s?$select=id,subject,from,toRecipients,receivedDateTime,isRead,hasAttachments,bodyPreview,body",
		url.PathEscape(remoteID))
	var resp graphMessageJSON
	if err := inboxHTTPGetJSON(ctx, transport, endpoint, token, &resp); err != nil {
		return fetchedInboxMessage{}, err
	}
	return convertGraphMessage(resp, true), nil
}

func normalizeISO8601(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Now().UTC().Format(time.RFC3339)
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return raw
}

// Verification code extractor for quick copy in Inbox UI and /v1/inbox/latest API.

var (
	codeKeywordCNRe = regexp.MustCompile(`(?:验证码|校验码|动态码|安全码|安全代码|登录码|激活码)[^\dA-Za-z]{0,16}([0-9]{4,8})`)
	codeKeywordENRe = regexp.MustCompile(`(?i)(?:verification|security|login|sign[- ]?in|one[- ]?time|auth(?:entication)?|confirm(?:ation)?|reset|pass|otp)\s*(?:code|pin|number)?\s*(?:is|:|：)?[^\dA-Za-z]{0,12}([0-9]{4,8})\b`)
	codeShortENRe   = regexp.MustCompile(`(?i)\b(?:code|otp|pin)\s*(?:is|:|：)\s*([0-9]{4,8})\b`)
	codeSixDigitRe  = regexp.MustCompile(`\b([0-9]{6})\b`)
	codeHintRe      = regexp.MustCompile(`(?i)(验证码|校验码|动态码|安全码|verify|verification|security code|one-time|otp|passcode|confirm|登录|重置|密码)`)
)

func extractVerificationCode(subject, text string) string {
	combined := strings.TrimSpace(subject + "\n" + text)
	if combined == "" {
		return ""
	}
	for _, re := range []*regexp.Regexp{codeKeywordCNRe, codeKeywordENRe, codeShortENRe} {
		if m := re.FindStringSubmatch(combined); len(m) > 1 {
			return m[1]
		}
	}
	if codeHintRe.MatchString(combined) {
		if m := codeSixDigitRe.FindStringSubmatch(subject); len(m) > 1 {
			return m[1]
		}
		if len([]rune(combined)) <= 2000 {
			if m := codeSixDigitRe.FindStringSubmatch(combined); len(m) > 1 {
				return m[1]
			}
		}
	}
	return ""
}
