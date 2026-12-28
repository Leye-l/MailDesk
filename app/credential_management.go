package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ImportOptions is explicit because the previous import API always persisted
// verified credentials. An omitted object keeps that behavior for old clients.
type credentialImportOptions struct {
	Remember       bool
	Group          string
	UpdateExisting bool
	RunID          string
}

var errManagedAccountChanged = errors.New("邮箱已在其他窗口更改或删除，请刷新列表后重试")

func (d *desk) managedAccount(i item) (item, error) {
	if i.ID <= 0 || i.Updated == "" || !address(i.Sender) || (i.Kind != "" && i.Kind != "account") {
		return item{}, errManagedAccountChanged
	}
	var current item
	current.ID, current.Kind = i.ID, "account"
	err := d.db.QueryRow("SELECT sender,label,updated FROM items WHERE kind='account' AND id=?", i.ID).Scan(&current.Sender, &current.Label, &current.Updated)
	if errors.Is(err, sql.ErrNoRows) {
		return item{}, errManagedAccountChanged
	}
	if err != nil {
		return item{}, err
	}
	if !strings.EqualFold(i.Sender, current.Sender) || i.Updated != current.Updated {
		return item{}, errManagedAccountChanged
	}
	return current, nil
}

func (d *desk) accountLogin(i item) (*sessionRow, bool, error) {
	app, err := readClientID(d.db)
	if err != nil {
		return nil, false, err
	}
	tenant, err := readDirectory(d.db)
	if err != nil {
		return nil, false, err
	}
	app, tenant, err = d.storedRegistration(i.ID, i.Sender, app, tenant)
	if err != nil {
		return nil, false, err
	}
	row, err := d.loadLogin(i.ID, app, tenant, i.Sender)
	if err != nil {
		return nil, false, err
	}
	var persist bool
	if err = d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE account_id=?)", i.ID).Scan(&persist); err != nil {
		return nil, false, err
	}
	return row, persist, nil
}

func (d *desk) credentialInfo(i item) (any, error) {
	current, err := d.managedAccount(i)
	if err != nil {
		return nil, err
	}
	info, err := d.sessionInfo(current)
	if err != nil {
		return nil, err
	}
	row, _, err := d.accountLogin(current)
	if err != nil {
		return nil, err
	}
	return managedCredentialMetadata(current, row, info), nil
}

// Metadata is an explicit allowlist. A successful commit builds its receipt
// from the committed snapshot, never a second CAS lookup that could race with
// a later edit and incorrectly turn a completed refresh into a failure.
func managedCredentialMetadata(current item, row *sessionRow, info loginInfo) map[string]any {
	if row != nil {
		info = authorizationInfo(row, info.Persisted)
	}
	result := map[string]any{"id": current.ID, "sender": current.Sender, "client": "", "tenant": "common", "mode": info.Mode, "state": info.State, "expires": info.Expires, "persisted": info.Persisted, "updated": info.Updated, "accountUpdated": current.Updated, "refreshable": false, "transport": "graph"}
	result["renewable"], result["autoRenew"], result["tokenExpires"] = info.Renewable, info.AutoRenew, info.TokenExpires
	result["retention"], result["retentionLabel"] = info.Retention, info.RetentionLabel
	result["lastRenewCheck"], result["nextRenewCheck"], result["renewState"], result["transient"] = info.LastRenewCheck, info.NextRenewCheck, info.RenewState, info.Transient
	if row != nil {
		result["client"], result["tenant"], result["refreshable"] = row.Client, row.Tenant, info.Renewable
		if row.Mode == "smtp" {
			result["transport"] = "smtp"
		}
		if row.Content.External != nil {
			result["refreshable"] = row.Content.External.Refresh != ""
			result["transport"] = row.Content.External.Transport
		}
	}
	return result
}

func committedCredentialMetadata(current item, s externalSession, persist bool) map[string]any {
	row := managedExternal(s)
	row.Updated = current.Updated
	return managedCredentialMetadata(current, &row, loginInfo{
		State: "remembered", Mode: s.Mode, Expires: s.Expires.UTC().Format(time.RFC3339Nano),
		Persisted: persist, Updated: current.Updated,
	})
}

