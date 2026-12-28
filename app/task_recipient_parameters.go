package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

// The source is replaceable only by local tests. No clock/PRNG fallback is used
// if the operating system randomness provider fails.
var taskRecipientRandom io.Reader = rand.Reader

func initTaskRecipientParameters(db *sql.DB) error {
	if err := initCopyLibrary(db); err != nil {
		return err
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_recipient_parameters(
 recipient_id INTEGER PRIMARY KEY REFERENCES task_recipients(id) ON DELETE CASCADE,
 "values" BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS task_automatic_parameters(
 task_id INTEGER PRIMARY KEY REFERENCES mail_tasks(id) ON DELETE CASCADE,
 enabled INTEGER NOT NULL CHECK(enabled=1));`)
	return err
}

var taskRandomVariationPools = map[string][]string{
	"随机主题词": {
		"更新同步",
		"新分组上线",
		"分组上新说明",
		"内容更新",
		"最新分组动态",
		"服务更新通知",
		"近期内容上新",
		"分组目录更新",
	},
	"随机问候": {
		"您好，感谢一直以来的关注，我们为您整理了最新的分组更新。",
		"你好，向您同步一条最新动态，平台刚刚上线了新的分组内容。",
		"您好，本次为您带来最新的分组上线说明，欢迎按需查阅。",
		"你好，这边同步一下近期进展，全新分组现已正式开放。",
		"您好，近期我们对分组目录做了补充与整理，新分组已经上线。",
		"你好，我们刚完成新分组的整理上架，第一时间同步给您。",
		"您好，平台刚刚新增了一批整理好的分组内容，方便您随时查看。",
		"你好，这里向您更新一条新分组上线消息，希望能为您节省查找时间。",
	},
	"随机结语": {
		"如有任何建议或问题，欢迎直接回复本邮件与我们交流。",
		"若您对新分组有任何疑问或需求，回复此邮件即可联系我们。",
		"后续我们也会持续完善分组内容，欢迎随时提出您的想法。",
		"感谢您的阅读与支持，如需进一步了解，欢迎随时邮件沟通。",
		"使用过程中如遇到任何问题，欢迎随时回复邮件，我们会尽快协助。",
		"希望这次更新能为您带来便利，有任何建议都欢迎直接回复反馈。",
		"如果您还关注其他类型的分组，也可以直接回复告诉我们。",
		"再次感谢关注，祝您工作顺利、一切顺心。",
	},
}

func autoEmailField(name string) bool {
	return name == "用户名" || name == "6位验证码" || len(taskRandomVariationPools[name]) > 0 || isCopyLibraryField(name)
}

func longestVariation(pool []string) string {
	best := ""
	for _, item := range pool {
		if len(item) > len(best) {
			best = item
		}
	}
	return best
}

func pickTaskRandomVariation(pool []string) (string, error) {
	n, err := rand.Int(taskRecipientRandom, big.NewInt(int64(len(pool))))
	if err != nil {
		return "", errors.New("随机文案生成失败，任务未创建；请稍后重试")
	}
	return pool[n.Int64()], nil
}

// Validate static values with the existing manual renderer, then replace only
// those original tokens. Automatic tokens are left for each frozen recipient.
func renderStaticTaskTemplate(i item, values map[string]string, automatic bool) (item, error) {
	if !automatic {
		return renderEmailTemplate(i, values)
	}
	if _, ok := values["用户名"]; ok {
		return i, errors.New("用户名由每位实际收件人邮箱自动填写，不接受手动覆盖")
	}
	if _, ok := values["6位验证码"]; ok {
		return i, errors.New("验证码由软件为每位收件人生成，不接受手动覆盖")
	}
	for name := range taskRandomVariationPools {
		if _, ok := values[name]; ok {
			return i, errors.New("随机文案变量由软件为每封邮件自动生成，不接受手动覆盖")
		}
	}
	for name := range values {
		if isCopyLibraryField(name) {
			return i, errors.New("内容库变量由软件在发送任务中随机抽取，不接受手动覆盖")
		}
	}
	if i.Format != emailHTMLFormat {
		return renderEmailTemplate(i, values)
	}
	fields, err := emailTemplateFields(i.Subject, i.Body)
	if err != nil {
		return i, err
	}
	checkValues := make(map[string]string, len(values)+len(fields))
	for name, value := range values {
		checkValues[name] = value
	}
	for _, name := range fields {
		if name == "用户名" {
			checkValues[name] = "recipient@example.org"
		} else if name == "6位验证码" {
			checkValues[name] = "000000"
		} else if pool := taskRandomVariationPools[name]; len(pool) > 0 {
			checkValues[name] = longestVariation(pool)
		} else if isCopyLibraryField(name) {
			checkValues[name] = "营销文案库示例内容"
		}
	}
	if _, err = renderEmailTemplate(i, checkValues); err != nil {
		return i, err
	}
	i.Subject = renderEmailSubject(i.Subject, values, true)
	i.Body, err = renderEmailBody(i.Body, values, true)
	if err != nil {
		return i, err
	}
	return normalizeContent(i)
}

func taskRecipientParameterContext(taskID, recipientID int64, email string) string {
	return fmt.Sprintf("MailDesk/task-recipient-parameters/v1/%d/%d/%s", taskID, recipientID, email)
}

func newTaskRecipientCode(used map[string]bool) (string, error) {
	for attempt := 0; attempt < 128; attempt++ {
		n, err := rand.Int(taskRecipientRandom, big.NewInt(1000000))
		if err != nil {
			return "", errors.New("随机验证码生成失败，任务未创建；请稍后重试")
		}
		code := fmt.Sprintf("%06d", n.Int64())
		if !used[code] {
			used[code] = true
			return code, nil
		}
	}
	return "", errors.New("随机验证码未能生成独立值，任务未创建；请稍后重试")
}

func writeTaskRecipientParameters(ctx context.Context, tx *sql.Tx, taskID, recipientID int64, email string, used map[string]bool, templateFields []string) error {
	copyPools, err := loadCopyPoolsForFields(ctx, tx, templateFields)
	if err != nil {
		return err
	}
	return writeTaskRecipientParametersWithCopies(ctx, tx, taskID, recipientID, email, used, templateFields, copyPools)
}

func writeTaskRecipientParametersWithCopies(ctx context.Context, tx *sql.Tx, taskID, recipientID int64, email string, used map[string]bool, templateFields []string, copyPools map[string][]string) error {
	if !address(email) || !draftAddress(email) || strings.Contains(email, "{{") || strings.Contains(email, "}}") {
		return errors.New("收件人邮箱不适用于自动模板变量，任务未创建")
	}
	code, err := newTaskRecipientCode(used)
	if err != nil {
		return err
	}
	record := map[string]string{"用户名": email, "6位验证码": code}
	for _, field := range templateFields {
		if pool := taskRandomVariationPools[field]; len(pool) > 0 {
			picked, e := pickTaskRandomVariation(pool)
			if e != nil {
				return e
			}
			record[field] = picked
		} else if isCopyLibraryField(field) {
			picked, e := pickRandomCopy(copyPools[field])
			if e != nil {
				return e
			}
			record[field] = picked
		}
	}
	plain, err := json.Marshal(record)
	if err != nil {
		return err
	}
	defer clear(plain)
	sealed, err := winProtect(plain, taskRecipientParameterContext(taskID, recipientID, email), false)
	if err != nil {
		return errors.New("收件人参数保存失败，任务未创建")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_recipient_parameters(recipient_id,"values") VALUES(?,?)`, recipientID, sealed)
	return err
}

func validTaskRecipientValues(values map[string]string, email string) bool {
	if len(values) < 2 || len(values) > 2+len(taskRandomVariationPools)+32 {
		return false
	}
	if values["用户名"] != email || !emailCode6.MatchString(values["6位验证码"]) || !address(email) || !draftAddress(email) || strings.Contains(email, "{{") || strings.Contains(email, "}}") {
		return false
	}
	for k, v := range values {
		if k == "用户名" || k == "6位验证码" {
			continue
		}
		if isCopyLibraryField(k) {
			if _, err := validateCopyContent(v); err != nil {
				return false
			}
			continue
		}
		if len(taskRandomVariationPools[k]) == 0 || strings.TrimSpace(v) == "" || !singleLine(v, 400) || strings.Contains(v, "{{") || strings.Contains(v, "}}") {
			return false
		}
	}
	return true
}

// Uses the caller's transaction (or a closed-page DB read), never a nested DB
// query while SQLite's single connection is occupied by an open rows cursor.
func taskRecipientMail(db storeReader, taskID, recipientID int64, email string, i item, automatic bool) (item, error) {
	if !automatic {
		return i, nil
	}
	var sealed []byte
	if err := db.QueryRow(`SELECT "values" FROM task_recipient_parameters WHERE recipient_id=?`, recipientID).Scan(&sealed); err != nil {
		return i, errors.New("收件人自动参数缺失，未发送；请核对任务快照")
	}
	if len(sealed) == 0 || len(sealed) > 96<<10 {
		return i, errors.New("收件人自动参数格式异常，未发送")
	}
	plain, err := winProtect(sealed, taskRecipientParameterContext(taskID, recipientID, email), true)
	if err != nil {
		return i, errors.New("收件人自动参数读取失败，未发送；请使用原Windows用户打开")
	}
	defer clear(plain)
	var values map[string]string
	if json.Unmarshal(plain, &values) != nil || !validTaskRecipientValues(values, email) {
		return i, errors.New("收件人自动参数身份或格式不一致，未发送")
	}
	if i.Format != emailHTMLFormat {
		return i, nil
	}
	fields, err := emailTemplateFields(i.Subject, i.Body)
	if err != nil {
		return i, err
	}
	for _, name := range fields {
		if !autoEmailField(name) {
			return i, errors.New("任务仍有未冻结的静态变量，未发送")
		}
		if _, ok := values[name]; !ok {
			return i, errors.New("收件人自动参数缺少所需随机文案，未发送")
		}
	}
	if _, err = normalizeContent(i); err != nil {
		return i, err
	}
	// An internal username is a validated full recipient address (up to 254
	// bytes), not the manual username input capped at 200 characters.
	// Multiline copy-library values flatten to spaces in Subject and <br> in HTML Body.
	i.Subject = emailTemplateToken.ReplaceAllStringFunc(i.Subject, func(token string) string {
		return emailPlainParameter(values[token[2:len(token)-2]])
	})
	i.Body, err = renderEmailBody(i.Body, values, false)
	if err != nil {
		return i, err
	}
	if !singleLine(i.Subject, 512) || emailHasUnfilledVariables(i) {
		return i, errors.New("自动填写后的主题过长或仍含变量，未发送")
	}
	i, err = normalizeContent(i)
	if err != nil {
		return i, err
	}
	return i, nil
}

func loadTaskAutomaticParameters(db storeReader, s *taskSummary) error {
	if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_automatic_parameters WHERE task_id=? AND enabled=1)`, s.ID).Scan(&s.AutomaticParameters); err != nil {
		return err
	}
	if s.AutomaticParameters {
		var recipients, parameters int
		if err := db.QueryRow(`SELECT count(*),count(p.recipient_id) FROM task_recipients r LEFT JOIN task_recipient_parameters p ON p.recipient_id=r.id WHERE r.task_id=?`, s.ID).Scan(&recipients, &parameters); err != nil {
			return err
		}
		if recipients == 0 || recipients != parameters || recipients != s.Total {
			return errors.New("任务自动参数不完整，未发送；请核对任务快照")
		}
	}
	return nil
}
