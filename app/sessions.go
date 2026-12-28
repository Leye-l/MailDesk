package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

type loginOptions struct{ Remember, Force bool }
type savedLogin struct {
	SDK            []byte
	External       *externalSession
	SMTP           *smtpConfig
	Expires        time.Time
	LastRenewCheck time.Time
	NextRenewCheck time.Time
	RenewState     string
	RenewFailures  int
}
type loginInfo struct {
	State          string `json:"state"`
	Mode           string `json:"mode,omitempty"`
	Expires        string `json:"expires,omitempty"`
	Persisted      bool   `json:"persisted"`
	Updated        string `json:"updated,omitempty"`
	Renewable      bool   `json:"renewable"`
	AutoRenew      bool   `json:"autoRenew"`
	TokenExpires   string `json:"tokenExpires,omitempty"`
	Retention      string `json:"retention"`
	RetentionLabel string `json:"retentionLabel"`
	LastRenewCheck string `json:"lastRenewCheck,omitempty"`
	NextRenewCheck string `json:"nextRenewCheck,omitempty"`
	RenewState     string `json:"renewState"`
	Transient      bool   `json:"transient"`
}
type sessionRow struct {
	Client, Tenant, Sender, Mode, State, Updated string
	Content                                      savedLogin
	Token, AccountUpdated                        string // ephemeral receipts; never serialized by public APIs
}

