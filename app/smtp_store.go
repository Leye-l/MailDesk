package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// SMTP accounts share the protected login store, never items/body or browser storage.
// The two static registration markers bind SMTP data separately from OAuth data.
const smtpRegistration = "smtp"

type smtpPublic struct {
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
	Sender     string `json:"sender,omitempty"`
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Security   string `json:"security,omitempty"`
	Persisted  bool   `json:"persisted"`
}

func (d *desk) smtpLogin(sender string) (*smtpConfig, int64, error) {
	id, err := accountKey(d.db, sender)
	if err != nil {
		return nil, 0, err
	}
	row, err := d.loadLogin(id, smtpRegistration, smtpRegistration, sender)
	if err != nil {
		return nil, 0, err
	}
	if row == nil || row.Mode != "smtp" || row.Content.SMTP == nil {
		return nil, id, nil
	}
	q, err := validateSMTP(*row.Content.SMTP)
	if err != nil || !strings.EqualFold(q.Sender, sender) {
		return nil, 0, errors.New("SMTP 配置已失效，请重新设置")
	}
	return &q, id, nil
}
func (d *desk) smtpSettings(i item) (smtpPublic, error) {
	var result smtpPublic
	if i.ID <= 0 || !address(i.Sender) {
		return result, errors.New("请选择要设置的邮箱")
	}
	var match bool
	if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND id=? AND sender=? AND updated=?)", i.ID, i.Sender, i.Updated).Scan(&match); err != nil {
		return result, err
	}
	if !match {
		return result, errors.New("邮箱信息已更改，请刷新后重试")
	}
	q, _, err := d.smtpLogin(i.Sender)
	if err != nil {
		return result, err
	}
	if q == nil {
		result.Sender = i.Sender
		return result, nil
	}
	info, err := d.sessionInfo(i)
	if err != nil {
		return result, err
	}
	result = smtpPublic{Configured: true, Provider: q.Provider, Sender: q.Sender, Host: q.Host, Port: q.Port, Security: q.Security, Persisted: info.Persisted}
	return result, nil
}
func sameSMTPServer(a, b smtpConfig) bool {
	return strings.EqualFold(a.Sender, b.Sender) && strings.EqualFold(a.Username, b.Username) && a.Host == b.Host && a.Port == b.Port && a.Security == b.Security
}
func (d *desk) connectSMTP(ctx context.Context, i item, q smtpConfig, remember bool) (any, error) {
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	if d.stopping != nil {
		child, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(d.stopping, cancel)
		defer stop()
		defer cancel()
		ctx = child
	}
	// Take a preflight snapshot so an in-flight connection cannot overwrite a
	// different mailbox, or revive a removed/recreated account.
	q.Sender = strings.TrimSpace(q.Sender)
	var existing item
	err := d.db.QueryRow("SELECT id,updated,sender FROM items WHERE kind='account' AND sender=?", q.Sender).Scan(&existing.ID, &existing.Updated, &existing.Sender)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if i.ID > 0 && (i.ID != existing.ID || i.Updated != existing.Updated || !strings.EqualFold(i.Sender, q.Sender)) {
		return nil, errors.New("邮箱信息已更改，请刷新后重新设置 SMTP")
	}
	if existing.ID > 0 {
		q.Sender = existing.Sender
		if strings.EqualFold(q.Username, q.Sender) {
			q.Username = q.Sender
		}
	}
	if q.Password == "" {
		if existing.ID <= 0 {
			return nil, errors.New("请填写 SMTP 授权码")
		}
		previous, _, err := d.smtpLogin(q.Sender)
		if err != nil {
			return nil, err
		}
		if previous == nil {
			return nil, errors.New("请填写 SMTP 授权码")
		}
		candidate := q
		candidate.Password = "validation-placeholder"
		candidate, err = validateSMTP(candidate)
		if err != nil {
			return nil, err
		}
		if !sameSMTPServer(candidate, *previous) {
			return nil, errors.New("服务器、端口或账号已更改，请重新填写 SMTP 授权码")
		}
		q.Password = previous.Password
	}
	q, err = validateSMTP(q)
	if err != nil {
		return nil, err
	}
	if err = d.checkSMTP(ctx, q); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	id, err := d.commitSMTP(ctx, q, existing, remember)
	if err != nil {
		return nil, err
	}
	_ = id
	return map[string]any{"sender": q.Sender, "persisted": remember, "provider": q.Provider, "message": "SMTP 加密连接与身份认证通过，未发送邮件"}, nil
}
func (d *desk) smtpVerify(ctx context.Context, i item) (bool, error) {
	q, id, err := d.smtpLogin(i.Sender)
	if err != nil {
		return false, err
	}
	if q == nil {
		return false, nil
	}
	if i.ID > 0 && i.ID != id {
		return true, errors.New("邮箱已更改，请刷新后核对")
	}
	if err = d.checkStoredSMTP(ctx, *q, id); err != nil {
		return true, err
	}
	_, err = d.db.ExecContext(ctx, "UPDATE account_details SET last_check=?,client='smtp:smtp' WHERE account_id=?", timestamp(), id)
	return true, err
}
func (d *desk) checkStoredSMTP(ctx context.Context, q smtpConfig, id int64, revision ...string) error {
	err := d.checkSMTP(ctx, q)
	if len(revision) > 0 {
		return d.finishSMTPSetupCheck(ctx, q, id, revision[0], err)
	}
	if err != nil {
		var failure *deliveryError
		if errors.As(err, &failure) && failure.state == "unauthorized" {
			d.markReauth(id)
		}
		return err
	}
	_, err = d.db.ExecContext(ctx, "UPDATE auth_sessions SET state='remembered' WHERE account_id=? AND mode='smtp'", id)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if row, ok := d.volatile[id]; ok && row.Mode == "smtp" {
		row.State = "remembered"
		d.volatile[id] = row
	}
	return nil
}
func (d *desk) accountSessions(raw any) (any, error) {
	data := raw.(map[string]any)
	if _, ok := data["items"]; !ok {
		return raw, nil
	}
	result := map[int64]loginInfo{}
	for _, i := range data["items"].([]item) {
		if i.Kind != "account" {
			continue
		}
		state, err := d.sessionInfo(i)
		if err != nil {
			return nil, err
		}
		if state.State != "none" {
			result[i.ID] = state
		}
		if state.Mode == "smtp" && !state.Persisted {
			var checked string
			if err := d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=? AND client='smtp:smtp'", i.ID).Scan(&checked); err == nil && checked != "" {
				if checks, ok := data["checks"].(map[int64]string); ok {
					checks[i.ID] = checked
				}
			}
		}
	}
	data["sessions"] = result
	return data, nil
}

