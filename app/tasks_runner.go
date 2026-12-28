package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const maxConsecutiveSenderRejects = 5

var errTaskSenderMissing = errors.New("发件邮箱已更改或删除")

// taskSenderPool coordinates fair round-robin sender acquisition across
// concurrent workers while allowing faulty/rate-limited senders to be retired
// live without stalling healthy senders or deadlocking waiting workers.
type taskSenderPool struct {
	mu             sync.Mutex
	cond           *sync.Cond
	queue          []taskSender
	active         int
	retired        int
	rejectedStreak map[int64]int
	closed         bool
}

func newTaskSenderPool(senders []taskSender) *taskSenderPool {
	p := &taskSenderPool{
		queue:          append([]taskSender(nil), senders...),
		active:         len(senders),
		rejectedStreak: make(map[int64]int),
	}
	p.cond = sync.NewCond(&p.mu)
	if p.active == 0 {
		p.closed = true
	}
	return p
}

func (p *taskSenderPool) acquire() (taskSender, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.queue) == 0 && p.active > 0 && !p.closed {
		p.cond.Wait()
	}
	if p.closed || p.active <= 0 || len(p.queue) == 0 {
		return taskSender{}, false
	}
	sender := p.queue[0]
	p.queue = p.queue[1:]
	return sender, true
}

func (p *taskSenderPool) release(sender taskSender) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.queue = append(p.queue, sender)
	p.cond.Signal()
}

func (p *taskSenderPool) retire(sender taskSender) (remaining int, retired int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active > 0 {
		p.active--
	}
	p.retired++
	delete(p.rejectedStreak, sender.ID)
	if p.active <= 0 {
		p.closed = true
		p.cond.Broadcast()
	}
	return p.active, p.retired
}

func (p *taskSenderPool) recordResult(senderID int64, state string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch state {
	case "accepted":
		delete(p.rejectedStreak, senderID)
		return 0
	case "rejected":
		p.rejectedStreak[senderID]++
		return p.rejectedStreak[senderID]
	default:
		return 0
	}
}

func (p *taskSenderPool) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		p.cond.Broadcast()
	}
}

func (p *taskSenderPool) stats() (active int, retired int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active, p.retired
}

// A persisted snapshot is revalidated before allocating workers. Database
// corruption must not turn an empty sender pool into a blocked background job.
func validateTaskSnapshot(s taskSummary) error {
	invalid := errors.New("任务快照格式异常，未启动；请核对后重新创建任务")
	if len(s.Senders) < 1 || len(s.Senders) > maxTaskSenders || s.Concurrency < 1 || s.Concurrency > maxTaskConcurrency || s.Concurrency > len(s.Senders) || s.Total < 1 || s.Total > maxTaskRecipients || s.Goal < 1 || s.Goal > maxTaskRecipients || s.Total > s.Goal || validateTaskPacing(s.DelayMinMs, s.DelayMaxMs) != nil {
		return invalid
	}
	ids := map[int64]bool{}
	addresses := map[string]bool{}
	for _, sender := range s.Senders {
		key := strings.ToLower(sender.Sender)
		if sender.ID <= 0 || ids[sender.ID] || !address(sender.Sender) || !draftAddress(sender.Sender) || addresses[key] {
			return invalid
		}
		ids[sender.ID], addresses[key] = true, true
	}
	return nil
}

// Background work may use an existing silent session, never initiate a login UI.
func (d *desk) taskCredential(ctx context.Context, sender taskSender) (*approval, error) {
	p, _, err := d.taskCredentialWithExpiry(ctx, sender)
	return p, err
}