// A verified replacement, account revision and check timestamp publish together.
// The old persistent and volatile credential are untouched if any step fails.
func (d *desk) commitManagedLogin(ctx context.Context, existing item, row sessionRow, persist bool, group *string) (item, error) {
	if err := ctx.Err(); err != nil {
		return item{}, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return item{}, err
	}
	defer tx.Rollback()
	current := existing
	now := timestamp()
	if existing.ID > 0 {
		var match bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND id=? AND sender=? AND updated=?)", existing.ID, existing.Sender, existing.Updated).Scan(&match); err != nil {
			return item{}, err
		}
		if !match {
			return item{}, errManagedAccountChanged
		}
		current.Updated = nextRevision(existing.Updated)
		now = current.Updated
		if group != nil {
			current.Label = *group
		}
		out, e := tx.ExecContext(ctx, "UPDATE items SET updated=?,label=? WHERE kind='account' AND id=? AND sender=? AND updated=?", current.Updated, current.Label, existing.ID, existing.Sender, existing.Updated)
		if e != nil {
			return item{}, e
		}
		if e = changed(out); e != nil {
			return item{}, e
		}
	} else {
		label := ""
		if group != nil {
			label = *group
		}
		out, e := tx.ExecContext(ctx, "INSERT INTO items(kind,sender,label,updated) VALUES('account',?,?,?)", row.Sender, label, now)
		if e != nil {
			return item{}, e
		}
		id, e := out.LastInsertId()
		if e != nil {
			return item{}, e
		}
		current = item{ID: id, Kind: "account", Sender: row.Sender, Label: label, Updated: now}
	}
	raw, err := json.Marshal(row.Content)
	if err != nil {
		return item{}, errors.New("整理本机授权失败")
	}
	defer clear(raw)
	if len(raw) > 160<<10 {
		return item{}, errors.New("授权缓存过大，请重新授权")
	}
	sealed, err := winProtect(raw, loginEntropy(current.ID, row.Client, row.Tenant, current.Sender), false)
	if err != nil {
		return item{}, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE account_id=?", current.ID); err != nil {
		return item{}, err
	}
	if persist {
		_, err = tx.ExecContext(ctx, "INSERT INTO auth_sessions(account_id,client,tenant,mode,state,expires,updated,payload) VALUES(?,?,?,?,'remembered',?,?,?)", current.ID, row.Client, row.Tenant, row.Mode, row.Content.Expires.UTC().Format(time.RFC3339Nano), now, sealed)
		if err != nil {
			return item{}, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account_details(account_id,client,last_check) VALUES(?,?,?) ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check`, current.ID, appIdentity(row.Client, row.Tenant), now)
	if err != nil {
		return item{}, err
	}
	if err = tx.Commit(); err != nil {
		return item{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.volatile == nil {
		d.volatile = map[int64]sessionRow{}
	}
	delete(d.volatile, current.ID)
	if !persist {
		row.Sender, row.State, row.Updated = current.Sender, "remembered", now
		d.volatile[current.ID] = row
	}
	return current, nil
}

func managedExternal(s externalSession) sessionRow {
	return sessionRow{Client: s.Client, Tenant: s.Tenant, Sender: s.Sender, Mode: s.Mode, State: "remembered", Content: savedLogin{External: &s, Expires: s.Expires}}
}

func (d *desk) updateCredential(ctx context.Context, i item, q credentialInput, remember bool) (any, error) {
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	current, err := d.managedAccount(i)
	if err != nil {
		return nil, err
	}
	old, _, err := d.accountLogin(current)
	if err != nil {
		return nil, err
	}
	q.Mode, q.Sender = "refresh", current.Sender
	q.Client = strings.ToLower(strings.TrimSpace(q.Client))
	q.Tenant, err = directory(q.Tenant)
	if err != nil {
		return nil, err
	}
	if q.RefreshToken == "" {
		if old == nil || old.Content.External == nil || old.Content.External.Refresh == "" || old.Client != q.Client || old.Tenant != q.Tenant {
			return nil, errors.New("首次设置或变更客户端、租户后，请填写新的 Refresh Token")
		}
		q.RefreshToken = old.Content.External.Refresh
		q.Transport = old.Content.External.Transport
	}
	s, err := externalIdentity(ctx, d.identityTransport, q)
	if err != nil {
		return nil, err
	}
	saved, err := d.commitManagedLogin(ctx, current, managedExternal(s), remember, nil)
	if err != nil {
		return nil, err
	}
	d.clearInboxTokensFor(saved.ID)
	return committedCredentialMetadata(saved, s, remember), nil
}

type refreshFailure struct {
	ID     int64  `json:"id"`
	Sender string `json:"sender"`
	Reason string `json:"reason"`
}
type refreshReport struct {
	Refreshed int              `json:"refreshed"`
	Failed    []refreshFailure `json:"failed"`
	Results   []map[string]any `json:"results"`
}

func (d *desk) refreshLogins(ctx context.Context, rows []item) (any, error) {
	if len(rows) == 0 || len(rows) > maxCredentialRows {
		return nil, errors.New("请选择 1 到 100 个邮箱刷新令牌")
	}
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	seen := map[int64]bool{}
	for _, i := range rows {
		if seen[i.ID] {
			return nil, errors.New("邮箱选择重复，请刷新列表")
		}
		seen[i.ID] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	type checked struct {
		result map[string]any
		err    error
	}
	checkedRows := make([]checked, len(rows))
	queued := runCredentialWorkers(ctx, len(rows), func(idx int) {
		checkedRows[idx].result, checkedRows[idx].err = d.refreshManagedLogin(ctx, rows[idx])
	})
	for idx := queued; idx < len(rows); idx++ {
		checkedRows[idx].err = ctx.Err()
	}
	report := refreshReport{Failed: []refreshFailure{}, Results: []map[string]any{}}
	for idx, r := range checkedRows {
		if r.err != nil {
			reason := r.err.Error()
			if errors.Is(r.err, context.Canceled) || errors.Is(r.err, context.DeadlineExceeded) {
				reason = "刷新已取消或超时，此项未更新；已完成项仍保留"
			}
			report.Failed = append(report.Failed, refreshFailure{ID: rows[idx].ID, Sender: rows[idx].Sender, Reason: reason})
		} else {
			report.Refreshed++
			report.Results = append(report.Results, r.result)
		}
	}
	return report, nil
}

func (d *desk) refreshManagedLogin(ctx context.Context, i item) (map[string]any, error) {
	current, err := d.managedAccount(i)
	if err != nil {
		return nil, err
	}
	prior, persist, err := d.accountLogin(current)
	if err != nil {
		return nil, err
	}
	if prior == nil {
		return nil, errors.New("此邮箱没有本机授权，请先导入 Refresh Token 或登录")
	}
	if prior.Mode == "smtp" {
		return nil, errors.New("SMTP 授权码无需刷新令牌，请使用 SMTP 设置核对连接")
	}
	if !renewableAuthorization(prior) {
		return nil, errors.New("此授权没有 Refresh Token 或微软官方登录缓存，请重新授权")
	}
	fresh, err := d.renewAuthorization(ctx, current, *prior, persist, true)
	if err != nil {
		return nil, err
	}
	current.Updated = fresh.AccountUpdated
	return managedCredentialMetadata(current, fresh, authorizationInfo(fresh, persist)), nil
}

func (d *desk) importCredentialsWith(ctx context.Context, text, tenant string, options *credentialImportOptions) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("请粘贴或选择包含凭据的文本")
	}
	if len(text) > 2<<20 || !utf8.ValidString(text) {
		return nil, errors.New("凭据文本须为不超过 2 MiB 的 UTF-8")
	}
	opt := credentialImportOptions{Remember: true, UpdateExisting: true}
	if options != nil {
		opt = *options
	}
	opt.Group = strings.TrimSpace(opt.Group)
	if !validLabel(opt.Group) {
		return nil, errors.New("分组名过长或格式不正确")
	}
	if err := d.beginCredentialImport(opt, tenant); err != nil {
		return nil, err
	}
	defer d.endCredentialImport()
	if tenant == "" {
		var err error
		tenant, err = readDirectory(d.db)
		if err != nil {
			return nil, err
		}
	}
	tenant, err := directory(tenant)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimPrefix(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\ufeff")
	report := credentialReport{Failed: []credentialFailure{}}
	type pending struct {
		line     int
		q        credentialInput
		smtp     *smtpConfig
		existing item
	}
	todo := []pending{}
	seen := map[string]bool{}
	for idx, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var sender string
		var q credentialInput
		var smtpCfg *smtpConfig
		if parsed, e := parseCredentialRecord(line, tenant); e == nil {
			q = parsed
			sender = parsed.Sender
		} else if parsedSMTP, se := parseSMTPCredentialRecord(line); se == nil {
			smtpCfg = &parsedSMTP
			sender = parsedSMTP.Sender
		} else {
			report.Failed = append(report.Failed, credentialFailure{Line: idx + 1, Reason: "格式应为微软 4 列（邮箱|密码|Refresh Token|客户端 ID）或 163/126/QQ/Gmail 2–3 列（邮箱—密码—授权码 / 邮箱|授权码）"})
			continue
		}
		key := strings.ToLower(sender)
		if seen[key] {
			report.Duplicates++
			continue
		}
		seen[key] = true
		old := item{Kind: "account"}
		e := d.db.QueryRow("SELECT id,sender,label,updated FROM items WHERE kind='account' AND sender=?", sender).Scan(&old.ID, &old.Sender, &old.Label, &old.Updated)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if old.ID > 0 && !opt.UpdateExisting {
			report.Duplicates++
			continue
		}
		todo = append(todo, pending{line: idx + 1, q: q, smtp: smtpCfg, existing: old})
	}
	type checked struct {
		updated bool
		err     error
	}
	results := make([]checked, len(todo))
	// Four fixed workers per request; the shared import lease admits at most
	// four requests from this run, so no more than sixteen checks are in flight.
	process := func(idx int) {
		if err := ctx.Err(); err != nil {
			results[idx].err = err
			return
		}
		var row sessionRow
		if todo[idx].smtp != nil {
			q := *todo[idx].smtp
			if todo[idx].existing.ID > 0 {
				q.Sender = todo[idx].existing.Sender
				q.Username = todo[idx].existing.Sender
			}
			if e := d.verifySMTPOrIMAP(ctx, q); e != nil {
				results[idx].err = e
				return
			}
			row = managedSMTP(q)
		} else {
			fresh, e := externalIdentity(ctx, d.identityTransport, todo[idx].q)
			if e != nil {
				results[idx].err = e
				return
			}
			row = managedExternal(fresh)
		}
		var group *string
		if todo[idx].existing.ID == 0 || opt.Group != "" {
			group = &opt.Group
		}
		saved, e := d.commitManagedLogin(ctx, todo[idx].existing, row, opt.Remember, group)
		if e != nil {
			if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
				results[idx].err = e
			} else {
				results[idx].err = errors.New("保存授权失败，原配置保留")
			}
			return
		}
		if todo[idx].existing.ID > 0 {
			d.clearInboxTokensFor(saved.ID)
		}
		results[idx].updated = todo[idx].existing.ID > 0
	}
	queued := runCredentialWorkers(ctx, len(todo), process)
	// Undispatched rows did not perform identity checks or writes. Mark them
	// before aggregating so cancellation never reports their zero value as a
	// successful new import. In-flight workers own only indexes below queued.
	for idx := queued; idx < len(todo); idx++ {
		results[idx].err = ctx.Err()
	}
	for idx, r := range results {
		if r.err != nil {
			reason := r.err.Error()
			if errors.Is(r.err, context.Canceled) || errors.Is(r.err, context.DeadlineExceeded) {
				reason = "导入已取消或超时，此项未更新；已完成项仍保留"
			}
			report.Failed = append(report.Failed, credentialFailure{Line: todo[idx].line, Reason: reason})
		} else if r.updated {
			report.Updated++
		} else {
			report.Imported++
		}
	}
	sort.SliceStable(report.Failed, func(i, j int) bool { return report.Failed[i].Line < report.Failed[j].Line })
	return report, nil
}
