package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const maxRandomTemplatePool = 100

type resolvedPoolTemplate struct {
	PoolID     int64
	TemplateID int64
	Name       string
	Subject    string
	Body       string
	Format     string
	AutoParams bool
	AutoFields []string
}

func initTaskRandomTemplates(db *sql.DB) error {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS task_template_pool(
   id INTEGER PRIMARY KEY AUTOINCREMENT,
   task_id INTEGER NOT NULL REFERENCES mail_tasks(id) ON DELETE CASCADE,
   template_id INTEGER NOT NULL,
   template_name TEXT NOT NULL,
   subject TEXT NOT NULL,
   body BLOB NOT NULL,
   format TEXT NOT NULL,
   auto_params INTEGER NOT NULL DEFAULT 0
 );
 CREATE INDEX IF NOT EXISTS task_template_pool_task ON task_template_pool(task_id, id);
 CREATE TABLE IF NOT EXISTS task_recipient_templates(
   recipient_id INTEGER PRIMARY KEY REFERENCES task_recipients(id) ON DELETE CASCADE,
   task_id INTEGER NOT NULL REFERENCES mail_tasks(id) ON DELETE CASCADE,
   pool_id INTEGER NOT NULL REFERENCES task_template_pool(id) ON DELETE CASCADE
 );
 CREATE INDEX IF NOT EXISTS task_recipient_templates_task ON task_recipient_templates(task_id, recipient_id);`)
	return err
}

func taskPoolBodyContext(taskID, poolID int64) string {
	return fmt.Sprintf("MailDesk/task-template-pool/v1/%d/%d", taskID, poolID)
}

func readDefaultLinkTx(tx *sql.Tx) string {
	var link string
	_ = tx.QueryRow("SELECT default_link FROM template_defaults WHERE id=1").Scan(&link)
	return strings.TrimSpace(link)
}

func resolveCandidatePoolTemplate(tpl item, defaultLink string) (resolvedPoolTemplate, string, error) {
	var err error
	tpl, err = normalizeContent(tpl)
	if err != nil {
		return resolvedPoolTemplate{}, fmt.Sprintf("模板「%s」正文格式无效", tpl.Label), nil
	}
	if strings.TrimSpace(tpl.Subject) == "" || !hasContent(tpl) {
		return resolvedPoolTemplate{}, fmt.Sprintf("模板「%s」缺少主题或正文", tpl.Label), nil
	}
	entry := resolvedPoolTemplate{
		TemplateID: tpl.ID,
		Name:       strings.TrimSpace(tpl.Label),
		Subject:    tpl.Subject,
		Body:       tpl.Body,
		Format:     tpl.Format,
	}
	if entry.Name == "" {
		entry.Name = fmt.Sprintf("模板 #%d", tpl.ID)
	}
	if tpl.Format != emailHTMLFormat {
		return entry, "", nil
	}
	fields, err := emailTemplateFields(tpl.Subject, tpl.Body)
	if err != nil {
		return resolvedPoolTemplate{}, fmt.Sprintf("模板「%s」变量格式无效", entry.Name), nil
	}
	autoValues := map[string]string{}
	staticMissing := []string{}
	autoFields := []string{}
	for _, f := range fields {
		if autoEmailField(f) {
			autoFields = append(autoFields, f)
			continue
		}
		if isEmailURLField(f) && defaultLink != "" && emailHTTPS(defaultLink) {
			autoValues[f] = defaultLink
			continue
		}
		staticMissing = append(staticMissing, f)
	}
	if len(staticMissing) > 0 {
		return resolvedPoolTemplate{}, fmt.Sprintf("模板「%s」尚有未填写的静态参数（%s），请先配置保存", entry.Name, strings.Join(staticMissing, "、")), nil
	}
	if len(autoValues) > 0 {
		rendered, rErr := renderStaticTaskTemplate(tpl, autoValues, len(autoFields) > 0)
		if rErr != nil {
			return resolvedPoolTemplate{}, fmt.Sprintf("模板「%s」填充默认链接失败：%v", entry.Name, rErr), nil
		}
		entry.Subject = rendered.Subject
		entry.Body = rendered.Body
	}
	entry.AutoParams = len(autoFields) > 0
	entry.AutoFields = autoFields
	return entry, "", nil
}

func prepareRandomTemplatePool(ctx context.Context, tx *sql.Tx, templateIDs []int64) ([]resolvedPoolTemplate, error) {
	if len(templateIDs) > maxRandomTemplatePool {
		return nil, fmt.Errorf("随机模板池最多选择 %d 个模板", maxRandomTemplatePool)
	}
	defaultLink := readDefaultLinkTx(tx)
	candidates := []item{}
	if len(templateIDs) > 0 {
		seen := map[int64]bool{}
		for _, id := range templateIDs {
			if id <= 0 || seen[id] {
				return nil, errors.New("随机模板选择重复或无效")
			}
			seen[id] = true
			var tpl item
			tpl.ID, tpl.Kind = id, "template"
			var blob []byte
			if err := tx.QueryRowContext(ctx, "SELECT subject,body,format,label,updated FROM items WHERE id=? AND kind='template'", id).
				Scan(&tpl.Subject, &blob, &tpl.Format, &tpl.Label, &tpl.Updated); err != nil {
				return nil, errors.New("所选随机模板不存在或已删除，请刷新后重试")
			}
			var err error
			tpl.Body, err = readBody(tpl, blob)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, tpl)
		}
	} else {
		rows, err := tx.QueryContext(ctx, "SELECT id,subject,body,format,label,updated FROM items WHERE kind='template' ORDER BY updated DESC,id DESC LIMIT ?", maxRandomTemplatePool)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var tpl item
			tpl.Kind = "template"
			var blob []byte
			if scanErr := rows.Scan(&tpl.ID, &tpl.Subject, &blob, &tpl.Format, &tpl.Label, &tpl.Updated); scanErr != nil {
				rows.Close()
				return nil, scanErr
			}
			tpl.Body, err = readBody(tpl, blob)
			if err != nil {
				rows.Close()
				return nil, err
			}
			candidates = append(candidates, tpl)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}

	ready := make([]resolvedPoolTemplate, 0, len(candidates))
	explicit := len(templateIDs) > 0
	for _, tpl := range candidates {
		resolved, issue, err := resolveCandidatePoolTemplate(tpl, defaultLink)
		if err != nil {
			return nil, err
		}
		if issue != "" {
			if explicit {
				return nil, errors.New(issue)
			}
			continue
		}
		ready = append(ready, resolved)
	}
	if len(ready) == 0 {
		return nil, errors.New("模板库中没有可直接发送的已就绪模板；请先在「邮件模板」配置参数并保存至少一个模板，或新建纯文本/HTML模板")
	}
	return ready, nil
}

func writeTaskRandomTemplatePool(ctx context.Context, tx *sql.Tx, taskID int64, pool []resolvedPoolTemplate) ([]resolvedPoolTemplate, error) {
	saved := make([]resolvedPoolTemplate, len(pool))
	for i, entry := range pool {
		res, err := tx.ExecContext(ctx,
			"INSERT INTO task_template_pool(task_id,template_id,template_name,subject,body,format,auto_params) VALUES(?,?,?,?,X'00',?,?)",
			taskID, entry.TemplateID, entry.Name, entry.Subject, entry.Format, entry.AutoParams)
		if err != nil {
			return nil, err
		}
		poolID, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		sealed, err := winProtect([]byte(entry.Body), taskPoolBodyContext(taskID, poolID), false)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE task_template_pool SET body=? WHERE id=?", sealed, poolID); err != nil {
			return nil, err
		}
		entry.PoolID = poolID
		saved[i] = entry
	}
	return saved, nil
}

func pickRandomPoolTemplate(pool []resolvedPoolTemplate) (resolvedPoolTemplate, error) {
	if len(pool) == 1 {
		return pool[0], nil
	}
	n, err := rand.Int(taskRecipientRandom, big.NewInt(int64(len(pool))))
	if err != nil {
		return resolvedPoolTemplate{}, errors.New("随机选择模板失败，任务未创建；请稍后重试")
	}
	return pool[n.Int64()], nil
}

func assignRandomTemplateForRecipient(ctx context.Context, tx *sql.Tx, taskID, recipientID int64, email string, pool []resolvedPoolTemplate, usedCodes map[string]bool, copyPools map[string][]string) error {
	chosen, err := pickRandomPoolTemplate(pool)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO task_recipient_templates(recipient_id,task_id,pool_id) VALUES(?,?,?)", recipientID, taskID, chosen.PoolID); err != nil {
		return err
	}
	tplItem := item{Kind: "draft", Sender: "pool@example.org", Recipient: email, Subject: chosen.Subject, Body: chosen.Body, Format: chosen.Format}
	if chosen.AutoParams {
		if err = writeTaskRecipientParametersWithCopies(ctx, tx, taskID, recipientID, email, usedCodes, chosen.AutoFields, copyPools); err != nil {
			return err
		}
		if _, err = taskRecipientMail(tx, taskID, recipientID, email, tplItem, true); err != nil {
			return err
		}
		return nil
	}
	return validate(tplItem, true)
}

func loadTaskRandomTemplates(db storeReader, s *taskSummary) error {
	rows, err := db.Query("SELECT template_name FROM task_template_pool WHERE task_id=? ORDER BY id", s.ID)
	if err != nil {
		return err
	}
	names := []string{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	s.RandomTemplateMode = true
	s.RandomTemplateCount = len(names)
	s.RandomTemplateNames = names
	return nil
}

func loadRecipientPoolTemplate(db storeReader, taskID, recipientID int64, sender, email string) (item, string, error) {
	var poolID int64
	var name, subject, format string
	var blob []byte
	var autoParams bool
	err := db.QueryRow(`SELECT p.id,p.template_name,p.subject,p.body,p.format,p.auto_params
 FROM task_recipient_templates rt
 JOIN task_template_pool p ON p.id=rt.pool_id
 WHERE rt.recipient_id=? AND rt.task_id=?`, recipientID, taskID).
		Scan(&poolID, &name, &subject, &blob, &format, &autoParams)
	if err != nil {
		return item{}, "", errors.New("收件人随机模板快照缺失，未发送；请核对任务快照")
	}
	plain, err := winProtect(blob, taskPoolBodyContext(taskID, poolID), true)
	if err != nil {
		return item{}, "", errors.New("随机模板正文读取失败，请使用原Windows用户打开")
	}
	defer clear(plain)
	mailItem := item{
		Kind:      "draft",
		Sender:    sender,
		Recipient: email,
		Subject:   subject,
		Body:      string(plain),
		Format:    format,
	}
	if autoParams {
		mailItem, err = taskRecipientMail(db, taskID, recipientID, email, mailItem, true)
		if err != nil {
			return item{}, "", err
		}
	}
	return mailItem, name, nil
}
