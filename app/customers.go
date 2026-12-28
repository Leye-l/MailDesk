package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const maxCustomerImport = 10000

type customerRecord struct {
	ID        int64                   `json:"id"`
	Email     string                  `json:"email"`
	Name      string                  `json:"name"`
	Group     string                  `json:"group"`
	Updated   string                  `json:"updated"`
	Provider  string                  `json:"provider"`
	Delivery  customerDeliverySummary `json:"delivery"`
	QQProfile *qqCustomerProfile      `json:"qqProfile,omitempty"`
}

type customerRequest struct {
	ID                                                                   int64
	Updated, Email, Name, Group, Query, Text, Format, Suffix, PreviewKey string
	Provider, DeliveryStatus, SourceQQGroupID                            string
	Page, PageSize                                                       int
	Rows                                                                 []customerRecord
}

type customerIssue struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

type customerImportRow struct {
	Line      int    `json:"line"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	Group     string `json:"group"`
	Completed bool   `json:"completed"`
}

type customerImportReport struct {
	Valid      int                 `json:"valid"`
	Added      int                 `json:"added"`
	Duplicates int                 `json:"duplicates"`
	Completed  int                 `json:"completed"`
	Invalid    []customerIssue     `json:"invalid"`
	Rows       []customerImportRow `json:"rows"`
	PreviewKey string              `json:"previewKey"`
}

func initCustomers(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS customers(
 id INTEGER PRIMARY KEY AUTOINCREMENT,email TEXT COLLATE NOCASE NOT NULL UNIQUE,
 name TEXT NOT NULL DEFAULT '',group_name TEXT NOT NULL DEFAULT '',updated TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS customers_group ON customers(group_name,id);
 CREATE TABLE IF NOT EXISTS customers_meta(id INTEGER PRIMARY KEY CHECK(id=1),revision TEXT NOT NULL);
 INSERT OR IGNORE INTO customers_meta(id,revision) VALUES(1,'initial');`)
	if err != nil {
		return err
	}
	return initQQCustomers(db)
}

func customerDomain(raw string) (string, error) {
	domain := strings.ToLower(strings.TrimSpace(raw))
	domain = strings.TrimPrefix(domain, "@")
	if domain == "" && strings.TrimSpace(raw) == "" {
		return "", nil
	}
	if domain == "" || strings.ContainsAny(domain, "@/\\:;|,<>\"'") || !address("customer@"+domain) {
		return "", errors.New("默认后缀应为 qq.com 或 @qq.com 这样的邮箱域名")
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 || len(domain) > 253 {
		return "", errors.New("默认后缀须为完整邮箱域名，例如 qq.com")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("默认后缀的域名格式不正确")
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", errors.New("自定义后缀请使用 ASCII 域名（国际化域名使用 punycode）")
			}
		}
	}
	return domain, nil
}

func validCustomerFields(email, name, group string) bool {
	return address(email) && singleLine(name, 160) && validLabel(group)
}

