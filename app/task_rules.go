package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type taskRules struct {
	LevelOrder             string `json:"levelOrder"`
	SentPolicy             string `json:"sentPolicy"`
	UseAllAvailableSenders bool   `json:"useAllAvailableSenders"`
	SourceQQGroupID        string `json:"sourceQQGroupID,omitempty"`
	SourceQQGroupName      string `json:"sourceQQGroupName,omitempty"`
}

func initTaskRules(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_rules(
 task_id INTEGER PRIMARY KEY REFERENCES mail_tasks(id) ON DELETE CASCADE,
 level_order TEXT NOT NULL DEFAULT '' CHECK(level_order IN ('','level_desc','level_asc')),
 sent_policy TEXT NOT NULL DEFAULT '' CHECK(sent_policy IN ('','unsent','include')),
 use_all_senders INTEGER NOT NULL DEFAULT 0 CHECK(use_all_senders IN (0,1)));
 CREATE TABLE IF NOT EXISTS task_source_groups(
 task_id INTEGER PRIMARY KEY REFERENCES mail_tasks(id) ON DELETE CASCADE,
 source_qq_group_id TEXT NOT NULL,source_qq_group_name TEXT NOT NULL);`)
	return err
}

func validateTaskRules(q taskRequest) error {
	if q.LevelOrder != "" && q.LevelOrder != "level_desc" && q.LevelOrder != "level_asc" {
		return errors.New("不支持的账号等级排序")
	}
	if q.SentPolicy != "" && q.SentPolicy != "unsent" && q.SentPolicy != "include" {
		return errors.New("不支持的已发送客户处理规则")
	}
	if !validSourceQQGroupID(q.SourceQQGroupID) || !validLabel(q.CustomerGroup) || !singleLine(q.Query, 512) || len(q.CustomerIDs) > maxTaskRecipients || q.Goal < 0 || q.Goal > maxTaskRecipients {
		return errors.New("客户范围、搜索或目标数量格式不正确")
	}
	return nil
}

func loadTaskRules(db storeReader, s *taskSummary) error {
	var rules taskRules
	err := db.QueryRow("SELECT level_order,sent_policy,use_all_senders FROM task_rules WHERE task_id=?", s.ID).
		Scan(&rules.LevelOrder, &rules.SentPolicy, &rules.UseAllAvailableSenders)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	err = db.QueryRow("SELECT source_qq_group_id,source_qq_group_name FROM task_source_groups WHERE task_id=?", s.ID).Scan(&rules.SourceQQGroupID, &rules.SourceQQGroupName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	s.Rules = &rules
	return nil
}

// This predicate is deliberately local. It does not refresh a token, dial SMTP,
// or open a login window. Start/worker preflight still revalidates credentials.
func (d *desk) taskSenderLocallyUsable(sender string, row *sessionRow, now time.Time) bool {
	if row == nil || (row.State != "remembered" && row.State != "connected" && row.State != "ready") ||
		!strings.EqualFold(row.Sender, sender) || !address(sender) || !draftAddress(sender) {
		return false
	}
	if row.Mode == "smtp" {
		if row.Content.SMTP == nil {
			return false
		}
		cfg, err := validateSMTP(*row.Content.SMTP)
		return err == nil && strings.EqualFold(cfg.Sender, sender)
	}
	if row.Content.External != nil {
		ext := row.Content.External
		return ext.Token != "" && strings.EqualFold(ext.Sender, sender) &&
			(ext.Transport == "graph" || ext.Transport == "outlook") &&
			(ext.Expires.After(now.Add(30*time.Second)) || ext.Refresh != "")
	}
	return row.Mode == "msal" && len(row.Content.SDK) > 0 && d.sessionLogin != nil
}

func (d *desk) availableTaskSenders(ctx context.Context) ([]taskSender, error) {
	entries, err := d.loadAllAccountSessions(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]taskSender, 0, len(entries))
	now := time.Now()
	for _, entry := range entries {
		if entry.Err != nil || !d.taskSenderLocallyUsable(entry.Account.Sender, entry.Row, now) {
			continue
		}
		result = append(result, taskSender{ID: entry.Account.ID, Sender: entry.Account.Sender})
	}
	return result, nil
}

type taskAudienceSQL struct {
	cte, order string
	args       []any
}

// Preview and creation use the exact same cohort, history aggregation, queued
// exclusion, and ordering. Sent filtering always precedes ordering and Goal.
func taskAudienceSelector(db storeReader, q taskRequest) (taskAudienceSQL, error) {
	if err := validateTaskRules(q); err != nil {
		return taskAudienceSQL{}, err
	}
	where := " WHERE (?='' OR c.group_name=?) AND (?='' OR instr(lower(c.email),lower(?))>0 OR instr(lower(c.name),lower(?))>0 OR instr(qp.qq,?)>0 OR instr(lower(qp.nickname),lower(?))>0 OR instr(lower(qp.card),lower(?))>0)"
	args := []any{q.CustomerGroup, q.CustomerGroup, q.Query, q.Query, q.Query, q.Query, q.Query, q.Query}
	where += " AND (?='' OR " + sourceQQGroupMembership("qp.source_groups") + ")"
	args = append(args, q.SourceQQGroupID, q.SourceQQGroupID)
	if !q.AllCustomers {
		ids := []string{}
		seen := map[int64]bool{}
		for _, id := range q.CustomerIDs {
			if id <= 0 {
				return taskAudienceSQL{}, errors.New("客户选择无效")
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, "?")
				args = append(args, id)
			}
		}
		if len(ids) == 0 {
			where += " AND 0"
		} else {
			where += " AND c.id IN (" + strings.Join(ids, ",") + ")"
		}
	}
	tables, err := customerDeliveryTables(db)
	if err != nil {
		return taskAudienceSQL{}, err
	}
	filter := "1=1"
	if q.SentPolicy != "" {
		filter = "queued=0"
		if q.SentPolicy == "unsent" {
			filter += " AND attempts=0"
		}
	}
	order := "id ASC"
	if q.LevelOrder != "" {
		direction := "DESC"
		if q.LevelOrder == "level_asc" {
			direction = "ASC"
		}
		order = "audience_level IS NULL ASC,audience_level " + direction + ",id ASC"
	}
	cte := `WITH contacts AS (SELECT c.id,c.email,c.name,c.group_name,c.updated,` + customerProviderSQL("c.email") + ` AS provider,qp.qq_level AS audience_level
 FROM customers c LEFT JOIN qq_customer_profiles qp ON qp.customer_id=c.id` + where + `),` +
		customerDeliveryEventCTE(tables) + customerDeliveryAggregates + ",eligible AS (SELECT * FROM enriched WHERE " + filter + ")"
	return taskAudienceSQL{cte: cte, order: order, args: args}, nil
}

func (d *desk) taskAudiencePreview(ctx context.Context, q taskRequest) (any, error) {
	if err := validateTaskRules(q); err != nil {
		return nil, err
	}
	senders, err := d.availableTaskSenders(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	selector, err := taskAudienceSelector(tx, q)
	if err != nil {
		return nil, err
	}
	var eligible int
	if err = tx.QueryRowContext(ctx, selector.cte+" SELECT count(*) FROM eligible", selector.args...).Scan(&eligible); err != nil {
		return nil, err
	}
	total := eligible
	if q.Goal > 0 {
		total = min(total, q.Goal)
	}
	size := min(100, max(1, q.PageSize))
	if q.PageSize <= 0 {
		size = 20
	}
	page := min(max(1, q.Page), max(1, (total+size-1)/size))
	args := append(append([]any{}, selector.args...), total, size, (page-1)*size)
	rows, err := tx.QueryContext(ctx, selector.cte+`,selected AS (SELECT * FROM eligible ORDER BY `+selector.order+` LIMIT ?)
 SELECT id,email,name,group_name,updated,provider,attempts,accepted,failed,unknown,sending,queued,last_attempt,last_accepted,last_state,last_sender,last_subject,last_reported_at
 FROM selected ORDER BY `+selector.order+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	items := []customerRecord{}
	for rows.Next() {
		var c customerRecord
		delivery := &c.Delivery
		if err = rows.Scan(&c.ID, &c.Email, &c.Name, &c.Group, &c.Updated, &c.Provider, &delivery.Attempts, &delivery.Accepted, &delivery.Failed,
			&delivery.Unknown, &delivery.Sending, &delivery.Queued, &delivery.LastAttemptAt, &delivery.LastAcceptedAt, &delivery.LastState, &delivery.LastSender, &delivery.LastSubject, &delivery.LastReportedAt); err != nil {
			rows.Close()
			return nil, err
		}
		delivery.HasAttempted, delivery.HasAccepted = delivery.Attempts > 0, delivery.Accepted > 0
		items = append(items, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = attachQQCustomerProfiles(tx, items); err != nil {
		return nil, err
	}
	groups, err := readStrings(tx, "SELECT DISTINCT group_name FROM customers WHERE group_name<>'' ORDER BY group_name COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	sourceGroups, err := readSourceQQGroups(tx)
	if err != nil {
		return nil, err
	}
	var revision string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM customers_meta WHERE id=1").Scan(&revision); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	warning := "仅预览本地保留记录；未尝试不代表从未发送，服务商接受不等于送达。已在其他未结束任务排队的客户不重复加入。创建后仅保存草稿，需另行确认启动。"
	if len(senders) == 0 {
		warning += " 当前没有可用发件邮箱。"
	} else if len(senders) > maxTaskSenders {
		warning += fmt.Sprintf(" 可用发件邮箱超过%d个，创建前请整理。", maxTaskSenders)
	}
	if q.Goal == 0 && eligible > maxTaskRecipients {
		warning += fmt.Sprintf(" 当前范围超过%d人，请填写数量或缩小范围。", maxTaskRecipients)
	}
	return map[string]any{"total": total, "eligibleTotal": eligible, "page": page, "pageSize": size, "items": items, "groups": groups,
		"sourceQQGroups": sourceGroups, "sourceQQGroupID": q.SourceQQGroupID, "eligibleSenderCount": len(senders), "levelOrder": q.LevelOrder, "sentPolicy": q.SentPolicy, "revision": revision, "warning": warning}, nil
}