func initSessions(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS auth_sessions(
 account_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
 client TEXT NOT NULL,tenant TEXT NOT NULL,mode TEXT NOT NULL,state TEXT NOT NULL,
 expires TEXT NOT NULL,updated TEXT NOT NULL,payload BLOB NOT NULL);
 CREATE TRIGGER IF NOT EXISTS reset_auth_identity AFTER UPDATE OF sender ON items
 WHEN OLD.kind='account' AND OLD.sender<>NEW.sender
 BEGIN DELETE FROM auth_sessions WHERE account_id=OLD.id; END;`)
	return err
}
func loginEntropy(id int64, app, tenant, sender string) string {
	return fmt.Sprintf("MailDesk/authorization/v1/%d/%s/%s/%s", id, strings.ToLower(app), tenant, strings.ToLower(sender))
}
func (d *desk) loadLogin(id int64, app, tenant, sender string) (*sessionRow, error) {
	d.mu.Lock()
	v, ok := d.volatile[id]
	d.mu.Unlock()
	if ok && v.Client == app && v.Tenant == tenant && strings.EqualFold(v.Sender, sender) {
		copy := v
		return &copy, nil
	}
	var row sessionRow
	var blob []byte
	err := d.db.QueryRow("SELECT client,tenant,mode,state,updated,payload FROM auth_sessions WHERE account_id=? AND client=? AND tenant=?", id, app, tenant).Scan(&row.Client, &row.Tenant, &row.Mode, &row.State, &row.Updated, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	plain, err := winProtect(blob, loginEntropy(id, app, tenant, sender), true)
	if err != nil {
		return nil, errors.New("本机授权读取失败，请清除本机登录后重新授权")
	}
	defer clear(plain)
	if json.Unmarshal(plain, &row.Content) != nil {
		return nil, errors.New("本机授权格式异常，请清除后重新授权")
	}
	row.Sender = sender
	return &row, nil
}
func (d *desk) storeLogin(ctx context.Context, id int64, sender, app, tenant, mode string, content savedLogin, persist bool, revision ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return errors.New("整理本机授权失败")
	}
	defer clear(raw)
	if len(raw) > 160<<10 {
		return errors.New("授权缓存过大，请清除本机登录后重试")
	}
	sealed, err := winProtect(raw, loginEntropy(id, app, tenant, sender), false)
	if err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND kind='account' AND sender=?)", id, sender).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return errors.New("邮箱已更改或删除，未保存授权")
	}
	if len(revision) > 0 {
		var current bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND kind='account' AND sender=? AND updated=?)", id, sender, revision[0]).Scan(&current); err != nil {
			return err
		}
		if !current {
			return errors.New("验证期间邮箱信息已变更，未保存 SMTP 配置")
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE account_id=?", id); err != nil {
		return err
	}
	now := timestamp()
	if persist {
		_, err = tx.ExecContext(ctx, "INSERT INTO auth_sessions(account_id,client,tenant,mode,state,expires,updated,payload) VALUES(?,?,?,?,'remembered',?,?,?)", id, app, tenant, mode, content.Expires.UTC().Format(time.RFC3339Nano), now, sealed)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.volatile == nil {
		d.volatile = map[int64]sessionRow{}
	}
	delete(d.volatile, id)
	if !persist {
		d.volatile[id] = sessionRow{Client: app, Tenant: tenant, Sender: sender, Mode: mode, State: "remembered", Updated: now, Content: content}
	}
	return nil
}
func (d *desk) sessionInfo(i item) (loginInfo, error) {
	var info loginInfo
	info.State = "none"
	if i.ID <= 0 {
		id, err := accountKey(d.db, i.Sender)
		if err != nil {
			return info, err
		}
		i.ID = id
	}
	var exists bool
	if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND kind='account' AND sender=?)", i.ID, i.Sender).Scan(&exists); err != nil {
		return info, err
	}
	if !exists {
		return info, errors.New("邮箱已更改或删除，请刷新列表")
	}
	app, err := readClientID(d.db)
	if err != nil {
		return info, err
	}
	tenant, err := readDirectory(d.db)
	if err != nil {
		return info, err
	}
	d.mu.Lock()
	v, ok := d.volatile[i.ID]
	d.mu.Unlock()
	if ok && strings.EqualFold(v.Sender, i.Sender) && (v.Mode != "msal" || v.Client == app && v.Tenant == tenant) {
		return authorizationInfo(&v, false), nil
	}
	var storedApp, storedTenant, mode, state, revision string
	err = d.db.QueryRow("SELECT client,tenant,mode,state,updated FROM auth_sessions WHERE account_id=?", i.ID).Scan(&storedApp, &storedTenant, &mode, &state, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return authorizationInfo(nil, false), nil
	}
	if err != nil {
		return info, err
	}
	if mode == "msal" && (storedApp != app || storedTenant != tenant) {
		return authorizationInfo(nil, false), nil
	}
	// Repeated account-page polling caches only public metadata. Protected
	// payloads are reopened once per authorization revision, not on every poll.
	d.mu.Lock()
	cached, hit := d.authMetadata[i.ID]
	d.mu.Unlock()
	if hit && cached.Updated == revision {
		cached.State = state
		cached.AutoRenew = cached.Renewable && state != "reauth"
		if state == "reauth" {
			cached.RenewState = "reauth"
			cached.Transient = false
			cached.NextRenewCheck = ""
		}
		if !cached.Renewable && mode != "smtp" && state != "reauth" {
			if expiry, e := time.Parse(time.RFC3339Nano, cached.Expires); e != nil || !expiry.After(time.Now()) {
				cached.State, cached.RenewState = "expired", "expired"
			}
		}
		return cached, nil
	}
	row, err := d.loadLogin(i.ID, storedApp, storedTenant, i.Sender)
	if err != nil {
		return info, err
	}
	info = authorizationInfo(row, true)
	d.mu.Lock()
	if d.authMetadata == nil {
		d.authMetadata = map[int64]loginInfo{}
	}
	d.authMetadata[i.ID] = info
	d.mu.Unlock()
	return info, nil
}
func (d *desk) storedRegistration(id int64, sender, app, tenant string) (string, string, error) {
	d.mu.Lock()
	v, ok := d.volatile[id]
	d.mu.Unlock()
	if ok && v.Mode != "msal" && strings.EqualFold(v.Sender, sender) {
		return v.Client, v.Tenant, nil
	}
	var a, t string
	err := d.db.QueryRow("SELECT client,tenant FROM auth_sessions WHERE account_id=? AND mode<>'msal'", id).Scan(&a, &t)
	if errors.Is(err, sql.ErrNoRows) {
		return app, tenant, nil
	}
	return a, t, err
}
func (d *desk) forgetLogin(i item) (any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inUseLocked() {
		return nil, errors.New("请先完成或取消正在进行的登录和发送")
	}
	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var match bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND id=? AND sender=? AND updated=?)", i.ID, i.Sender, i.Updated).Scan(&match); err != nil {
		return nil, err
	}
	if !match {
		return nil, errors.New("邮箱已更改，请刷新后清除登录")
	}
	if _, err = tx.Exec("DELETE FROM auth_sessions WHERE account_id=?", i.ID); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("UPDATE account_details SET last_check='',client='' WHERE account_id=?", i.ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	delete(d.volatile, i.ID)
	d.clearInboxTokensFor(i.ID)
	return true, nil
}
func (d *desk) markReauth(id int64) {
	_, _ = d.db.Exec("UPDATE auth_sessions SET state='reauth' WHERE account_id=?", id)
	d.mu.Lock()
	defer d.mu.Unlock()
	if row, ok := d.volatile[id]; ok {
		row.State = "reauth"
		d.volatile[id] = row
	}
}
func (d *desk) identifyWith(ctx context.Context, sender string, expected int64, opt loginOptions) (string, int64, error) {
	id, err := accountKey(d.db, sender)
	if err != nil {
		return "", 0, err
	}
	if expected > 0 && expected != id {
		return "", 0, errors.New("邮箱已更改，请刷新后重新选择")
	}
	app, err := readClientID(d.db)
	if err != nil {
		return "", 0, err
	}
	tenant, err := readDirectory(d.db)
	if err != nil {
		return "", 0, err
	}
	if !opt.Force {
		app, tenant, err = d.storedRegistration(id, sender, app, tenant)
		if err != nil {
			return "", 0, err
		}
	}
	if !clientID.MatchString(app) {
		return "", 0, errors.New("请先在应用设置填写微软应用客户端 ID")
	}
	if d.stopping != nil {
		c, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(d.stopping, cancel)
		defer stop()
		defer cancel()
		ctx = c
	}
	var prior *sessionRow
	if !opt.Force {
		prior, err = d.loadLogin(id, app, tenant, sender)
		if err != nil {
			return "", 0, err
		}
	}
	var res public.AuthResult
	var content savedLogin
	var method = "msal"
	persist := opt.Remember
	stored := false
	if prior != nil && !opt.Force {
		method = prior.Mode
		var p bool
		if e := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM auth_sessions WHERE account_id=?)", id).Scan(&p); e != nil {
			return "", 0, e
		}
		persist = p
		if prior.State == "reauth" {
			return "", 0, errors.New("本机授权需要重新登录，请在邮箱管理中选择重新登录")
		}
		if prior.Content.External != nil {
			stored = true
			s := *prior.Content.External
			if !s.Expires.After(time.Now().Add(30 * time.Second)) {
				if s.Refresh == "" {
					return "", 0, errors.New("Access Token 已过期，请重新导入或使用官方网页登录")
				}
				current := item{ID: id, Kind: "account", Sender: sender}
				if e := d.db.QueryRow("SELECT updated FROM items WHERE id=?", id).Scan(&current.Updated); e != nil {
					return "", 0, e
				}
				fresh, e := d.renewAuthorization(ctx, current, *prior, persist)
				if e != nil {
					return "", 0, e
				}
				s = *fresh.Content.External
				stored = true
			}
			content = prior.Content
			content.External, content.Expires = &s, s.Expires
			res.AccessToken = s.Token
			res.Account.PreferredUsername = sender
			res.ExpiresOn = s.Expires
		} else if d.sessionLogin != nil {
			current := item{ID: id, Kind: "account", Sender: sender}
			if e := d.db.QueryRow("SELECT updated FROM items WHERE id=?", id).Scan(&current.Updated); e != nil {
				return "", 0, e
			}
			fresh, e := d.renewAuthorization(ctx, current, *prior, persist)
			err = e
			if err == nil {
				content = fresh.Content
				res.AccessToken = fresh.Token
				res.ExpiresOn = content.Expires
				res.Account.PreferredUsername = sender
				res.GrantedScopes = []string{"Mail.Send"}
				stored = true
			}
		} else {
			return "", 0, errors.New("当前运行模式未配置缓存登录")
		}
	} else if d.sessionLogin != nil {
		res, content.SDK, err = d.sessionLogin(ctx, app, tenant, sender, nil, true)
	} else if d.auth != nil {
		res, err = d.auth(ctx, app, tenant)
	} else {
		return "", 0, errors.New("当前运行模式未配置微软登录")
	}
	if err != nil {
		return "", 0, err
	}
	if err = ctx.Err(); err != nil {
		return "", 0, err
	}
	if content.External == nil {
		err = verifyIdentity(res, sender)
	} else if !res.ExpiresOn.After(time.Now().Add(5 * time.Second)) {
		err = errors.New("令牌即将过期，请重新授权")
	}
	if err != nil {
		return "", 0, err
	}
	if !res.ExpiresOn.IsZero() {
		content.Expires = res.ExpiresOn
	}
	d.mu.Lock()
	d.lastAuthExpiry = res.ExpiresOn
	d.mu.Unlock()
	if !stored && (len(content.SDK) > 0 || content.External != nil) {
		if err = d.storeLogin(ctx, id, sender, app, tenant, method, content, persist); err != nil {
			return "", 0, err
		}
	}
	out, err := d.db.ExecContext(ctx, `INSERT INTO account_details(account_id,client,last_check)
 SELECT id,?,? FROM items WHERE kind='account' AND id=? AND sender=?
 ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check`, appIdentity(app, tenant), timestamp(), id, sender)
	if err != nil {
		return "", 0, err
	}
	if err = changed(out); err != nil {
		return "", 0, err
	}
	return res.AccessToken, id, nil
}
func (d *desk) connectCredential(ctx context.Context, q credentialInput, raw string, remember bool) (any, error) {
	if raw != "" {
		var err error
		q, err = parseCredentialRecord(raw, q.Tenant)
		if err != nil {
			return nil, err
		}
	}
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	s, err := externalIdentity(ctx, d.identityTransport, q)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	// Add only after identity validation. No password or raw import row enters items.
	if _, err = addAddresses(d.db, action{Text: s.Sender}); err != nil {
		return nil, err
	}
	id, err := accountKey(d.db, s.Sender)
	if err != nil {
		return nil, err
	}
	if err = d.storeLogin(ctx, id, s.Sender, s.Client, s.Tenant, s.Mode, savedLogin{External: &s, Expires: s.Expires}, remember); err != nil {
		return nil, err
	}
	d.markChecked(id, s)
	return map[string]any{"sender": s.Sender, "persisted": remember, "transport": s.Transport, "expires": s.Expires.UTC().Format(time.RFC3339), "message": "微软身份已核对。发信权限及邮件提交仍由微软在发送时校验"}, nil
}

// markChecked records when an imported credential was last verified.
func (d *desk) markChecked(id int64, s externalSession) {
	_, _ = d.db.Exec(`INSERT INTO account_details(account_id,client,last_check)
	 SELECT id,?,? FROM items WHERE kind='account' AND id=? AND sender=?
	 ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check`,
		appIdentity(s.Client, s.Tenant), timestamp(), id, s.Sender)
}

// transportFor reports which Microsoft endpoint the stored login can use.
// Missing or unreadable sessions keep the Graph default.
func (d *desk) transportFor(id int64, sender string) string {
	if q, _, err := d.smtpLogin(sender); err == nil && q != nil {
		return "smtp"
	}
	app, err := readClientID(d.db)
	if err != nil {
		return "graph"
	}
	tenant, err := readDirectory(d.db)
	if err != nil {
		return "graph"
	}
	app, tenant, err = d.storedRegistration(id, sender, app, tenant)
	if err != nil {
		return "graph"
	}
	row, err := d.loadLogin(id, app, tenant, sender)
	if err != nil || row == nil || row.Content.External == nil {
		return "graph"
	}
	if row.Content.External.Transport == "outlook" {
		return "outlook"
	}
	return "graph"
}

// credentialFailure describes one rejected credential line. It never contains
// the password, refresh token or client ID.
type credentialFailure struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}
type credentialReport struct {
	Imported   int                 `json:"imported"`
	Updated    int                 `json:"updated"`
	Duplicates int                 `json:"duplicates"`
	Failed     []credentialFailure `json:"failed"`
}

const maxCredentialRows = 100

// importCredentials accepts the four-column account format
// "email|password|refresh_token|client_id" (or ---- separators). Every line is
// checked against Microsoft before its mailbox or refresh token is stored.
// Malformed and rejected lines are reported by line number only.
func (d *desk) importCredentials(ctx context.Context, text, tenant string) (any, error) {
	return d.importCredentialsWith(ctx, text, tenant, nil)
}