// Parsing is shared by preview and commit: a complete address is never rewritten.
func parseCustomers(q customerRequest) (customerImportReport, error) {
	report := customerImportReport{Invalid: []customerIssue{}, Rows: []customerImportRow{}}
	if len(q.Text) > 2<<20 || !utf8.ValidString(q.Text) || strings.TrimSpace(q.Text) == "" {
		return report, errors.New("请选择不超过 2 MiB 的非空 UTF-8 客户名单")
	}
	if !validLabel(strings.TrimSpace(q.Group)) {
		return report, errors.New("请填写简短的客户分组名")
	}
	domain, err := customerDomain(q.Suffix)
	if err != nil {
		return report, err
	}
	text := strings.TrimPrefix(strings.ReplaceAll(strings.ReplaceAll(q.Text, "\r\n", "\n"), "\r", "\n"), "\ufeff")
	seen := map[string]bool{}
	count := 0
	add := func(line int, email, name, group string) error {
		count++
		if count > maxCustomerImport {
			return fmt.Errorf("一次最多导入 %d 条客户，请拆分文件", maxCustomerImport)
		}
		email, name, group = strings.TrimSpace(email), strings.TrimSpace(name), strings.TrimSpace(group)
		completed := false
		if !strings.Contains(email, "@") && domain != "" && email != "" {
			email += "@" + domain
			completed = true
		}
		if group == "" {
			group = strings.TrimSpace(q.Group)
		}
		if !validCustomerFields(email, name, group) {
			report.Invalid = append(report.Invalid, customerIssue{line, "邮箱格式或姓名、分组长度不正确；含 @ 的不完整地址不会补齐"})
			return nil
		}
		key := strings.ToLower(email)
		if seen[key] {
			report.Duplicates++
			return nil
		}
		seen[key] = true
		report.Valid++
		if completed {
			report.Completed++
		}
		report.Rows = append(report.Rows, customerImportRow{line, email, name, group, completed})
		return nil
	}
	switch strings.ToLower(q.Format) {
	case "", "txt":
		for idx, line := range strings.Split(text, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if err := add(idx+1, line, "", ""); err != nil {
				return report, err
			}
		}
	case "csv":
		reader := csv.NewReader(strings.NewReader(text))
		reader.FieldsPerRecord = -1
		reader.TrimLeadingSpace = true
		first := true
		columns := map[string]int{"email": 0, "name": 1, "group": 2}
		header := false
		for {
			fields, readErr := reader.Read()
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				var parseError *csv.ParseError
				if errors.As(readErr, &parseError) {
					return report, fmt.Errorf("CSV 第 %d 行引号或列格式错误，未导入", parseError.Line)
				}
				return report, errors.New("CSV 读取失败，未导入")
			}
			line, _ := reader.FieldPos(0)
			if first {
				first = false
				key := strings.ToLower(strings.TrimSpace(fields[0]))
				if key == "email" || key == "邮箱" {
					header = true
					columns = map[string]int{}
					for idx, cell := range fields {
						cell = strings.ToLower(strings.TrimSpace(cell))
						switch cell {
						case "邮箱":
							cell = "email"
						case "姓名":
							cell = "name"
						case "分组":
							cell = "group"
						}
						if cell != "email" && cell != "name" && cell != "group" {
							return report, errors.New("CSV 表头只支持 email、name、group（邮箱、姓名、分组）")
						}
						if _, duplicate := columns[cell]; duplicate {
							return report, errors.New("CSV 表头有重复列")
						}
						columns[cell] = idx
					}
					continue
				}
			}
			if len(fields) > 3 || header && len(fields) != len(columns) {
				count++
				if count > maxCustomerImport {
					return report, fmt.Errorf("一次最多导入 %d 条客户，请拆分文件", maxCustomerImport)
				}
				report.Invalid = append(report.Invalid, customerIssue{line, "CSV 列数不正确，仅支持邮箱、姓名、分组"})
				continue
			}
			value := func(key string) string {
				idx, ok := columns[key]
				if !ok || idx >= len(fields) {
					return ""
				}
				return fields[idx]
			}
			if err := add(line, value("email"), value("name"), value("group")); err != nil {
				return report, err
			}
		}
	default:
		return report, errors.New("客户文件格式只支持 TXT 或 CSV")
	}
	if count == 0 {
		return report, errors.New("文件没有客户数据行")
	}
	return report, nil
}

func customerPreviewKey(q customerRequest, revision string) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode([]string{q.Text, q.Format, q.Suffix, q.Group, revision})
	return hex.EncodeToString(h.Sum(nil))
}

