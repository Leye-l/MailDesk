package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
)

const maxTaskRecipients = 10000
const maxTaskSenders = 10000

type taskRequest struct {
	ID, TemplateID                                                          int64
	Updated, Name, CustomerGroup, TemplateUpdated, Query, Status, CreateKey string
	SenderIDs, CustomerIDs                                                  []int64
	AllCustomers, Confirm                                                   bool
	Goal, Concurrency, Page                                                 int
	PageSize                                                                int               `json:",omitempty"`
	LevelOrder                                                              string            `json:",omitempty"`
	SentPolicy                                                              string            `json:",omitempty"`
	UseAllAvailableSenders                                                  bool              `json:",omitempty"`
	TemplateValues                                                          map[string]string `json:",omitempty"`
	AutoRecipientParameters                                                 bool              `json:",omitempty"`
	SourceQQGroupID                                                         string            `json:",omitempty"`
	ProbeEmail                                                              string            `json:",omitempty"`
	RandomTemplateMode                                                      bool              `json:",omitempty"`
	TemplateIDs                                                             []int64           `json:",omitempty"`
	DelayMinMs                                                              int               `json:",omitempty"`
	DelayMaxMs                                                              int               `json:",omitempty"`
}

type taskSender struct {
	ID     int64  `json:"id"`
	Sender string `json:"sender"`
}

// This runtime is deliberately not restored from disk. Restarted work requires
// a new explicit resume and never reclaims an attempted recipient.
type taskRuntime struct {
	mu         sync.Mutex
	id         int64
	stop, note string
	done       chan struct{}
	authCtx    context.Context
	cancelAuth context.CancelFunc
	pool       *taskSenderPool
	pacer      *taskPacer
}

type taskSummary struct {
	ID                  int64        `json:"id"`
	Name                string       `json:"name"`
	State               string       `json:"state"`
	Subject             string       `json:"subject"`
	TemplateName        string       `json:"templateName"`
	Goal                int          `json:"goal"`
	Concurrency         int          `json:"concurrency"`
	Total               int          `json:"total"`
	Accepted            int          `json:"accepted"`
	Rejected            int          `json:"rejected"`
	Unauthorized        int          `json:"unauthorized"`
	Throttled           int          `json:"throttled"`
	Unknown             int          `json:"unknown"`
	Pending             int          `json:"pending"`
	Sending             int          `json:"sending"`
	Created             string       `json:"created"`
	Updated             string       `json:"updated"`
	Note                string       `json:"note"`
	Senders             []taskSender `json:"senders"`
	Rules               *taskRules   `json:"rules,omitempty"`
	AutomaticParameters bool         `json:"automaticParameters,omitempty"`
	ProbeEmail          string       `json:"probeEmail,omitempty"`
	ProbePosition       int          `json:"probePosition,omitempty"`
	RandomTemplateMode  bool         `json:"randomTemplateMode,omitempty"`
	RandomTemplateCount int          `json:"randomTemplateCount,omitempty"`
	RandomTemplateNames []string     `json:"randomTemplateNames,omitempty"`
	DelayMinMs          int          `json:"delayMinMs,omitempty"`
	DelayMaxMs          int          `json:"delayMaxMs,omitempty"`
}

func initTasks(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS mail_tasks(
 id INTEGER PRIMARY KEY AUTOINCREMENT,name TEXT NOT NULL,state TEXT NOT NULL,
 subject TEXT NOT NULL,body BLOB NOT NULL,format TEXT NOT NULL,template_name TEXT NOT NULL,
 goal INTEGER NOT NULL,concurrency INTEGER NOT NULL,senders TEXT NOT NULL,total INTEGER NOT NULL,
 created TEXT NOT NULL,updated TEXT NOT NULL,note TEXT NOT NULL DEFAULT '',create_key TEXT UNIQUE,request_hash BLOB);
 CREATE INDEX IF NOT EXISTS mail_tasks_recency ON mail_tasks(updated DESC,id DESC);
 CREATE TABLE IF NOT EXISTS task_recipients(
 id INTEGER PRIMARY KEY AUTOINCREMENT,task_id INTEGER NOT NULL REFERENCES mail_tasks(id) ON DELETE CASCADE,
 email TEXT COLLATE NOCASE NOT NULL,sender TEXT NOT NULL DEFAULT '',state TEXT NOT NULL DEFAULT 'pending',
 message TEXT NOT NULL DEFAULT '',updated TEXT NOT NULL,log_id INTEGER REFERENCES items(id) ON DELETE SET NULL,
 UNIQUE(task_id,email));
 CREATE INDEX IF NOT EXISTS task_recipient_queue ON task_recipients(task_id,state,id);`)
	if err != nil {
		return err
	}
	if err = initTaskRules(db); err != nil {
		return err
	}
	if err = initTaskProbeEmails(db); err != nil {
		return err
	}
	if err = initTaskRandomTemplates(db); err != nil {
		return err
	}
	if err = initTaskPacing(db); err != nil {
		return err
	}
	return initTaskRecipientParameters(db)
}

func recoverTasks(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := timestamp()
	if _, err = tx.Exec(`UPDATE task_recipients SET state='unknown',message='程序上次在提交期间退出，结果待核对，不会自动重发',updated=? WHERE state='sending'`, now); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE mail_tasks SET state='interrupted',updated=?,note='程序上次退出；仅未尝试的收件人可在明确确认后继续，未知结果不会重发' WHERE state IN ('running','pausing','cancelling')`, now); err != nil {
		return err
	}
	return tx.Commit()
}