// SMTP does not have a token expiry. A successful TLS/AUTH check is a
// point-in-time connection check, never a guarantee of delivery.
func smtpApprovalExpiry() time.Time { return time.Now().Add(2 * time.Minute) }

func (d *desk) checkSMTP(ctx context.Context, q smtpConfig) error {
	if d.smtpExchange != nil {
		return d.smtpExchange(ctx, q, nil, nil)
	}
	return smtpCheck(ctx, q, d.smtpDial)
}
func (d *desk) sendSMTP(ctx context.Context, q smtpConfig, i item, files []attachment) error {
	if d.smtpExchange != nil {
		return d.smtpExchange(ctx, q, &i, files)
	}
	return submitSMTP(ctx, q, i, files, d.smtpDial)
}

// Publish the address, encrypted credential and successful check atomically.
// A full disk, DPAPI error or rejected metadata write leaves the prior
// configuration intact; a failed first save creates no half-configured account.
func (d *desk) commitSMTP(ctx context.Context, q smtpConfig, existing item, remember bool) (int64, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id := existing.ID
	now := timestamp()
	if id > 0 {
		var match bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND kind='account' AND sender=? AND updated=?)", id, existing.Sender, existing.Updated).Scan(&match); err != nil {
			return 0, err
		}
		if !match {
			return 0, errors.New("验证期间邮箱信息已变更，未保存 SMTP 配置")
		}
		if _, err = tx.ExecContext(ctx, "UPDATE items SET updated=? WHERE id=? AND updated=?", nextRevision(existing.Updated), id, existing.Updated); err != nil {
			return 0, err
		}
	} else {
		var conflict bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND sender=?)", q.Sender).Scan(&conflict); err != nil {
			return 0, err
		}
		if conflict {
			return 0, errors.New("验证期间这个邮箱已被添加，请刷新列表后重新设置")
		}
		out, e := tx.ExecContext(ctx, "INSERT INTO items(kind,sender,label,updated) VALUES('account',?,'',?)", q.Sender, now)
		if e != nil {
			return 0, e
		}
		id, err = out.LastInsertId()
		if err != nil {
			return 0, err
		}
	}
	content := savedLogin{SMTP: &q}
	raw, err := json.Marshal(content)
	if err != nil {
		return 0, errors.New("整理 SMTP 设置失败")
	}
	defer clear(raw)
	sealed, err := winProtect(raw, loginEntropy(id, smtpRegistration, smtpRegistration, q.Sender), false)
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE account_id=?", id); err != nil {
		return 0, err
	}
	if remember {
		if _, err = tx.ExecContext(ctx, "INSERT INTO auth_sessions(account_id,client,tenant,mode,state,expires,updated,payload) VALUES(?,'smtp','smtp','smtp','remembered',?,?,?)", id, time.Time{}.UTC().Format(time.RFC3339Nano), now, sealed); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO account_details(account_id,client,last_check) VALUES(?,'smtp:smtp',?) ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check", id, now); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.volatile == nil {
		d.volatile = map[int64]sessionRow{}
	}
	delete(d.volatile, id)
	if !remember {
		d.volatile[id] = sessionRow{Client: smtpRegistration, Tenant: smtpRegistration, Sender: q.Sender, Mode: "smtp", State: "remembered", Updated: now, Content: content}
	}
	d.clearInboxTokensFor(id)
	return id, nil
}
