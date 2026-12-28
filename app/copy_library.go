package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	copyLibraryPrimaryToken = "内容库"
	copyLibraryAliasToken   = "营销文案"
	maxCopyImportBatch      = 500
	maxCopyContentRunes     = 2000
	maxCopyContentBytes     = 8000
	maxCopyTitleRunes       = 80
)

var copyCategoryPattern = regexp.MustCompile(`^[A-Za-z0-9_\p{Han}]{1,34}$`)

type marketingCopy struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Content  string `json:"content"`
	Created  string `json:"created"`
	Updated  string `json:"updated"`
}

type copyLibraryRequest struct {
	ID        int64   `json:"ID"`
	IDs       []int64 `json:"IDs"`
	Title     string  `json:"Title"`
	Category  string  `json:"Category"`
	Content   string  `json:"Content"`
	Query     string  `json:"Query"`
	RawText   string  `json:"RawText"`
	Separator string  `json:"Separator"`
	Limit     int     `json:"Limit"`
}

func initCopyLibrary(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS marketing_copies(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 title TEXT NOT NULL DEFAULT '',
 category TEXT NOT NULL DEFAULT '',
 content TEXT NOT NULL,
 created TEXT NOT NULL,
 updated TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS marketing_copies_cat ON marketing_copies(category, id DESC);
 CREATE INDEX IF NOT EXISTS marketing_copies_updated ON marketing_copies(updated DESC, id DESC);`)
	return err
}

func validCopyCategory(cat string) bool {
	if cat == "" {
		return true
	}
	return copyCategoryPattern.MatchString(cat)
}

func isCopyLibraryField(name string) bool {
	if name == copyLibraryPrimaryToken || name == copyLibraryAliasToken {
		return true
	}
	if strings.HasPrefix(name, copyLibraryPrimaryToken+"_") {
		return validCopyCategory(strings.TrimPrefix(name, copyLibraryPrimaryToken+"_")) &&
			strings.TrimPrefix(name, copyLibraryPrimaryToken+"_") != ""
	}
	if strings.HasPrefix(name, copyLibraryAliasToken+"_") {
		return validCopyCategory(strings.TrimPrefix(name, copyLibraryAliasToken+"_")) &&
			strings.TrimPrefix(name, copyLibraryAliasToken+"_") != ""
	}
	return false
}

func copyLibraryCategory(name string) string {
	if strings.HasPrefix(name, copyLibraryPrimaryToken+"_") {
		return strings.TrimPrefix(name, copyLibraryPrimaryToken+"_")
	}
	if strings.HasPrefix(name, copyLibraryAliasToken+"_") {
		return strings.TrimPrefix(name, copyLibraryAliasToken+"_")
	}
	return ""
}

func copyPoolTokenName(category string) string {
	cat := strings.TrimSpace(category)
	if cat == "" {
		return copyLibraryPrimaryToken
	}
	return copyLibraryPrimaryToken + "_" + cat
}

func validateCopyTitle(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", nil
	}
	if !singleLine(t, maxCopyTitleRunes*4) || utf8.RuneCountInString(t) > maxCopyTitleRunes {
		return "", fmt.Errorf("文案标题须为单行且不超过 %d 字", maxCopyTitleRunes)
	}
	if strings.Contains(t, "{{") || strings.Contains(t, "}}") {
		return "", errors.New("文案标题不允许包含模板变量占位符")
	}
	return t, nil
}

func validateCopyContent(raw string) (string, error) {
	v := strings.TrimSpace(emailLF(raw))
	if v == "" {
		return "", errors.New("营销文案正文不能为空")
	}
	if !utf8.ValidString(v) {
		return "", errors.New("营销文案包含无效字符")
	}
	if utf8.RuneCountInString(v) > maxCopyContentRunes || len(v) > maxCopyContentBytes {
		return "", fmt.Errorf("营销文案过长（最多 %d 字 / %d 字节）", maxCopyContentRunes, maxCopyContentBytes)
	}
	if strings.Contains(v, "{{") || strings.Contains(v, "}}") {
		return "", errors.New("营销文案不允许包含 {{ 或 }} 占位符")
	}
	if strings.IndexFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
		return "", errors.New("营销文案包含不支持的控制字符")
	}
	return v, nil
}

func defaultCopyTitle(content string) string {
	first := content
	if idx := strings.IndexByte(first, '\n'); idx >= 0 {
		first = first[:idx]
	}
	first = strings.TrimSpace(first)
	runes := []rune(first)
	if len(runes) > 22 {
		return string(runes[:22]) + "…"
	}
	return first
}

func applyCopyPoolsToItem(source item, copyPools map[string]string) item {
	if len(copyPools) == 0 {
		return source
	}
	replace := func(text string) string {
		return emailTemplateToken.ReplaceAllStringFunc(text, func(tok string) string {
			name := tok[2 : len(tok)-2]
			if cat, ok := copyPools[name]; ok {
				return "{{" + copyPoolTokenName(cat) + "}}"
			}
			return tok
		})
	}
	source.Subject = replace(source.Subject)
	source.Body = replace(source.Body)
	return source
}

// loadCopyPoolsForFields fetches all marketing copy entries required by the
// given template fields in one query per distinct category.
func loadCopyPoolsForFields(ctx context.Context, db storeReader, fields []string) (map[string][]string, error) {
	needed := map[string]string{}
	for _, f := range fields {
		if isCopyLibraryField(f) {
			needed[f] = copyLibraryCategory(f)
		}
	}
	if len(needed) == 0 {
		return nil, nil
	}
	byCat := map[string][]string{}
	for _, cat := range needed {
		if _, loaded := byCat[cat]; loaded {
			continue
		}
		var rows *sql.Rows
		var err error
		if cat == "" {
			rows, err = db.Query("SELECT content FROM marketing_copies ORDER BY id DESC")
		} else {
			rows, err = db.Query("SELECT content FROM marketing_copies WHERE category=? ORDER BY id DESC", cat)
		}
		if err != nil {
			return nil, err
		}
		list := []string{}
		for rows.Next() {
			var content string
			if scanErr := rows.Scan(&content); scanErr != nil {
				rows.Close()
				return nil, scanErr
			}
			if cleaned, vErr := validateCopyContent(content); vErr == nil {
				list = append(list, cleaned)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			if cat == "" {
				return nil, errors.New("营销文案库为空，请先在「内容库」添加营销文案后再创建发送任务")
			}
			return nil, fmt.Errorf("营销文案库分类「%s」暂无文案，请先在「内容库」添加文案后再创建任务", cat)
		}
		byCat[cat] = list
	}
	out := make(map[string][]string, len(needed))
	for field, cat := range needed {
		out[field] = byCat[cat]
	}
	return out, nil
}

func pickRandomCopy(pool []string) (string, error) {
	if len(pool) == 0 {
		return "", errors.New("营销文案库为空，任务未创建")
	}
	if len(pool) == 1 {
		return pool[0], nil
	}
	n, err := rand.Int(taskRecipientRandom, big.NewInt(int64(len(pool))))
	if err != nil {
		return "", errors.New("随机抽取营销文案失败，任务未创建；请稍后重试")
	}
	return pool[n.Int64()], nil
}

func splitCopyImportBlocks(raw, separator string) []string {
	text := emailLF(raw)
	switch separator {
	case "line":
		return strings.Split(text, "\n")
	case "divider":
		lines := strings.Split(text, "\n")
		blocks := []string{}
		cur := []string{}
		for _, line := range lines {
			if strings.TrimSpace(line) == "---" || strings.TrimSpace(line) == "===" {
				if len(cur) > 0 {
					blocks = append(blocks, strings.Join(cur, "\n"))
					cur = nil
				}
				continue
			}
			cur = append(cur, line)
		}
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n"))
		}
		return blocks
	default:
		// Split by one or more blank lines (default "blank")
		lines := strings.Split(text, "\n")
		blocks := []string{}
		cur := []string{}
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				if len(cur) > 0 {
					blocks = append(blocks, strings.Join(cur, "\n"))
					cur = nil
				}
				continue
			}
			cur = append(cur, line)
		}
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n"))
		}
		return blocks
	}
}

func (d *desk) copyLibraryAPI(ctx context.Context, op string, q copyLibraryRequest) (any, error) {
	switch op {
	case "copiesList":
		return listMarketingCopies(d.db, q)
	case "copiesSave":
		return saveMarketingCopy(d.db, q)
	case "copiesImport":
		return importMarketingCopies(ctx, d.db, q)
	case "copiesDelete":
		return deleteMarketingCopies(ctx, d.db, q)
	default:
		return nil, errors.New("未知的内容库操作")
	}
}

func listMarketingCopies(db *sql.DB, q copyLibraryRequest) (any, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	cat := strings.TrimSpace(q.Category)
	query := strings.TrimSpace(q.Query)

	var totalAll int
	if err := db.QueryRow("SELECT count(*) FROM marketing_copies").Scan(&totalAll); err != nil {
		return nil, err
	}

	catRows, err := db.Query("SELECT category, count(*) FROM marketing_copies WHERE category<>'' GROUP BY category ORDER BY count(*) DESC, category ASC")
	if err != nil {
		return nil, err
	}
	categories := []string{}
	categoryCounts := map[string]int{}
	for catRows.Next() {
		var c string
		var cnt int
		if err = catRows.Scan(&c, &cnt); err != nil {
			catRows.Close()
			return nil, err
		}
		categories = append(categories, c)
		categoryCounts[c] = cnt
	}
	err = catRows.Err()
	catRows.Close()
	if err != nil {
		return nil, err
	}

	where := []string{"1=1"}
	args := []any{}
	if cat != "" {
		where = append(where, "category=?")
		args = append(args, cat)
	}
	if query != "" {
		where = append(where, "(instr(lower(title),lower(?))>0 OR instr(lower(content),lower(?))>0 OR instr(lower(category),lower(?))>0)")
		args = append(args, query, query, query)
	}
	whereSQL := strings.Join(where, " AND ")

	var total int
	if err = db.QueryRow("SELECT count(*) FROM marketing_copies WHERE "+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}

	listArgs := append(append([]any{}, args...), limit)
	rows, err := db.Query("SELECT id,title,category,content,created,updated FROM marketing_copies WHERE "+whereSQL+" ORDER BY updated DESC, id DESC LIMIT ?", listArgs...)
	if err != nil {
		return nil, err
	}
	items := []marketingCopy{}
	for rows.Next() {
		var row marketingCopy
		if err = rows.Scan(&row.ID, &row.Title, &row.Category, &row.Content, &row.Created, &row.Updated); err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"items":          items,
		"categories":     categories,
		"categoryCounts": categoryCounts,
		"total":          total,
		"totalAll":       totalAll,
	}, nil
}

func saveMarketingCopy(db *sql.DB, q copyLibraryRequest) (any, error) {
	cat := strings.TrimSpace(q.Category)
	if !validCopyCategory(cat) {
		return nil, errors.New("分类名称仅支持 1–34 位中英文、数字或下划线")
	}
	content, err := validateCopyContent(q.Content)
	if err != nil {
		return nil, err
	}
	title, err := validateCopyTitle(q.Title)
	if err != nil {
		return nil, err
	}
	if title == "" {
		title = defaultCopyTitle(content)
	}
	now := timestamp()
	if q.ID > 0 {
		res, err := db.Exec("UPDATE marketing_copies SET title=?,category=?,content=?,updated=? WHERE id=?", title, cat, content, now, q.ID)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return nil, errors.New("文案不存在或已被删除")
		}
		var out marketingCopy
		if err = db.QueryRow("SELECT id,title,category,content,created,updated FROM marketing_copies WHERE id=?", q.ID).
			Scan(&out.ID, &out.Title, &out.Category, &out.Content, &out.Created, &out.Updated); err != nil {
			return nil, err
		}
		return out, nil
	}
	res, err := db.Exec("INSERT INTO marketing_copies(title,category,content,created,updated) VALUES(?,?,?,?,?)", title, cat, content, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return marketingCopy{ID: id, Title: title, Category: cat, Content: content, Created: now, Updated: now}, nil
}

func importMarketingCopies(ctx context.Context, db *sql.DB, q copyLibraryRequest) (any, error) {
	cat := strings.TrimSpace(q.Category)
	if !validCopyCategory(cat) {
		return nil, errors.New("分类名称仅支持 1–34 位中英文、数字或下划线")
	}
	if strings.TrimSpace(q.RawText) == "" {
		return nil, errors.New("请粘贴要导入的营销文案内容")
	}
	blocks := splitCopyImportBlocks(q.RawText, q.Separator)
	cleaned := make([]string, 0, len(blocks))
	seen := map[string]bool{}
	skipped := 0
	for _, block := range blocks {
		trimmed := strings.TrimSpace(block)
		if trimmed == "" {
			continue
		}
		v, err := validateCopyContent(trimmed)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条文案：%w", len(cleaned)+1, err)
		}
		if seen[v] {
			skipped++
			continue
		}
		seen[v] = true
		cleaned = append(cleaned, v)
		if len(cleaned) > maxCopyImportBatch {
			return nil, fmt.Errorf("单次最多批量导入 %d 条文案", maxCopyImportBatch)
		}
	}
	if len(cleaned) == 0 {
		return nil, errors.New("未识别到可导入的有效文案")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := timestamp()
	for _, content := range cleaned {
		title := defaultCopyTitle(content)
		if _, err = tx.ExecContext(ctx, "INSERT INTO marketing_copies(title,category,content,created,updated) VALUES(?,?,?,?,?)", title, cat, content, now, now); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	var total int
	_ = db.QueryRow("SELECT count(*) FROM marketing_copies").Scan(&total)
	return map[string]any{"imported": len(cleaned), "skipped": skipped, "total": total}, nil
}

func deleteMarketingCopies(ctx context.Context, db *sql.DB, q copyLibraryRequest) (any, error) {
	ids := q.IDs
	if len(ids) == 0 && q.ID > 0 {
		ids = []int64{q.ID}
	}
	if len(ids) == 0 {
		return nil, errors.New("请选择要删除的文案")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var deleted int64
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		res, e := tx.ExecContext(ctx, "DELETE FROM marketing_copies WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		n, _ := res.RowsAffected()
		deleted += n
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	var total int
	_ = db.QueryRow("SELECT count(*) FROM marketing_copies").Scan(&total)
	return map[string]any{"deleted": deleted, "total": total}, nil
}