func customerImport(ctx context.Context, db *sql.DB, q customerRequest, commit bool) (any, error) {
	report, err := parseCustomers(q)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM customers_meta WHERE id=1").Scan(&version); err != nil {
		return nil, err
	}
	report.PreviewKey = customerPreviewKey(q, version)
	if commit && (q.PreviewKey == "" || q.PreviewKey != report.PreviewKey) {
		return nil, errors.New("客户名单或导入设置已变化，请重新检查并确认导入")
	}
	newRows := make([]customerImportRow, 0, len(report.Rows))
	for _, row := range report.Rows {
		var exists bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM customers WHERE email=?)", row.Email).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			report.Duplicates++
			if row.Completed {
				report.Completed--
			}
			continue
		}
		newRows = append(newRows, row)
	}
	report.Rows = newRows
	report.Added = len(newRows)
	if commit && len(newRows) > 0 {
		now := nextRevision(version)
		for _, row := range newRows {
			if _, err = tx.ExecContext(ctx, "INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)", row.Email, row.Name, row.Group, now); err != nil {
				return nil, err
			}
		}
		if _, err = tx.ExecContext(ctx, "UPDATE customers_meta SET revision=? WHERE id=1", now); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return report, nil
}

func customerList(db *sql.DB, q customerRequest) (any, error) {
	return customerDeliveryList(db, q)
}

func customerSave(ctx context.Context, db *sql.DB, q customerRequest) (any, error) {
	if q.ID < 0 {
		return nil, errors.New("客户标识格式不正确")
	}
	q.Email, q.Name, q.Group = strings.TrimSpace(q.Email), strings.TrimSpace(q.Name), strings.TrimSpace(q.Group)
	if !validCustomerFields(q.Email, q.Name, q.Group) {
		return nil, errors.New("请填写完整邮箱，姓名不超过 160 字节，分组不超过 80 字节")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM customers_meta WHERE id=1").Scan(&version); err != nil {
		return nil, err
	}
	now := nextRevision(version)
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM customers WHERE email=? AND id<>?)", q.Email, q.ID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, errors.New("这个客户邮箱已存在")
	}
	if q.ID > 0 {
		out, e := tx.ExecContext(ctx, "UPDATE customers SET email=?,name=?,group_name=?,updated=? WHERE id=? AND updated=?", q.Email, q.Name, q.Group, now, q.ID, q.Updated)
		if e != nil {
			return nil, e
		}
		if e = changed(out); e != nil {
			return nil, errors.New("客户已在其他窗口更改或删除，请刷新后重试")
		}
	} else {
		out, e := tx.ExecContext(ctx, "INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)", q.Email, q.Name, q.Group, now)
		if e != nil {
			return nil, e
		}
		q.ID, err = out.LastInsertId()
		if err != nil {
			return nil, err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE customers_meta SET revision=? WHERE id=1", now); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return customerRecord{ID: q.ID, Email: q.Email, Name: q.Name, Group: q.Group, Updated: now, Provider: customerProvider(q.Email)}, nil
}

func customerDelete(ctx context.Context, db *sql.DB, q customerRequest) (any, error) {
	if len(q.Rows) == 0 || len(q.Rows) > 1000 {
		return nil, errors.New("请选择 1 到 1000 个客户")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	seen := map[int64]bool{}
	for _, row := range q.Rows {
		if row.ID < 1 || row.Updated == "" || seen[row.ID] {
			return nil, errors.New("客户选择已变化，请刷新后重试")
		}
		seen[row.ID] = true
		out, e := tx.ExecContext(ctx, "DELETE FROM customers WHERE id=? AND updated=?", row.ID, row.Updated)
		if e != nil {
			return nil, e
		}
		if e = changed(out); e != nil {
			return nil, errors.New("客户已在其他窗口更改或删除，未删除任何客户")
		}
	}
	var version string
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM customers_meta WHERE id=1").Scan(&version); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE customers_meta SET revision=? WHERE id=1", nextRevision(version)); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": len(q.Rows)}, nil
}

func (d *desk) customersAPI(ctx context.Context, op string, q customerRequest) (any, error) {
	switch op {
	case "customersList":
		return customerList(d.db, q)
	case "customersDelivery":
		return customerDeliveryHistory(d.db, q)
	case "customersPreview":
		return customerImport(ctx, d.db, q, false)
	case "customersImport":
		return customerImport(ctx, d.db, q, true)
	case "customersSave":
		return customerSave(ctx, d.db, q)
	case "customersDelete":
		return customerDelete(ctx, d.db, q)
	}
	return nil, errors.New("不支持的客户操作")
}