func (d *desk) taskCredentialWithExpiry(ctx context.Context, sender taskSender) (*approval, time.Time, error) {
	var current item
	current.ID = sender.ID
	current.Kind = "account"
	if err := d.db.QueryRow("SELECT sender,updated FROM items WHERE id=? AND kind='account'", sender.ID).Scan(&current.Sender, &current.Updated); err != nil || !strings.EqualFold(current.Sender, sender.Sender) {
		return nil, time.Time{}, errors.New("发件邮箱已更改或删除，请重新创建任务")
	}
	row, persist, err := d.accountLogin(current)
	if err != nil {
		return nil, time.Time{}, err
	}
	if row == nil || row.State == "reauth" {
		return nil, time.Time{}, errors.New("发件邮箱未连接或需重新授权，请先在邮箱管理核对")
	}
	p := &approval{accountID: sender.ID, transport: "graph"}
	if row.Mode == "smtp" {
		if row.Content.SMTP == nil {
			return nil, time.Time{}, errors.New("SMTP 配置不可用，请重新连接")
		}
		q, e := validateSMTP(*row.Content.SMTP)
		if e != nil || !strings.EqualFold(q.Sender, current.Sender) {
			return nil, time.Time{}, errors.New("SMTP 配置不可用，请重新连接")
		}
		p.smtp = &q
		p.transport = "smtp"
		return p, time.Time{}, nil
	}
	if row.Content.External != nil {
		s := *row.Content.External
		if !s.Expires.After(time.Now().Add(30 * time.Second)) {
			if s.Refresh == "" {
				return nil, time.Time{}, errors.New("令牌已过期且没有刷新令牌，请先重新授权")
			}
			fresh, e := d.renewAuthorization(ctx, current, *row, persist)
			if e != nil {
				return nil, time.Time{}, e
			}
			s = *fresh.Content.External
		}
		if s.Token == "" || !strings.EqualFold(s.Sender, current.Sender) {
			return nil, time.Time{}, errors.New("发件授权身份不匹配，请重新核对")
		}
		p.token = s.Token
		if s.Transport == "outlook" {
			p.transport = "outlook"
		}
		return p, s.Expires, nil
	}
	if row.Mode != "msal" || len(row.Content.SDK) == 0 || d.sessionLogin == nil {
		return nil, time.Time{}, errors.New("此邮箱没有可供任务使用的静默登录缓存，请先在邮箱管理连接")
	}
	fresh, err := d.renewAuthorization(ctx, current, *row, persist)
	if err != nil {
		return nil, time.Time{}, err
	}
	p.token = fresh.Token
	return p, fresh.Content.Expires, nil
}

func (d *desk) startTask(ctx context.Context, q taskRequest, resume bool) (any, error) {
	if !q.Confirm {
		return nil, errors.New("请核对任务快照并明确确认开始发送")
	}
	if err := d.beginAuth(); err != nil {
		return nil, err
	}
	launched := false
	defer func() {
		if !launched {
			d.endAuth()
		}
	}()
	d.tasks.mu.Lock()
	defer d.tasks.mu.Unlock()
	if d.tasks.id != 0 {
		return nil, errors.New("已有任务运行中，请先暂停或取消")
	}
	s, err := d.taskSummary(q.ID)
	if err != nil {
		return nil, err
	}
	if err = validateTaskSnapshot(s); err != nil {
		return nil, err
	}
	if q.Updated == "" || q.Updated != s.Updated {
		return nil, errors.New("任务状态已变化，请刷新后重新核对")
	}
	if (!resume && s.State != "draft") || (resume && s.State != "paused" && s.State != "interrupted") {
		return nil, errors.New("当前任务状态不支持此操作")
	}
	if s.Pending == 0 {
		return nil, errors.New("没有未尝试的收件人，已提交及结果未知的邮件不会重发")
	}
	// Local preflight only: batch load + parallel DPAPI decryption avoids N+1
	// SQL queries when launching tasks over hundreds of sender mailboxes.
	entries, err := d.loadAllAccountSessions(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]accountSessionEntry, len(entries))
	for _, entry := range entries {
		byID[entry.Account.ID] = entry
	}
	nowPreflight := time.Now()
	usableSenders := make([]taskSender, 0, len(s.Senders))
	skippedSenders := 0
	var firstSenderErr error
	recordSkip := func(err error) {
		skippedSenders++
		if firstSenderErr == nil {
			firstSenderErr = err
		}
	}
	for _, sender := range s.Senders {
		entry, ok := byID[sender.ID]
		if !ok || !strings.EqualFold(entry.Account.Sender, sender.Sender) {
			recordSkip(errors.New("任务发件邮箱已更改或删除，请重新创建任务"))
			continue
		}
		if entry.Err != nil {
			recordSkip(entry.Err)
			continue
		}
		row := entry.Row
		if row == nil || row.State == "reauth" {
			recordSkip(fmt.Errorf("%s 未连接或需要重新授权", sender.Sender))
			continue
		}
		if s.Rules != nil && s.Rules.UseAllAvailableSenders && !d.taskSenderLocallyUsable(entry.Account.Sender, row, nowPreflight) {
			recordSkip(fmt.Errorf("%s 的本地发件配置已不可用，请先在邮箱管理核对", sender.Sender))
			continue
		}
		if row.Mode != "smtp" && row.Content.External == nil && (row.Mode != "msal" || len(row.Content.SDK) == 0 || d.sessionLogin == nil) {
			recordSkip(fmt.Errorf("%s 缺少静默授权，请先在邮箱管理连接", sender.Sender))
			continue
		}
		usableSenders = append(usableSenders, sender)
	}
	if len(usableSenders) == 0 {
		if firstSenderErr != nil {
			return nil, firstSenderErr
		}
		return nil, errors.New("没有可用的发件邮箱，请先在邮箱管理核对")
	}
	var blob []byte
	var format string
	if err = d.db.QueryRow("SELECT body,format FROM mail_tasks WHERE id=?", q.ID).Scan(&blob, &format); err != nil {
		return nil, err
	}
	body, err := winProtect(blob, taskBodyContext(q.ID), true)
	if err != nil {
		return nil, errors.New("任务正文无法读取，未启动")
	}
	defer clear(body)
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	now := nextRevision(s.Updated)
	startNote := ""
	if skippedSenders > 0 {
		startNote = fmt.Sprintf("已自动跳过 %d 个不可用发件邮箱，其余 %d 个正在并发发送", skippedSenders, len(usableSenders))
	}
	res, err := d.db.Exec("UPDATE mail_tasks SET state='running',updated=?,note=? WHERE id=? AND updated=?", now, startNote, q.ID, q.Updated)
	if err != nil {
		return nil, err
	}
	if err = changed(res); err != nil {
		return nil, err
	}
	credCache := newTaskCredentialCache()
	credCache.prewarmFromEntries(usableSenders, byID)
	senderPool := newTaskSenderPool(usableSenders)
	pacer := newTaskPacer(s.DelayMinMs, s.DelayMaxMs)
	s.State, s.Updated, s.Note = "running", now, startNote
	d.tasks.id = q.ID
	d.tasks.stop = ""
	d.tasks.note = ""
	d.tasks.done = make(chan struct{})
	d.tasks.authCtx, d.tasks.cancelAuth = context.WithCancel(context.Background())
	d.tasks.pool = senderPool
	d.tasks.pacer = pacer
	launched = true
	go d.runTask(s, string(body), format, credCache, senderPool, pacer, len(usableSenders), skippedSenders)
	return s, nil
}

