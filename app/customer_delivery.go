package main

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Acceptance is a transport receipt, never proof that the recipient received it.
// These fields describe only evidence still retained in this local workspace.
type customerDeliverySummary struct {
	HasAttempted   bool   `json:"hasAttempted"`
	HasAccepted    bool   `json:"hasAccepted"`
	Attempts       int    `json:"attempts"`
	Accepted       int    `json:"accepted"`
	Failed         int    `json:"failed"`
	Unknown        int    `json:"unknown"`
	Sending        int    `json:"sending"`
	Queued         int    `json:"queued"`
	LastAttemptAt  string `json:"lastAttemptAt"`
	LastAcceptedAt string `json:"lastAcceptedAt"`
	LastState      string `json:"lastState"`
	LastSender     string `json:"lastSender"`
	LastSubject    string `json:"lastSubject"`
	LastReportedAt string `json:"lastReportedAt"`
}

var customerProviderDomains = []struct {
	key     string
	domains []string
}{
	{"qq", []string{"qq.com"}},
	{"gmail", []string{"gmail.com", "googlemail.com"}},
	{"outlook", []string{"outlook.com", "hotmail.com", "live.com", "msn.com"}},
	{"163", []string{"163.com"}}, {"126", []string{"126.com"}}, {"yeah", []string{"yeah.net"}},
	{"foxmail", []string{"foxmail.com"}},
	{"icloud", []string{"icloud.com", "me.com", "mac.com"}},
	{"yahoo", []string{"yahoo.com", "yahoo.com.cn", "yahoo.co.jp", "yahoo.co.uk"}},
	{"sina", []string{"sina.com", "sina.cn"}}, {"sohu", []string{"sohu.com"}},
	{"aliyun", []string{"aliyun.com"}}, {"139", []string{"139.com"}}, {"189", []string{"189.cn"}},
}

func customerProvider(email string) string {
	_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	for _, provider := range customerProviderDomains {
		for _, candidate := range provider.domains {
			if candidate == domain {
				return provider.key
			}
		}
	}
	return "other"
}

func customerProviderSQL(column string) string {
	var out strings.Builder
	out.WriteString("CASE lower(substr(" + column + ",instr(" + column + ",'@')+1))")
	for _, provider := range customerProviderDomains {
		for _, domain := range provider.domains {
			out.WriteString(" WHEN '" + domain + "' THEN '" + provider.key + "'")
		}
	}
	out.WriteString(" ELSE 'other' END")
	return out.String()
}

func customerDeliveryTables(db storeReader) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM sqlite_schema WHERE type='table' AND name IN ('items','delivery_results','delivery_reports','delivery_channels','task_recipients','mail_tasks')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			return nil, err
		}
		result[name] = true
	}
	return result, rows.Err()
}

// Called after task/history initialization. The conditional form also supports
// minimal customer-only fixtures and does not create unrelated application data.
func initCustomerDeliveryIndexes(db *sql.DB) error {
	tables, err := customerDeliveryTables(db)
	if err != nil {
		return err
	}
	if tables["items"] {
		if _, err = db.Exec("CREATE INDEX IF NOT EXISTS customer_delivery_logs ON items(recipient COLLATE NOCASE,updated DESC,id DESC) WHERE kind='log'"); err != nil {
			return err
		}
	}
	if tables["task_recipients"] {
		_, err = db.Exec(`CREATE INDEX IF NOT EXISTS customer_task_delivery_email ON task_recipients(email COLLATE NOCASE,state,updated DESC);
 CREATE INDEX IF NOT EXISTS customer_task_delivery_log ON task_recipients(log_id) WHERE log_id IS NOT NULL;`)
	}
	return err
}

