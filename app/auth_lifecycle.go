package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Renewal errors have fixed public text; provider descriptions and credentials
// never leave the transport layer. Unknown/network failures are retryable.
type authorizationError struct {
	message    string
	permanent  bool
	retryAfter time.Duration
	cause      error
}

func (e *authorizationError) Error() string { return e.message }
func (e *authorizationError) Unwrap() error { return e.cause }
func permanentAuthorization(err error) bool {
	var failure *authorizationError
	return errors.Is(err, errSessionLogin) || errors.As(err, &failure) && failure.permanent
}
func authTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func renewableAuthorization(row *sessionRow) bool {
	return row != nil && (row.Mode == "msal" && len(row.Content.SDK) > 0 || row.Content.External != nil && row.Content.External.Refresh != "")
}
func authorizationInfo(row *sessionRow, persist bool) loginInfo {
	info := loginInfo{State: "none", Retention: "none", RetentionLabel: "未连接", RenewState: "idle"}
	if row == nil {
		return info
	}
	info.State, info.Mode, info.Updated, info.Persisted = row.State, row.Mode, row.Updated, persist
	info.Retention, info.RetentionLabel = "session", "仅本次运行"
	if persist {
		info.Retention, info.RetentionLabel = "device", "此设备长期保存"
	}
	info.Renewable = renewableAuthorization(row)
	info.AutoRenew = info.Renewable && row.State != "reauth"
	info.Expires = authTime(row.Content.Expires)
	info.TokenExpires = info.Expires
	info.LastRenewCheck = authTime(row.Content.LastRenewCheck)
	info.RenewState = row.Content.RenewState
	if info.RenewState == "" {
		info.RenewState = "idle"
	}
	info.Transient = info.RenewState == "transient"
	if info.AutoRenew {
		next := row.Content.NextRenewCheck
		if next.IsZero() {
			next = row.Content.Expires.Add(-5 * time.Minute)
		}
		info.NextRenewCheck = authTime(next)
	}
	if row.Mode == "smtp" {
		info.Expires, info.TokenExpires = "", ""
	}
	if row.State == "reauth" {
		info.RenewState = "reauth"
		info.Transient = false
	}
	if row.Mode != "smtp" && !info.Renewable && !row.Content.Expires.After(time.Now()) && row.State != "reauth" {
		info.State, info.RenewState = "expired", "expired"
	}
	return info
}