func (d *desk) controlTask(q taskRequest, target string) (any, error) {
	d.tasks.mu.Lock()
	defer d.tasks.mu.Unlock()
	s, err := d.taskSummary(q.ID)
	if err != nil {
		return nil, err
	}
	if q.Updated == "" || q.Updated != s.Updated {
		return nil, errors.New("任务状态已变化，请刷新后重试")
	}
	next := target
	if d.tasks.id == q.ID {
		if target == "paused" && d.tasks.stop == "cancelled" {
			return nil, errors.New("任务已请求取消，请等待正在提交的邮件结束")
		}
		d.tasks.stop = target
		if d.tasks.cancelAuth != nil {
			d.tasks.cancelAuth()
		}
		if d.tasks.pool != nil {
			d.tasks.pool.close()
		}
		if d.tasks.pacer != nil {
			d.tasks.pacer.close()
		}
		if target == "paused" {
			next = "pausing"
		} else {
			next = "cancelling"
		}
	} else {
		if target == "paused" {
			return nil, errors.New("只有运行中的任务可以暂停")
		}
		if s.State == "completed" || s.State == "cancelled" {
			return nil, errors.New("任务已经结束")
		}
	}
	now := nextRevision(s.Updated)
	note := "已停止领取新邮件，正在等待已提交的邮件结束；关闭窗口不能撤回邮件"
	if d.tasks.id != q.ID {
		note = "任务已取消，未尝试的收件人不会发送"
	}
	res, err := d.db.Exec("UPDATE mail_tasks SET state=?,updated=?,note=? WHERE id=? AND updated=?", next, now, note, q.ID, q.Updated)
	if err != nil {
		return nil, err
	}
	if err = changed(res); err != nil {
		return nil, err
	}
	s.State, s.Updated, s.Note = next, now, note
	return s, nil
}