// The contacts CTE scopes all event reads to the matched customer cohort. Each
// log is represented once; a retained queue row substitutes only for a missing
// log. This is a constant number of SQL queries, not one history query/customer.
func customerDeliveryEventCTE(tables map[string]bool) string {
	parts := []string{}
	if tables["items"] {
		state := "CASE WHEN l.label IN ('Graph 已接受','Outlook 已接受','SMTP 已接受') THEN 'accepted' ELSE 'unknown' END"
		joins := ""
		if tables["delivery_results"] {
			joins += " LEFT JOIN delivery_results dr ON dr.log_id=l.id"
			state = "coalesce(dr.state," + state + ")"
		}
		reported := "''"
		if tables["delivery_reports"] {
			joins += " LEFT JOIN delivery_reports report ON report.log_id=l.id"
			reported = "coalesce(report.recorded,'')"
		}
		taskID, source := "0", "'history'"
		if tables["task_recipients"] {
			// The production schema writes one queue row/log. Grouping defensively
			// prevents duplicate links in a damaged local DB from multiplying counts.
			joins += ` LEFT JOIN (SELECT log_id,max(id) AS recipient_id FROM task_recipients WHERE log_id IS NOT NULL AND email COLLATE NOCASE IN (SELECT email FROM contacts) GROUP BY log_id) linked ON linked.log_id=l.id LEFT JOIN task_recipients tr ON tr.id=linked.recipient_id`
			taskID, source = "coalesce(tr.task_id,0)", "CASE WHEN tr.id IS NULL THEN 'history' ELSE 'task' END"
			state = "CASE WHEN tr.state IN ('sending','accepted','rejected','unauthorized','throttled','unknown') THEN tr.state ELSE " + state + " END"
		}
		parts = append(parts, `SELECT lower(l.recipient) AS email,`+state+` AS state,l.sender AS sender,l.subject AS subject,l.updated AS updated,l.id AS log_id,`+taskID+` AS task_id,`+source+` AS source,`+reported+` AS reported_at
 FROM items l`+joins+` WHERE l.kind='log' AND l.recipient COLLATE NOCASE IN (SELECT email FROM contacts)`)
	}
	if tables["task_recipients"] && tables["mail_tasks"] {
		noLog := "1=1"
		if tables["items"] {
			noLog = "NOT EXISTS(SELECT 1 FROM items l WHERE l.id=tr.log_id AND l.kind='log')"
		}
		parts = append(parts, `SELECT lower(tr.email) AS email,tr.state AS state,tr.sender AS sender,mt.subject AS subject,tr.updated AS updated,0 AS log_id,tr.task_id AS task_id,'task' AS source,'' AS reported_at
 FROM task_recipients tr JOIN mail_tasks mt ON mt.id=tr.task_id
 WHERE tr.email COLLATE NOCASE IN (SELECT email FROM contacts) AND `+noLog+`
 AND (tr.state IN ('sending','accepted','rejected','unauthorized','throttled','unknown') OR (tr.state='pending' AND mt.state IN ('draft','running','pausing','paused','interrupted')))`)
	}
	if len(parts) == 0 {
		parts = append(parts, "SELECT '' AS email,'' AS state,'' AS sender,'' AS subject,'' AS updated,0 AS log_id,0 AS task_id,'' AS source,'' AS reported_at WHERE 0")
	}
	return "customer_events AS (" + strings.Join(parts, " UNION ALL ") + ")"
}

// Every event already has a lower-cased key. Keep these temporary keys BINARY
// and normalize the contact side of the join, rather than adding NOCASE at the
// join. Mismatched collations prevent SQLite's automatic email indexes and
// otherwise turn a large customer page into a quadratic pair of nested scans.
const customerDeliveryAggregates = `,
 customer_stats AS (
 SELECT email,count(CASE WHEN state<>'pending' THEN 1 END) AS attempts,
 count(CASE WHEN state='accepted' THEN 1 END) AS accepted,
 count(CASE WHEN state IN ('rejected','unauthorized','throttled') THEN 1 END) AS failed,
 count(CASE WHEN state='unknown' THEN 1 END) AS unknown,
 count(CASE WHEN state='sending' THEN 1 END) AS sending,
 count(CASE WHEN state='pending' THEN 1 END) AS queued,
 coalesce(max(CASE WHEN state='accepted' THEN updated END),'') AS last_accepted
 FROM customer_events GROUP BY email),
 ranked_attempts AS (SELECT *,row_number() OVER(PARTITION BY email ORDER BY updated DESC,log_id DESC,task_id DESC) AS rn FROM customer_events WHERE state<>'pending'),
 enriched AS (
 SELECT c.*,coalesce(s.attempts,0) AS attempts,coalesce(s.accepted,0) AS accepted,coalesce(s.failed,0) AS failed,
 coalesce(s.unknown,0) AS unknown,coalesce(s.sending,0) AS sending,coalesce(s.queued,0) AS queued,
 coalesce(a.updated,'') AS last_attempt,coalesce(s.last_accepted,'') AS last_accepted,
 coalesce(a.state,'') AS last_state,coalesce(a.sender,'') AS last_sender,coalesce(a.subject,'') AS last_subject,coalesce(a.reported_at,'') AS last_reported_at
 FROM contacts c LEFT JOIN customer_stats s ON s.email=lower(c.email)
 LEFT JOIN ranked_attempts a ON a.email=lower(c.email) AND a.rn=1)`