func taskBodyContext(id int64) string { return fmt.Sprintf("MailDesk/tasks/v1/%d", id) }

func (d *desk) tasksAPI(ctx context.Context, op string, q taskRequest) (any, error) {
	switch op {
	case "tasksList":
		return d.listTasks(q)
	case "taskCreate":
		return d.createTask(ctx, q)
	case "taskAudiencePreview":
		return d.taskAudiencePreview(ctx, q)
	case "taskDetail":
		return d.taskDetail(q)
	case "taskStart":
		return d.startTask(ctx, q, false)
	case "taskResume":
		return d.startTask(ctx, q, true)
	case "taskPause":
		return d.controlTask(q, "paused")
	case "taskCancel":
		return d.controlTask(q, "cancelled")
	case "taskDelete":
		d.tasks.mu.Lock()
		defer d.tasks.mu.Unlock()
		if d.tasks.id == q.ID {
			return nil, errors.New("请先暂停或取消运行中的任务，等待正在提交的邮件结束")
		}
		res, err := d.db.Exec("DELETE FROM mail_tasks WHERE id=? AND updated=? AND state NOT IN ('running','pausing','cancelling')", q.ID, q.Updated)
		if err != nil {
			return nil, err
		}
		return true, changed(res)
	}
	return nil, errors.New("不支持的任务操作")
}

func scanTask(row interface{ Scan(...any) error }) (taskSummary, error) {
	var s taskSummary
	var senders string
	err := row.Scan(&s.ID, &s.Name, &s.State, &s.Subject, &s.TemplateName, &s.Goal, &s.Concurrency, &senders, &s.Total, &s.Created, &s.Updated, &s.Note)
	if err != nil {
		return s, err
	}
	if json.Unmarshal([]byte(senders), &s.Senders) != nil {
		return s, errors.New("任务发件邮箱快照格式异常")
	}
	return s, nil
}

const taskColumns = "id,name,state,subject,template_name,goal,concurrency,senders,total,created,updated,note"