// claimTaskRecipient reserves both queue ownership and the conservative unknown
// delivery log in the same transaction, before any submission bytes are sent.
func (d *desk) claimTaskRecipient(s taskSummary, p *approval, body, format string) (int64, error) {
	d.tasks.mu.Lock()
	defer d.tasks.mu.Unlock()
	if d.tasks.id != s.ID || d.tasks.stop != "" {
		return 0, nil
	}
	if d.stopping != nil && d.stopping.Err() != nil {
		d.tasks.stop = "paused"
		d.tasks.note = "程序正在退出，未尝试条目已停止"
		return 0, nil
	}
	tx, err := d.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var recipientID int64
	var email string
	err = tx.QueryRow("SELECT id,email FROM task_recipients WHERE task_id=? AND state='pending' ORDER BY id LIMIT 1", s.ID).Scan(&recipientID, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var sender string
	if err = tx.QueryRow("SELECT sender FROM items WHERE id=? AND kind='account'", p.accountID).Scan(&sender); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errTaskSenderMissing
		}
		return 0, err
	}
	now := timestamp()
	var i item
	if s.RandomTemplateMode {
		i, _, err = loadRecipientPoolTemplate(tx, s.ID, recipientID, sender, email)
		if err != nil {
			return 0, err
		}
	} else {
		i = item{Kind: "draft", Sender: sender, Recipient: email, Subject: s.Subject, Body: body, Format: format}
		i, err = taskRecipientMail(tx, s.ID, recipientID, email, i, s.AutomaticParameters)
		if err != nil {
			return 0, err
		}
	}
	if err = validate(i, true); err != nil {
		return 0, err
	}
	i, err = normalizeContent(i)
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec("INSERT INTO items(kind,sender,recipient,subject,label,updated) VALUES('log',?,?,?,?,?)", sender, email, i.Subject, "任务提交，状态待核对", now)
	if err != nil {
		return 0, err
	}
	logID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec("INSERT INTO delivery_results(log_id,draft_id,revision,state) VALUES(?,NULL,'','unknown')", logID); err != nil {
		return 0, err
	}
	if _, err = tx.Exec("INSERT INTO delivery_channels(log_id,channel) VALUES(?,?)", logID, p.transport); err != nil {
		return 0, err
	}
	res, err = tx.Exec("UPDATE task_recipients SET state='sending',sender=?,updated=?,log_id=? WHERE id=? AND state='pending'", sender, now, logID, recipientID)
	if err != nil {
		return 0, err
	}
	if err = changed(res); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	p.mail = i
	return recipientID, nil
}

func taskResultMessage(err error, transport string) (string, string) {
	state := deliveryState(err)
	if err == nil {
		switch transport {
		case "smtp":
			return "accepted", acceptedSMTPLabel
		case "outlook":
			return "accepted", acceptedOutlookLabel
		default:
			return "accepted", acceptedLabel
		}
	}
	switch state {
	case "unauthorized":
		return state, "未获发信授权，任务已暂停；请在邮箱管理核对授权"
	case "throttled":
		return state, "服务商限流，任务已暂停，不会自动重试或更换账号重发"
	case "unknown":
		return state, "提交结果待核对，不会自动重发"
	default:
		return "rejected", "服务器未接受本次邮件；不会自动重试"
	}
}

