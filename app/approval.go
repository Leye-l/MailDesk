package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Reserve a single manual flow per running application. Never put a Graph
// token in an API response or browser storage. Opted-in login caches are
// protected by DPAPI and account/application-specific context.
type approval struct {
	key, token string
	mail       item
	files      []attachment
	accountID  int64
	transport  string
	smtp       *smtpConfig
	expires    time.Time
	timer      *time.Timer
}

func (p *approval) expired() bool {
	now := time.Now()
	return !now.Before(p.expires) || now.UnixMilli() >= p.expires.UnixMilli()
}

// Called with d.mu held. Also check the clock on resume after system sleep.
func (d *desk) inUseLocked() bool {
	if d.pending != nil && d.pending.expired() {
		if d.pending.timer != nil {
			d.pending.timer.Stop()
		}
		d.pending = nil
	}
	return d.busy || d.pending != nil
}

func (d *desk) beginAuth() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("程序正在退出")
	}
	if d.inUseLocked() {
		return errors.New("请先在原窗口完成或取消登录与发送，确认将在两分钟后失效")
	}
	d.busy = true
	return nil
}
func (d *desk) endAuth() { d.mu.Lock(); d.busy = false; d.mu.Unlock() }

func accountKey(db *sql.DB, sender string) (int64, error) {
	var id int64
	err := db.QueryRow("SELECT id FROM items WHERE kind='account' AND sender=?", sender).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("发件地址未添加，或已被更改。请重新选择邮箱")
	}
	return id, err
}
func prepareMessage(db *sql.DB, i item, files []attachment) (item, error) {
	i.Sender = strings.TrimSpace(i.Sender)
	i.Recipient = strings.TrimSpace(i.Recipient)
	i.Subject = strings.TrimSpace(i.Subject)
	if i.Kind != "draft" {
		return i, errors.New("请先将模板应用到邮件")
	}
	if err := validate(i, true); err != nil {
		return i, err
	}
	i, err := normalizeContent(i)
	if err != nil {
		return i, err
	}
	if err = validate(i, true); err != nil {
		return i, err
	}
	if err = checkFiles(files); err != nil {
		return i, err
	}
	if _, err = accountKey(db, i.Sender); err != nil {
		return i, err
	}
	if i.ID > 0 {
		var match bool
		if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM items WHERE kind='draft' AND id=? AND updated=?)", i.ID, i.Updated).Scan(&match); err != nil {
			return i, err
		}
		if !match {
			return i, errors.New("草稿已更新或已发送，请查看发送记录并重新打开草稿")
		}
	}
	return i, nil
}

func (d *desk) identify(ctx context.Context, sender string, expected int64) (string, int64, error) {
	return d.identifyWith(ctx, sender, expected, loginOptions{})
}
func (d *desk) verify(ctx context.Context, i item) (any, error) {
	return d.verifyWith(ctx, i, loginOptions{})
}
func (d *desk) verifyWith(ctx context.Context, i item, opt loginOptions) (any, error) {
	if i.ID < 1 || !address(i.Sender) {
		return nil, errors.New("请选择要核对的邮箱")
	}
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	if found, err := d.smtpVerify(ctx, i); found || err != nil {
		return true, err
	}
	_, _, err := d.identifyWith(ctx, i.Sender, i.ID, opt)
	return true, err
}

func (d *desk) authorize(ctx context.Context, i item) (any, error) {
	return d.startApproval(ctx, i, nil)
}
func (d *desk) startApproval(ctx context.Context, i item, files []attachment) (any, error) {
	return d.approveAfterReview(ctx, i, files, 0, "")
}