func (d *desk) taskCounts(s *taskSummary) error {
	rows, err := d.db.Query("SELECT state,count(*) FROM task_recipients WHERE task_id=? GROUP BY state", s.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err = rows.Scan(&state, &n); err != nil {
			return err
		}
		switch state {
		case "pending":
			s.Pending = n
		case "sending":
			s.Sending = n
		case "accepted":
			s.Accepted = n
		case "rejected":
			s.Rejected = n
		case "unauthorized":
			s.Unauthorized = n
		case "throttled":
			s.Throttled = n
		case "unknown":
			s.Unknown = n
		}
	}
	return rows.Err()
}
func (d *desk) taskSummary(id int64) (taskSummary, error) {
	s, err := scanTask(d.db.QueryRow("SELECT "+taskColumns+" FROM mail_tasks WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("任务已删除或不存在")
	}
	if err != nil {
		return s, err
	}
	if err = d.taskCounts(&s); err != nil {
		return s, err
	}
	if err = loadTaskRules(d.db, &s); err != nil {
		return s, err
	}
	if err = loadTaskAutomaticParameters(d.db, &s); err != nil {
		return s, err
	}
	if err = loadTaskProbeEmail(d.db, &s); err != nil {
		return s, err
	}
	if err = loadTaskRandomTemplates(d.db, &s); err != nil {
		return s, err
	}
	if err = loadTaskPacing(d.db, &s); err != nil {
		return s, err
	}
	return s, nil
}
func (d *desk) listTasks(q taskRequest) (any, error) {
	if len(q.Query) > 128 || !utf8.ValidString(q.Query) {
		return nil, errors.New("任务搜索条件过长")
	}
	page := max(1, q.Page)
	where := " WHERE instr(lower(name||' '||subject),lower(?))>0"
	args := []any{strings.TrimSpace(q.Query)}
	if q.Status != "" {
		where += " AND state=?"
		args = append(args, q.Status)
	}
	var total int
	if err := d.db.QueryRow("SELECT count(*) FROM mail_tasks"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	page = min(page, max(1, (total+9)/10))
	vals := append(append([]any{}, args...), 10, (page-1)*10)
	rows, err := d.db.Query("SELECT "+taskColumns+" FROM mail_tasks"+where+" ORDER BY updated DESC,id DESC LIMIT ? OFFSET ?", vals...)
	if err != nil {
		return nil, err
	}
	items := []taskSummary{}
	for rows.Next() {
		s, e := scanTask(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		items = append(items, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range items {
		if err = d.taskCounts(&items[i]); err != nil {
			return nil, err
		}
		if err = loadTaskRules(d.db, &items[i]); err != nil {
			return nil, err
		}
		if err = loadTaskAutomaticParameters(d.db, &items[i]); err != nil {
			return nil, err
		}
		if err = loadTaskProbeEmail(d.db, &items[i]); err != nil {
			return nil, err
		}
		if err = loadTaskRandomTemplates(d.db, &items[i]); err != nil {
			return nil, err
		}
		if err = loadTaskPacing(d.db, &items[i]); err != nil {
			return nil, err
		}
	}
	return map[string]any{"items": items, "total": total, "page": page}, nil
}

func (d *desk) taskDetail(q taskRequest) (any, error) {
	s, err := d.taskSummary(q.ID)
	if err != nil {
		return nil, err
	}
	var blob []byte
	var format string
	if err = d.db.QueryRow("SELECT body,format FROM mail_tasks WHERE id=?", q.ID).Scan(&blob, &format); err != nil {
		return nil, err
	}
	body, err := winProtect(blob, taskBodyContext(q.ID), true)
	if err != nil {
		return nil, errors.New("任务正文读取失败，请使用原Windows用户打开")
	}
	defer clear(body)
	page := min(max(1, q.Page), max(1, (s.Total+19)/20))
	rows, err := d.db.Query(`SELECT r.id,r.email,r.sender,r.state,r.message,r.updated,coalesce(r.log_id,0),coalesce(p.template_name,'')
 FROM task_recipients r
 LEFT JOIN task_recipient_templates rt ON rt.recipient_id=r.id
 LEFT JOIN task_template_pool p ON p.id=rt.pool_id
 WHERE r.task_id=? ORDER BY r.id LIMIT 20 OFFSET ?`, q.ID, (page-1)*20)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, logID int64
		var email, sender, state, message, updated, tplName string
		if err = rows.Scan(&id, &email, &sender, &state, &message, &updated, &logID, &tplName); err != nil {
			return nil, err
		}
		entry := map[string]any{"id": id, "email": email, "sender": sender, "state": state, "message": message, "updated": updated, "logID": logID}
		if tplName != "" {
			entry["templateName"] = tplName
		}
		if s.ProbeEmail != "" && strings.EqualFold(email, s.ProbeEmail) {
			entry["isProbe"] = true
		}
		items = append(items, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	result := map[string]any{"task": s, "items": items, "total": s.Total, "page": page, "pageSize": 20, "body": string(body), "format": format}
	if s.ProbeEmail != "" {
		var pid, plogID int64
		var pemail, psender, pstate, pmessage, pupdated string
		err = d.db.QueryRow("SELECT id,email,sender,state,message,updated,coalesce(log_id,0) FROM task_recipients WHERE task_id=? AND email COLLATE NOCASE=?", q.ID, s.ProbeEmail).
			Scan(&pid, &pemail, &psender, &pstate, &pmessage, &pupdated, &plogID)
		if err == nil {
			result["probeRecipient"] = map[string]any{
				"id":       pid,
				"email":    pemail,
				"sender":   psender,
				"state":    pstate,
				"message":  pmessage,
				"updated":  pupdated,
				"logID":    plogID,
				"position": s.ProbePosition,
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if s.RandomTemplateMode && len(items) > 0 {
		first := items[0]
		i, tplName, e := loadRecipientPoolTemplate(d.db, s.ID, first["id"].(int64), "", first["email"].(string))
		if e != nil {
			return nil, e
		}
		result["body"], result["previewSubject"], result["format"] = i.Body, i.Subject, i.Format
		result["previewRecipient"], result["previewTemplateName"] = first["email"], tplName
	} else if s.AutomaticParameters {
		if len(items) == 0 {
			return nil, errors.New("任务自动参数缺少收件人，预览不可用")
		}
		first := items[0]
		i := item{Kind: "draft", Subject: s.Subject, Body: string(body), Format: format}
		i, err = taskRecipientMail(d.db, s.ID, first["id"].(int64), first["email"].(string), i, true)
		if err != nil {
			return nil, err
		}
		result["body"], result["previewSubject"] = i.Body, i.Subject
		result["previewRecipient"], result["automaticParameters"] = first["email"], true
	}
	return result, nil
}

func (d *desk) createTask(ctx context.Context, q taskRequest) (any, error) {
	q.Name = strings.TrimSpace(q.Name)
	if q.Name == "" || !singleLine(q.Name, 120) || len([]rune(q.Name)) > 60 {
		return nil, errors.New("请填写1–60字的任务名称")
	}
	allGoal := q.Goal == 0
	if q.Goal < 0 || q.Goal > maxTaskRecipients {
		return nil, fmt.Errorf("任务目标数量应为0–%d，0表示当前范围全部", maxTaskRecipients)
	}
	if allGoal {
		q.Goal = maxTaskRecipients
	}
	if q.Concurrency < 1 || q.Concurrency > maxTaskConcurrency || (!q.UseAllAvailableSenders && (len(q.SenderIDs) < 1 || len(q.SenderIDs) > maxTaskSenders || q.Concurrency > len(q.SenderIDs))) {
		return nil, fmt.Errorf("请选择发件邮箱，并发数应为1–%d且不超过所选邮箱数量", maxTaskConcurrency)
	}
	if !validLabel(q.CustomerGroup) || len(q.CustomerIDs) > maxTaskRecipients {
		return nil, errors.New("客户筛选条件无效或选择过多")
	}
	if !q.AllCustomers && len(q.CustomerIDs) == 0 {
		return nil, errors.New("请选择目标客户或客户分组")
	}
	if err := validateTaskRules(q); err != nil {
		return nil, err
	}
	if err := validateTaskPacing(q.DelayMinMs, q.DelayMaxMs); err != nil {
		return nil, err
	}
	probeEmail, err := validateProbeEmail(q.ProbeEmail)
	if err != nil {
		return nil, err
	}
	q.ProbeEmail = probeEmail
	if q.UseAllAvailableSenders {
		// The hidden client list is not authoritative for an automatic pool.
		q.SenderIDs = nil
	}
	if q.CreateKey != "" && !clientID.MatchString(q.CreateKey) {
		return nil, errors.New("任务创建标识格式不正确")
	}
	q.CreateKey = strings.ToLower(q.CreateKey)
	requestJSON, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if q.LevelOrder != "" || q.SentPolicy != "" || q.UseAllAvailableSenders || q.AutoRecipientParameters || q.SourceQQGroupID != "" || q.ProbeEmail != "" || q.RandomTemplateMode || len(q.TemplateIDs) > 0 || q.DelayMinMs > 0 || q.DelayMaxMs > 0 {
		// Legacy requests keep their byte-for-byte historical fingerprint. New
		// rules distinguish an explicit 10000 limit from Goal=0 (all), even
		// though both use the same bounded local selection budget below.
		requestJSON, err = json.Marshal(struct {
			Request json.RawMessage `json:"request"`
			AllGoal bool            `json:"allGoal"`
		}{Request: requestJSON, AllGoal: allGoal})
		if err != nil {
			return nil, err
		}
	}
	fingerprint := sha256.Sum256(requestJSON)
	// A replay returns its frozen sender/recipient snapshot even if credentials
	// were subsequently forgotten. Do this before resolving a dynamic pool.
	if q.CreateKey != "" {
		var prior int64
		var old []byte
		e := d.db.QueryRowContext(ctx, "SELECT id,request_hash FROM mail_tasks WHERE create_key=?", q.CreateKey).Scan(&prior, &old)
		if e == nil {
			if !bytes.Equal(old, fingerprint[:]) {
				return nil, errors.New("任务内容已变更，请重新检查并创建")
			}
			return d.taskSummary(prior)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
	}
	var automatic []taskSender
	if q.UseAllAvailableSenders {
		automatic, err = d.availableTaskSenders(ctx)
		if err != nil {
			return nil, err
		}
		if len(automatic) == 0 {
			return nil, errors.New("没有可用发件邮箱，请先在邮箱管理连接 SMTP 或静默授权")
		}
		if len(automatic) > maxTaskSenders {
			return nil, fmt.Errorf("可用发件邮箱超过%d个，请先整理邮箱池；未截断或创建任务", maxTaskSenders)
		}
		if q.Concurrency > len(automatic) {
			return nil, errors.New("并发数不能超过当前可用发件邮箱数量")
		}
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if q.CreateKey != "" {
		var prior int64
		var old []byte
		e := tx.QueryRowContext(ctx, "SELECT id,request_hash FROM mail_tasks WHERE create_key=?", q.CreateKey).Scan(&prior, &old)
		if e == nil {
			if !bytes.Equal(old, fingerprint[:]) {
				return nil, errors.New("任务内容已变更，请重新检查并创建")
			}
			if e = tx.Rollback(); e != nil {
				return nil, e
			}
			return d.taskSummary(prior)
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
	}
	var tmpl item
	var randomPool []resolvedPoolTemplate
	if q.RandomTemplateMode {
		randomPool, err = prepareRandomTemplatePool(ctx, tx, q.TemplateIDs)
		if err != nil {
			return nil, err
		}
		tmpl = item{
			Kind:    "template",
			Subject: randomPool[0].Subject,
			Body:    randomPool[0].Body,
			Format:  randomPool[0].Format,
			Label:   fmt.Sprintf("随机模板池（%d 个模板）", len(randomPool)),
		}
		q.AutoRecipientParameters = false
	} else {
		tmpl.ID = q.TemplateID
		tmpl.Kind = "template"
		var blob []byte
		if err = tx.QueryRowContext(ctx, "SELECT subject,body,format,label,updated FROM items WHERE id=? AND kind='template'", q.TemplateID).Scan(&tmpl.Subject, &blob, &tmpl.Format, &tmpl.Label, &tmpl.Updated); err != nil {
			return nil, errors.New("请选择一个已保存的邮件模板")
		}
		if q.TemplateUpdated == "" || q.TemplateUpdated != tmpl.Updated {
			return nil, errors.New("模板已在其他窗口修改，请重新选择并预览")
		}
		tmpl.Body, err = readBody(tmpl, blob)
		if err != nil {
			return nil, err
		}
		tmpl, err = normalizeContent(tmpl)
		if err != nil {
			return nil, err
		}
		tmpl, err = renderStaticTaskTemplate(tmpl, q.TemplateValues, q.AutoRecipientParameters)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(tmpl.Subject) == "" || !hasContent(tmpl) {
			return nil, errors.New("任务模板必须包含主题和正文")
		}
	}
	senders := []taskSender{}
	if q.UseAllAvailableSenders {
		for _, sender := range automatic {
			var current string
			if err = tx.QueryRowContext(ctx, "SELECT sender FROM items WHERE id=? AND kind='account'", sender.ID).Scan(&current); err != nil || !strings.EqualFold(current, sender.Sender) {
				return nil, errors.New("可用发件邮箱已变化，请重新预览后创建")
			}
			senders = append(senders, sender)
		}
	}
	seen := map[int64]bool{}
	for _, id := range q.SenderIDs {
		if seen[id] || id <= 0 {
			return nil, errors.New("发件邮箱选择重复或无效")
		}
		seen[id] = true
		var sender string
		if err = tx.QueryRowContext(ctx, "SELECT sender FROM items WHERE id=? AND kind='account'", id).Scan(&sender); err != nil {
			return nil, errors.New("发件邮箱已更改或删除，请刷新")
		}
		senders = append(senders, taskSender{ID: id, Sender: sender})
	}
	selector, err := taskAudienceSelector(tx, q)
	if err != nil {
		return nil, err
	}
	limit := q.Goal
	if allGoal {
		limit++
	}
	args := append(append([]any{}, selector.args...), limit)
	rows, err := tx.QueryContext(ctx, selector.cte+" SELECT email FROM eligible ORDER BY "+selector.order+" LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	emails := []string{}
	emailSeen := map[string]bool{}
	for rows.Next() {
		var email string
		if err = rows.Scan(&email); err != nil {
			rows.Close()
			return nil, err
		}
		if !address(email) {
			rows.Close()
			return nil, errors.New("客户名单包含无效邮箱，请先修正客户资料")
		}
		if !emailSeen[strings.ToLower(email)] {
			emails = append(emails, email)
			emailSeen[strings.ToLower(email)] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if len(emails) == 0 {
		return nil, errors.New("当前筛选没有可用客户")
	}
	if len(emails) > maxTaskRecipients {
		return nil, fmt.Errorf("当前范围超过%d位客户，请分组或填写明确数量上限", maxTaskRecipients)
	}
	emails, probePos, err := insertTaskProbeEmail(emails, q.ProbeEmail)
	if err != nil {
		return nil, err
	}
	q.Goal = len(emails)
	senderJSON, _ := json.Marshal(senders)
	now := timestamp()
	var createKey any
	if q.CreateKey != "" {
		createKey = q.CreateKey
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO mail_tasks(name,state,subject,body,format,template_name,goal,concurrency,senders,total,created,updated,create_key,request_hash) VALUES(?,'draft',?,X'00',?,?,?,?,?,?,?,?,?,?)", q.Name, tmpl.Subject, tmpl.Format, tmpl.Label, q.Goal, q.Concurrency, string(senderJSON), len(emails), now, now, createKey, fingerprint[:])
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	if q.AutoRecipientParameters {
		if _, err = tx.ExecContext(ctx, "INSERT INTO task_automatic_parameters(task_id,enabled) VALUES(?,1)", id); err != nil {
			return nil, err
		}
	}
	if q.LevelOrder != "" || q.SentPolicy != "" || q.UseAllAvailableSenders || q.SourceQQGroupID != "" {
		if _, err = tx.ExecContext(ctx, "INSERT INTO task_rules(task_id,level_order,sent_policy,use_all_senders) VALUES(?,?,?,?)", id, q.LevelOrder, q.SentPolicy, q.UseAllAvailableSenders); err != nil {
			return nil, err
		}
	}
	if err = writeTaskSourceQQGroup(tx, id, q.SourceQQGroupID); err != nil {
		return nil, err
	}
	if err = writeTaskProbeEmail(ctx, tx, id, q.ProbeEmail, probePos); err != nil {
		return nil, err
	}
	if err = writeTaskPacing(ctx, tx, id, q.DelayMinMs, q.DelayMaxMs); err != nil {
		return nil, err
	}
	if q.RandomTemplateMode {
		randomPool, err = writeTaskRandomTemplatePool(ctx, tx, id, randomPool)
		if err != nil {
			return nil, err
		}
	}
	sealed, err := winProtect([]byte(tmpl.Body), taskBodyContext(id), false)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE mail_tasks SET body=? WHERE id=?", sealed, id); err != nil {
		return nil, err
	}
	var autoTemplateFields []string
	var copyFieldsNeeded []string
	if q.RandomTemplateMode {
		for _, entry := range randomPool {
			copyFieldsNeeded = append(copyFieldsNeeded, entry.AutoFields...)
		}
	} else if q.AutoRecipientParameters && tmpl.Format == emailHTMLFormat {
		if autoTemplateFields, err = emailTemplateFields(tmpl.Subject, tmpl.Body); err != nil {
			return nil, err
		}
		copyFieldsNeeded = autoTemplateFields
	}
	copyPools, err := loadCopyPoolsForFields(ctx, tx, copyFieldsNeeded)
	if err != nil {
		return nil, err
	}
	usedCodes := map[string]bool{}
	for _, email := range emails {
		var recipientResult sql.Result
		if recipientResult, err = tx.ExecContext(ctx, "INSERT INTO task_recipients(task_id,email,updated) VALUES(?,?,?)", id, email, now); err != nil {
			return nil, err
		}
		if q.RandomTemplateMode {
			recipientID, e := recipientResult.LastInsertId()
			if e != nil {
				return nil, e
			}
			if err = assignRandomTemplateForRecipient(ctx, tx, id, recipientID, email, randomPool, usedCodes, copyPools); err != nil {
				return nil, err
			}
		} else if q.AutoRecipientParameters {
			recipientID, e := recipientResult.LastInsertId()
			if e != nil {
				return nil, e
			}
			if err = writeTaskRecipientParametersWithCopies(ctx, tx, id, recipientID, email, usedCodes, autoTemplateFields, copyPools); err != nil {
				return nil, err
			}
			// Validate every fully substituted subject/body before committing any
			// recipient. Oversized per-recipient subjects fail atomically here.
			if _, err = taskRecipientMail(tx, id, recipientID, email, tmpl, true); err != nil {
				return nil, err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return d.taskSummary(id)
}