func (d *desk) finishTaskRecipient(id int64, state, message string) error {
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var logID int64
	if err = tx.QueryRow("SELECT log_id FROM task_recipients WHERE id=? AND state='sending'", id).Scan(&logID); err != nil {
		return err
	}
	now := timestamp()
	if _, err = tx.Exec("UPDATE items SET label=?,updated=? WHERE id=? AND kind='log'", message, now, logID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE delivery_results SET state=? WHERE log_id=?", state, logID); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE task_recipients SET state=?,message=?,updated=? WHERE id=? AND state='sending'", state, message, now, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *desk) pauseTaskRuntime(note string) {
	d.tasks.mu.Lock()
	defer d.tasks.mu.Unlock()
	if d.tasks.stop != "cancelled" {
		d.tasks.stop = "paused"
	}
	if d.tasks.cancelAuth != nil {
		d.tasks.cancelAuth()
	}
	if d.tasks.pool != nil {
		d.tasks.pool.close()
	}
	if d.tasks.pacer != nil {
		d.tasks.pacer.close()
	}
	if d.tasks.note == "" {
		d.tasks.note = note
	}
}

func (d *desk) taskIsStopped() bool {
	d.tasks.mu.Lock()
	defer d.tasks.mu.Unlock()
	return d.tasks.stop != "" || d.tasks.id == 0
}

func (d *desk) runTask(s taskSummary, body, format string, credCache *taskCredentialCache, senderPool *taskSenderPool, pacer *taskPacer, usableCount, skippedAtStart int) {
	d.tasks.mu.Lock()
	authCtx := d.tasks.authCtx
	d.tasks.mu.Unlock()
	if senderPool == nil {
		senderPool = newTaskSenderPool(s.Senders)
		usableCount = len(s.Senders)
	}
	if pacer == nil {
		pacer = newTaskPacer(s.DelayMinMs, s.DelayMaxMs)
	}
	if pacer != nil {
		defer pacer.close()
	}
	if credCache == nil {
		credCache = newTaskCredentialCache()
	}
	defer credCache.clearAll()
	workerCount := s.Concurrency
	if workerCount > usableCount {
		workerCount = usableCount
	}
	if workerCount < 1 {
		workerCount = 1
	}
	var workers sync.WaitGroup
	for range workerCount {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for !d.taskIsStopped() {
				sender, ok := senderPool.acquire()
				if !ok || d.taskIsStopped() {
					return
				}
				p, cached := credCache.get(sender.ID)
				if !cached {
					ctx, cancel := context.WithTimeout(authCtx, 60*time.Second)
					var expires time.Time
					var err error
					p, expires, err = d.taskCredentialWithExpiry(ctx, sender)
					cancel()
					if err != nil {
						if d.taskIsStopped() {
							senderPool.release(sender)
							return
						}
						credCache.evict(sender.ID)
						remaining, _ := senderPool.retire(sender)
						if remaining == 0 {
							d.pauseTaskRuntime("发件邮箱授权不可用，未领取新邮件；请先在邮箱管理核对后继续")
							return
						}
						// Retire only the unhealthy sender and keep concurrent sending running.
						continue
					}
					credCache.put(sender.ID, p, expires)
				}
				if pacer != nil {
					if !hasPendingTaskRecipient(d.db, s.ID) {
						senderPool.release(sender)
						senderPool.close()
						pacer.close()
						return
					}
					if !pacer.wait(authCtx) || d.taskIsStopped() {
						senderPool.release(sender)
						return
					}
				}
				id, err := d.claimTaskRecipient(s, p, body, format)
				if err != nil {
					if errors.Is(err, errTaskSenderMissing) {
						credCache.evict(sender.ID)
						remaining, _ := senderPool.retire(sender)
						if remaining == 0 {
							d.pauseTaskRuntime("发件邮箱已更改或删除，未领取新邮件；请核对邮箱管理")
							return
						}
						continue
					}
					senderPool.release(sender)
					d.pauseTaskRuntime("本地队列写入失败，已停止新提交；请核对磁盘与记录后继续")
					return
				}
				if id == 0 {
					senderPool.release(sender)
					senderPool.close()
					if pacer != nil {
						pacer.close()
					}
					return
				}
				// Once a recipient is reserved, pause/cancel only stops future claims.
				// The existing request is allowed to reach a final status and persist it.
				ctx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
				if p.smtp != nil {
					err = d.sendSMTP(ctx, *p.smtp, p.mail, nil)
				} else if p.transport == "outlook" {
					err = submitOutlookMail(ctx, d.transport, p.token, p.mail, nil)
				} else {
					err = submitMail(ctx, d.transport, p.token, p.mail, nil)
				}
				cancel()
				state, message := taskResultMessage(err, p.transport)
				reasonTag := shortDeliveryReason(err)
				retireSender := false
				switch state {
				case "unauthorized":
					credCache.evict(sender.ID)
					if shouldMarkReauth(err) {
						d.markReauth(sender.ID)
					}
					retireSender = true
				case "throttled":
					retireSender = true
				case "rejected":
					if senderPool.recordResult(sender.ID, state) >= maxConsecutiveSenderRejects {
						retireSender = true
					}
				case "accepted":
					senderPool.recordResult(sender.ID, state)
				}
				if retireSender {
					remaining, _ := senderPool.retire(sender)
					if remaining == 0 {
						if state == "rejected" {
							d.pauseTaskRuntime("发件邮箱连续被拒，任务已暂停；请核对邮箱状态与模板内容")
						} else if reasonTag != "" {
							d.pauseTaskRuntime(message + "（" + reasonTag + "）")
						} else {
							d.pauseTaskRuntime(message)
						}
					} else {
						switch state {
						case "unauthorized":
							if shouldMarkReauth(err) {
								if reasonTag != "" {
									message = "该发件邮箱未获授权（" + reasonTag + "），已标记需重新授权并剔除本轮发件池，本封不自动重发"
								} else {
									message = "该发件邮箱未获授权，已自动剔除本轮发件池，本封不自动重发"
								}
							} else {
								if reasonTag != "" {
									message = "该发件邮箱发信受限（" + reasonTag + "），仅剔除本轮发件池并保留授权，本封不自动重发"
								} else {
									message = "该发件邮箱发信受限，仅剔除本轮发件池并保留授权，本封不自动重发"
								}
							}
						case "throttled":
							if reasonTag != "" {
								message = "该发件邮箱触发限流（" + reasonTag + "），已自动剔除本轮发件池，本封不自动重发"
							} else {
								message = "该发件邮箱触发限流，已自动剔除本轮发件池，本封不自动重发"
							}
						}
					}
				}
				if e := d.finishTaskRecipient(id, state, message); e != nil {
					d.pauseTaskRuntime("结果记录写入失败，已尝试条目保留待核对，绝不自动重发")
					if !retireSender {
						senderPool.release(sender)
					}
					return
				}
				p.token = ""
				p.smtp = nil
				if !retireSender {
					senderPool.release(sender)
				}
			}
		}()
	}
	workers.Wait()
	_, retiredCount := senderPool.stats()
	totalSkipped := skippedAtStart + retiredCount
	d.tasks.mu.Lock()
	done := d.tasks.done
	state, note := d.tasks.stop, d.tasks.note
	var pending int
	if err := d.db.QueryRow("SELECT count(*) FROM task_recipients WHERE task_id=? AND state='pending'", s.ID).Scan(&pending); err != nil {
		state = "interrupted"
		note = "本地结果读取失败，请重启后核对任务"
	}
	_, _ = d.db.Exec("UPDATE task_recipients SET state='unknown',message='结果记录未完成，待人工核对，不会自动重发',updated=? WHERE task_id=? AND state='sending'", timestamp(), s.ID)
	if state == "cancelled" {
		if note == "" {
			note = "任务已取消，未尝试条目不会发送"
		}
	} else if state == "interrupted" {
	} else if pending == 0 {
		state = "completed"
		if totalSkipped > 0 {
			note = fmt.Sprintf("已完成；本轮自动剔除 %d 个异常/限流发件邮箱，其余健康邮箱继续完成了发送", totalSkipped)
		}
	} else {
		state = "paused"
		if note == "" {
			if totalSkipped > 0 {
				note = fmt.Sprintf("任务已暂停（本轮已自动跳过 %d 个异常/限流发件邮箱）；继续时只处理尚未尝试的客户", totalSkipped)
			} else {
				note = "任务已暂停；继续时只处理尚未尝试的客户"
			}
		}
	}
	_, _ = d.db.Exec("UPDATE mail_tasks SET state=?,updated=?,note=? WHERE id=?", state, timestamp(), note, s.ID)
	d.tasks.id = 0
	d.tasks.stop = ""
	d.tasks.note = ""
	d.tasks.done = nil
	d.tasks.pool = nil
	d.tasks.pacer = nil
	if d.tasks.cancelAuth != nil {
		d.tasks.cancelAuth()
	}
	d.tasks.cancelAuth = nil
	d.tasks.authCtx = nil
	d.tasks.mu.Unlock()
	d.endAuth()
	close(done)
}

func (d *desk) stopTasks(ctx context.Context) error {
	d.tasks.mu.Lock()
	if d.tasks.id == 0 {
		d.tasks.mu.Unlock()
		return nil
	}
	d.tasks.stop = "paused"
	if d.tasks.cancelAuth != nil {
		d.tasks.cancelAuth()
	}
	if d.tasks.pool != nil {
		d.tasks.pool.close()
	}
	if d.tasks.pacer != nil {
		d.tasks.pacer.close()
	}
	d.tasks.note = "程序退出，任务已暂停；重启后不会自动发送"
	done := d.tasks.done
	d.tasks.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