// The account revision and the authorization revision are independent CAS
// guards. A late refresh must not resurrect a deleted/forgotten/replaced row.
func (d *desk) replaceAuthorization(ctx context.Context, current item, prior sessionRow, persist bool, next sessionRow, advanceAccount bool, retention ...bool) (item, sessionRow, error) {
	if err := ctx.Err(); err != nil {
		return item{}, sessionRow{}, err
	}
	now := nextRevision(prior.Updated)
	next.Updated, next.Sender = now, current.Sender
	raw, err := json.Marshal(next.Content)
	if err != nil || len(raw) > 160<<10 {
		return item{}, sessionRow{}, errors.New("授权缓存格式异常，原授权保留")
	}
	defer clear(raw)
	sealed, err := winProtect(raw, loginEntropy(current.ID, next.Client, next.Tenant, current.Sender), false)
	if err != nil {
		return item{}, sessionRow{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return item{}, sessionRow{}, err
	}
	defer tx.Rollback()
	var match bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE id=? AND kind='account' AND sender=? AND updated=?)", current.ID, current.Sender, current.Updated).Scan(&match); err != nil {
		return item{}, sessionRow{}, err
	}
	if !match {
		return item{}, sessionRow{}, errManagedAccountChanged
	}
	var stored string
	err = tx.QueryRowContext(ctx, "SELECT updated FROM auth_sessions WHERE account_id=?", current.ID).Scan(&stored)
	volatile, hasVolatile := d.volatile[current.ID]
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return item{}, sessionRow{}, err
	}
	if persist {
		if err != nil || stored != prior.Updated || hasVolatile {
			return item{}, sessionRow{}, errors.New("授权已更新或清除，请刷新后重试")
		}
	} else if !hasVolatile || volatile.Updated != prior.Updated || !strings.EqualFold(volatile.Sender, current.Sender) || err == nil {
		return item{}, sessionRow{}, errors.New("授权已更新或清除，请刷新后重试")
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM auth_sessions WHERE account_id=?", current.ID); err != nil {
		return item{}, sessionRow{}, err
	}
	if next.State == "" {
		next.State = "remembered"
	}
	// persist here describes the new retention choice; the previous retention
	// was checked above from the existing snapshot, not inferred after a write.
	if len(retention) > 0 {
		persist = retention[0]
	}
	if persist {
		_, err = tx.ExecContext(ctx, "INSERT INTO auth_sessions(account_id,client,tenant,mode,state,expires,updated,payload) VALUES(?,?,?,?,?,?,?,?)", current.ID, next.Client, next.Tenant, next.Mode, next.State, authTime(next.Content.Expires), now, sealed)
		if err != nil {
			return item{}, sessionRow{}, err
		}
	}
	if advanceAccount {
		current.Updated = nextRevision(current.Updated)
		if _, err = tx.ExecContext(ctx, "UPDATE items SET updated=? WHERE id=?", current.Updated, current.ID); err != nil {
			return item{}, sessionRow{}, err
		}
	}
	if len(retention) == 0 && next.Content.RenewState == "renewed" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO account_details(account_id,client,last_check) VALUES(?,?,?) ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check`, current.ID, appIdentity(next.Client, next.Tenant), now); err != nil {
			return item{}, sessionRow{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return item{}, sessionRow{}, err
	}
	delete(d.volatile, current.ID)
	delete(d.authMetadata, current.ID)
	if !persist {
		d.volatile[current.ID] = next
	}
	next.AccountUpdated = current.Updated
	return current, next, nil
}

func (d *desk) credentialRetention(ctx context.Context, i item, expected string, remember bool) (any, error) {
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	current, err := d.managedAccount(i)
	if err != nil {
		return nil, err
	}
	prior, persist, err := d.accountLogin(current)
	if err != nil {
		return nil, err
	}
	if prior == nil || expected == "" || prior.Updated != expected {
		return nil, errors.New("授权已变化，请重新打开授权信息后设置保留方式")
	}
	next := *prior
	saved, row, err := d.replaceAuthorization(ctx, current, *prior, persist, next, false, remember)
	if err != nil {
		return nil, err
	}
	return managedCredentialMetadata(saved, &row, authorizationInfo(&row, remember)), nil
}

// The caller owns beginAuth. Never call an interactive login, inspect opaque
// token contents, or submit mail here. A fresh MSAL cache is exported only by MSAL.
func (d *desk) renewAuthorization(ctx context.Context, current item, prior sessionRow, persist bool, advanceAccount ...bool) (*sessionRow, error) {
	return d.renewAuthorizationWith(ctx, current, prior, persist, false, advanceAccount...)
}

func (d *desk) renewAuthorizationWith(ctx context.Context, current item, prior sessionRow, persist bool, allowReauth bool, advanceAccount ...bool) (*sessionRow, error) {
	next := prior
	if prior.State == "reauth" && !allowReauth {
		return nil, errors.New("授权需要重新登录")
	}
	var err error
	var token string
	checkCtx, checkCancel := context.WithTimeout(ctx, 25*time.Second)
	defer checkCancel()
	if prior.Content.External != nil && prior.Content.External.Refresh != "" {
		s := prior.Content.External
		var fresh externalSession
		fresh, err = externalIdentity(checkCtx, d.identityTransport, credentialInput{Mode: "refresh", Sender: current.Sender, Client: prior.Client, Tenant: prior.Tenant, RefreshToken: s.Refresh, Transport: s.Transport})
		if err == nil {
			next.Content.External = &fresh
			next.Content.Expires = fresh.Expires
			token = fresh.Token
		}
	} else if prior.Mode == "msal" && len(prior.Content.SDK) > 0 && d.sessionLogin != nil {
		res, cache, e := d.sessionLogin(checkCtx, prior.Client, prior.Tenant, current.Sender, prior.Content.SDK, false)
		err = e
		if err == nil {
			err = verifyIdentity(res, current.Sender)
		}
		if err == nil {
			next.Content.SDK = cache
			next.Content.Expires = res.ExpiresOn
			token = res.AccessToken
		}
	} else {
		return nil, errors.New("此授权没有可用的续期凭据，请重新授权")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if checkCtx.Err() != nil {
		err = &authorizationError{message: "授权续期检查超时，原授权保留并稍后重试"}
	}
	now := time.Now()
	next.Content.LastRenewCheck = now
	if err != nil {
		next = prior
		next.Content.LastRenewCheck = now
		if permanentAuthorization(err) {
			next.State = "reauth"
			next.Content.RenewState = "reauth"
			next.Content.NextRenewCheck = time.Time{}
		} else {
			next.Content.RenewState = "transient"
			next.Content.RenewFailures = min(prior.Content.RenewFailures+1, 6)
			delay := time.Minute * time.Duration(1<<next.Content.RenewFailures)
			var failure *authorizationError
			if errors.As(err, &failure) && failure.retryAfter > delay {
				delay = failure.retryAfter
			}
			next.Content.NextRenewCheck = now.Add(min(delay, time.Hour))
		}
	} else {
		next.State = "remembered"
		next.Content.RenewState = "renewed"
		next.Content.RenewFailures = 0
		next.Content.NextRenewCheck = maxAuthTime(now.Add(30*time.Second), next.Content.Expires.Add(-5*time.Minute))
	}
	_, saved, saveErr := d.replaceAuthorization(ctx, current, prior, persist, next, err == nil && len(advanceAccount) > 0 && advanceAccount[0])
	if saveErr != nil {
		return nil, saveErr
	}
	if err != nil {
		return &saved, err
	}
	saved.Token = token
	return &saved, nil
}
func maxAuthTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// At most 20 eligible accounts, four fixed workers and 90 seconds per pass.
// Cursor rotation ensures a repeatedly failing early account cannot starve later
// accounts. Busy sends/logins are skipped; no background login window is opened.
func (d *desk) prepareAuthorization(ctx context.Context) error {
	d.mu.Lock()
	if d.closed || d.inUseLocked() {
		d.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	d.busy = true
	d.renewCancel = cancel
	done := make(chan struct{})
	d.renewDone = done
	d.mu.Unlock()
	defer func() {
		cancel()
		d.mu.Lock()
		d.busy = false
		d.renewCancel = nil
		d.renewDone = nil
		close(done)
		d.mu.Unlock()
	}()
	d.mu.Lock()
	cursor := d.renewCursor
	volatileSnap := make(map[int64]sessionRow, len(d.volatile))
	for k, v := range d.volatile {
		volatileSnap[k] = v
	}
	d.mu.Unlock()
	type scanRow struct {
		account item
		client  sql.NullString
		tenant  sql.NullString
		mode    sql.NullString
		state   sql.NullString
		expires sql.NullString
		updated sql.NullString
		payload []byte
	}
	rows, err := d.db.Query(`SELECT i.id,i.sender,i.updated,
 s.client,s.tenant,s.mode,s.state,s.expires,s.updated,s.payload
 FROM items i LEFT JOIN auth_sessions s ON s.account_id=i.id
 WHERE i.kind='account' ORDER BY (i.id>?) DESC,i.id LIMIT 1000`, cursor)
	if err != nil {
		return err
	}
	records := []scanRow{}
	for rows.Next() {
		var r scanRow
		r.account.Kind = "account"
		if err = rows.Scan(&r.account.ID, &r.account.Sender, &r.account.Updated,
			&r.client, &r.tenant, &r.mode, &r.state, &r.expires, &r.updated, &r.payload); err != nil {
			rows.Close()
			return err
		}
		records = append(records, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	app, _ := readClientID(d.db)
	tenant, _ := readDirectory(d.db)
	type renewal struct {
		account item
		prior   sessionRow
		persist bool
	}
	eligible := make([]renewal, 0, 20)
	now := time.Now()
	dueCutoff := now.Add(5 * time.Minute)
	for _, r := range records {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d.mu.Lock()
		d.renewCursor = r.account.ID
		d.mu.Unlock()
		var prior *sessionRow
		var persist bool
		if v, ok := volatileSnap[r.account.ID]; ok && strings.EqualFold(v.Sender, r.account.Sender) {
			if v.Mode == "msal" && (v.Client != app || v.Tenant != tenant) {
				continue
			}
			copyRow := v
			prior = &copyRow
			persist = false
		} else {
			// Fast path: skip non-renewable, reauth, and non-expiring persisted rows
			// BEFORE touching Windows DPAPI decryption.
			if !r.mode.Valid || len(r.payload) == 0 || r.mode.String == "smtp" || r.mode.String == "access" || r.state.String == "reauth" {
				continue
			}
			if r.mode.String == "msal" && (r.client.String != app || r.tenant.String != tenant) {
				continue
			}
			if r.expires.Valid && r.expires.String != "" {
				if exp, parseErr := time.Parse(time.RFC3339Nano, r.expires.String); parseErr == nil && exp.After(dueCutoff) {
					continue
				}
			}
			plain, decErr := winProtect(r.payload, loginEntropy(r.account.ID, r.client.String, r.tenant.String, r.account.Sender), true)
			if decErr != nil {
				continue
			}
			row := sessionRow{
				Client:  r.client.String,
				Tenant:  r.tenant.String,
				Sender:  r.account.Sender,
				Mode:    r.mode.String,
				State:   r.state.String,
				Updated: r.updated.String,
			}
			unmarshalErr := json.Unmarshal(plain, &row.Content)
			clear(plain)
			if unmarshalErr != nil {
				continue
			}
			prior = &row
			persist = true
		}
		if !renewableAuthorization(prior) || prior.State == "reauth" {
			continue
		}
		if prior.Content.Expires.After(dueCutoff) || prior.Content.NextRenewCheck.After(now) {
			continue
		}
		eligible = append(eligible, renewal{r.account, *prior, persist})
		if len(eligible) >= 20 {
			break
		}
	}
	runCredentialWorkers(ctx, len(eligible), func(index int) {
		if ctx.Err() != nil {
			return
		}
		r := eligible[index]
		_, _ = d.renewAuthorization(ctx, r.account, r.prior, r.persist)
	})
	return ctx.Err()
}
func (d *desk) cancelAuthorizationRenewal(ctx context.Context) error {
	d.mu.Lock()
	cancel, done := d.renewCancel, d.renewDone
	d.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (d *desk) runAuthorizationLifecycle(ctx context.Context) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			_ = d.prepareAuthorization(ctx)
			timer.Reset(30 * time.Second)
		}
	}
}