func customerDeliveryFilter(status string) (string, error) {
	switch status {
	case "":
		return "1=1", nil
	case "none":
		return "attempts=0", nil
	case "attempted":
		return "attempts>0", nil
	case "accepted", "failed", "unknown", "sending", "queued":
		return status + ">0", nil
	default:
		return "", errors.New("不支持的客户发送状态筛选")
	}
}

func validCustomerProvider(provider string) bool {
	if provider == "" || provider == "other" {
		return true
	}
	for _, candidate := range customerProviderDomains {
		if candidate.key == provider {
			return true
		}
	}
	return false
}

func customerDeliveryList(db *sql.DB, q customerRequest) (any, error) {
	filter, err := customerDeliveryFilter(q.DeliveryStatus)
	if err != nil {
		return nil, err
	}
	if !singleLine(q.Query, 512) || !validLabel(q.Group) || !validCustomerProvider(q.Provider) || !validSourceQQGroupID(q.SourceQQGroupID) {
		return nil, errors.New("客户查询条件格式不正确")
	}
	if q.PageSize <= 0 {
		q.PageSize = 10
	}
	q.PageSize = min(1000, q.PageSize)
	return customerDeliveryListSized(db, q, filter)
}

func customerDeliveryListSized(db *sql.DB, q customerRequest, filter string) (any, error) {
	// A single statement returns the clamped page and total even when no rows
	// match. All counts, recent results and filters share the same DB snapshot.
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	tables, err := customerDeliveryTables(tx)
	if err != nil {
		return nil, err
	}
	base := `WITH contacts AS (SELECT id,email,name,group_name,updated,` + customerProviderSQL("email") + ` AS provider FROM customers
 WHERE (?='' OR instr(lower(email),lower(?))>0 OR instr(lower(name),lower(?))>0
 OR EXISTS(SELECT 1 FROM qq_customer_profiles qp WHERE qp.customer_id=customers.id
 AND (instr(qp.qq,?)>0 OR instr(lower(qp.nickname),lower(?))>0 OR instr(lower(qp.card),lower(?))>0))) AND (?='' OR group_name=?)
 AND (?='' OR ` + customerProviderSQL("email") + `=?) AND (?='' OR EXISTS(SELECT 1 FROM qq_customer_profiles source_profile WHERE source_profile.customer_id=customers.id AND ` + sourceQQGroupMembership("source_profile.source_groups") + `))),`
	query := base + customerDeliveryEventCTE(tables) + customerDeliveryAggregates + `,
 filtered AS (SELECT * FROM enriched WHERE ` + filter + `),
 totals AS (SELECT count(*) AS total,min(?,max(1,(count(*)+?-1)/?)) AS page FROM filtered),
 paged AS (SELECT * FROM filtered ORDER BY id DESC LIMIT ? OFFSET (SELECT (page-1)*? FROM totals))
 SELECT p.id,p.email,p.name,p.group_name,p.updated,p.provider,p.attempts,p.accepted,p.failed,p.unknown,p.sending,p.queued,
 p.last_attempt,p.last_accepted,p.last_state,p.last_sender,p.last_subject,p.last_reported_at,t.total,t.page
 FROM totals t LEFT JOIN paged p ON 1=1 ORDER BY p.id DESC`
	args := []any{q.Query, q.Query, q.Query, q.Query, q.Query, q.Query, q.Group, q.Group, q.Provider, q.Provider, q.SourceQQGroupID, q.SourceQQGroupID,
		max(1, q.Page), q.PageSize, q.PageSize, q.PageSize, q.PageSize}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	items := []customerRecord{}
	total, page := 0, 1
	for rows.Next() {
		var id sql.NullInt64
		var email, name, group, updated, provider sql.NullString
		var attempts, accepted, failed, unknown, sending, queued sql.NullInt64
		var lastAttempt, lastAccepted, lastState, lastSender, lastSubject, lastReportedAt sql.NullString
		if err = rows.Scan(&id, &email, &name, &group, &updated, &provider, &attempts, &accepted, &failed, &unknown, &sending, &queued,
			&lastAttempt, &lastAccepted, &lastState, &lastSender, &lastSubject, &lastReportedAt, &total, &page); err != nil {
			rows.Close()
			return nil, err
		}
		if id.Valid {
			items = append(items, customerRecord{ID: id.Int64, Email: email.String, Name: name.String, Group: group.String,
				Updated: updated.String, Provider: provider.String, Delivery: customerDeliverySummary{
					HasAttempted: attempts.Int64 > 0, HasAccepted: accepted.Int64 > 0, Attempts: int(attempts.Int64), Accepted: int(accepted.Int64),
					Failed: int(failed.Int64), Unknown: int(unknown.Int64), Sending: int(sending.Int64), Queued: int(queued.Int64),
					LastAttemptAt: lastAttempt.String, LastAcceptedAt: lastAccepted.String, LastState: lastState.String,
					LastSender: lastSender.String, LastSubject: lastSubject.String, LastReportedAt: lastReportedAt.String}})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	groups, err := readStrings(tx, "SELECT DISTINCT group_name FROM customers WHERE group_name<>'' ORDER BY group_name COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	if err = attachQQCustomerProfiles(tx, items); err != nil {
		return nil, err
	}
	sourceGroups, err := readSourceQQGroups(tx)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "total": total, "page": page, "pageSize": q.PageSize, "groups": groups, "sourceQQGroups": sourceGroups, "sourceQQGroupID": q.SourceQQGroupID}, nil
}

type customerDeliveryEvent struct {
	Source     string `json:"source"`
	LogID      int64  `json:"logID"`
	TaskID     int64  `json:"taskID"`
	State      string `json:"state"`
	Sender     string `json:"sender"`
	Subject    string `json:"subject"`
	Updated    string `json:"updated"`
	ReportedAt string `json:"reportedAt"`
}

func customerDeliveryHistory(db *sql.DB, q customerRequest) (any, error) {
	if q.ID < 1 {
		return nil, errors.New("请选择一个客户查看发送记录")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var email string
	if err = tx.QueryRow("SELECT email FROM customers WHERE id=?", q.ID).Scan(&email); errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("客户已删除，请刷新列表")
	} else if err != nil {
		return nil, err
	}
	tables, err := customerDeliveryTables(tx)
	if err != nil {
		return nil, err
	}
	cte := "WITH contacts AS (SELECT email FROM customers WHERE id=?)," + customerDeliveryEventCTE(tables)
	var delivery customerDeliverySummary
	err = tx.QueryRow(cte+customerDeliveryAggregates+`
 SELECT attempts,accepted,failed,unknown,sending,queued,last_attempt,last_accepted,last_state,last_sender,last_subject,last_reported_at
 FROM enriched`, q.ID).Scan(&delivery.Attempts, &delivery.Accepted, &delivery.Failed, &delivery.Unknown, &delivery.Sending, &delivery.Queued,
		&delivery.LastAttemptAt, &delivery.LastAcceptedAt, &delivery.LastState, &delivery.LastSender, &delivery.LastSubject, &delivery.LastReportedAt)
	if err != nil {
		return nil, err
	}
	delivery.HasAttempted, delivery.HasAccepted = delivery.Attempts > 0, delivery.Accepted > 0
	var total int
	if err = tx.QueryRow(cte+" SELECT count(*) FROM customer_events", q.ID).Scan(&total); err != nil {
		return nil, err
	}
	page := min(max(1, q.Page), max(1, (total+19)/20))
	rows, err := tx.Query(cte+" SELECT source,log_id,task_id,state,sender,subject,updated,reported_at FROM customer_events ORDER BY updated DESC,log_id DESC,task_id DESC LIMIT 20 OFFSET ?", q.ID, (page-1)*20)
	if err != nil {
		return nil, err
	}
	items := []customerDeliveryEvent{}
	for rows.Next() {
		var event customerDeliveryEvent
		if err = rows.Scan(&event.Source, &event.LogID, &event.TaskID, &event.State, &event.Sender, &event.Subject, &event.Updated, &event.ReportedAt); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, event)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"email": email, "items": items, "delivery": delivery, "total": total, "page": page, "pageSize": 20,
		"note": fmt.Sprintf("仅显示此工作区仍保留的记录；服务商已接受不等于送达。%s", "待发送条目没有实际提交；人工核对不改变原始结果，也不是服务商接受或送达凭证。")}, nil
}