func (d *desk) approveAfterReview(ctx context.Context, i item, files []attachment, reviewed int64, reportedAt string, options ...loginOptions) (any, error) {
	i, err := prepareMessage(d.db, i, files)
	if err != nil {
		return nil, err
	}
	if err = d.beginAuth(); err != nil {
		return nil, err
	}
	defer d.endAuth()
	notice, err := unresolved(d.db, i.ID)
	if err != nil {
		return nil, err
	}
	if notice == nil && (reviewed != 0 || reportedAt != "") || notice != nil && reportedAt != notice.ReportedAt {
		return nil, errors.New("发送记录的核对状态已变更。请返回编辑并重新预览，再决定是否继续。")
	}
	if notice != nil && reviewed != notice.ID {
		return nil, errors.New("这封草稿有一次提交结果待核对。请返回编辑并重新预览，先核对发件邮箱「已发送」、收件结果或服务商记录。")
	}
	var opt loginOptions
	if len(options) > 0 {
		opt = options[0]
	}
	smtpAccount, id, err := d.smtpLogin(i.Sender)
	if err != nil {
		return nil, err
	}
	var token string
	if smtpAccount != nil {
		err = d.checkStoredSMTP(ctx, *smtpAccount, id)
	} else {
		token, id, err = d.identifyWith(ctx, i.Sender, 0, opt)
	}
	if err != nil {
		return nil, err
	}
	transport := d.transportFor(id, i.Sender)
	key := rand.Text()
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	p := &approval{key: key, token: token, mail: i, files: files, accountID: id, transport: transport, smtp: smtpAccount, expires: smtpApprovalExpiry()}
	if smtpAccount == nil && !d.lastAuthExpiry.IsZero() && d.lastAuthExpiry.Add(-5*time.Second).Before(p.expires) {
		p.expires = d.lastAuthExpiry.Add(-5 * time.Second)
	}
	d.pending = p
	p.timer = time.AfterFunc(2*time.Minute, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.pending != nil && d.pending.key == key {
			d.pending = nil
		}
	})
	return map[string]string{"ticket": key, "account": i.Sender}, nil
}

func (d *desk) finish(ctx context.Context, key string, confirm bool) (any, error) {
	d.mu.Lock()
	p := d.pending
	if p == nil || p.key != key {
		d.mu.Unlock()
		return nil, &deliveryError{"unknown", "确认已过期或已使用，请核对发送记录"}
	}
	d.pending = nil
	if p.timer != nil {
		p.timer.Stop()
	}
	if p.expired() && confirm {
		d.mu.Unlock()
		return nil, errors.New("确认已过期，未提交。请重新登录")
	}
	d.busy = confirm
	d.mu.Unlock()
	if !confirm {
		return true, nil
	}
	defer d.endAuth()
	i := p.mail
	id, err := accountKey(d.db, i.Sender)
	if err != nil || id != p.accountID {
		return nil, errors.New("发件邮箱已变更，未提交")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	logID, err := reserveAttempt(ctx, d.db, p)
	if err != nil {
		return nil, err
	}
	// Once explicitly confirmed, finishing the request and writing its outcome
	// must not depend on the user keeping a browser tab open.
	if p.smtp != nil {
		err = d.sendSMTP(context.WithoutCancel(ctx), *p.smtp, i, p.files)
	} else if p.transport == "outlook" {
		err = submitOutlookMail(context.WithoutCancel(ctx), d.transport, p.token, i, p.files)
	} else {
		err = submitMail(context.WithoutCancel(ctx), d.transport, p.token, i, p.files)
	}
	if shouldMarkReauth(err) {
		d.markReauth(p.accountID)
	}
	status := acceptedLabel
	if p.smtp != nil {
		status = acceptedSMTPLabel
	}
	if p.transport == "outlook" {
		status = acceptedOutlookLabel
	}
	if err != nil {
		status = err.Error()
	}
	errLog := recordResult(d.db, logID, status, i, deliveryState(err))
	if err != nil {
		if errLog != nil {
			return nil, &deliveryError{"unknown", err.Error() + " 更新本地记录失败，请先核对已发送邮件。"}
		}
		return nil, err
	}
	msg := "微软已接受邮件，最终送达请以收件箱为准"
	if p.smtp != nil {
		msg = "SMTP 服务器已接受邮件，最终送达请以收件箱或退信为准；部分服务商不会自动保存到「已发送」"
	}
	if errLog != nil {
		msg += "；更新本地记录失败，请先核对已发送邮件"
	}
	return map[string]string{"message": msg}, nil
}

func recordResult(db *sql.DB, id int64, status string, i item, state string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE items SET label=?,updated=? WHERE id=? AND kind='log'", status, timestamp(), id)
	if err != nil {
		return err
	}
	if err = changed(result); err != nil {
		return err
	}
	if state == "unsent" {
		state = "rejected"
	}
	result, err = tx.Exec("UPDATE delivery_results SET state=? WHERE log_id=?", state, id)
	if err != nil {
		return err
	}
	if err = changed(result); err != nil {
		return err
	}
	if state == "accepted" && i.ID > 0 {
		_, err = tx.Exec("DELETE FROM items WHERE kind='draft' AND id=? AND updated=?", i.ID, i.Updated)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
