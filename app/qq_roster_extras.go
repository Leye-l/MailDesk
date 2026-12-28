package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type qqRosterListSummary struct {
	RawRows          int      `json:"rawRows"`
	ExcludedAccounts int      `json:"excludedAccounts"`
	InvalidRows      int      `json:"invalidRows"`
	UniqueAccounts   int      `json:"uniqueAccounts"`
	GroupsTotal      int      `json:"groupsTotal"`
	Warnings         []string `json:"warnings"`
	MinimumQQLevel   int      `json:"minimumQQLevel"`
	LevelTotal       int      `json:"levelTotal"`
	LevelChecked     int      `json:"levelChecked"`
	ExcludedLowLevel int      `json:"excludedLowLevel"`
	UnknownLevel     int      `json:"unknownLevel"`
	CacheHits        int      `json:"cacheHits"`
	FreshChecks      int      `json:"freshChecks"`
	PendingLevel     int      `json:"pendingLevel"`
}

func (d *desk) qqRosterExtras(ctx context.Context, op string, q qqRosterRequest) (any, error) {
	if op == "qqRosterPreview" {
		return d.qqRosterPreviewPage(q)
	}
	if op == "qqRosterRefilter" {
		return d.qqRosterRefilter(ctx, q)
	}
	if op == "qqRosterSource" {
		return detectQQRosterSource()
	}
	if op == "qqRosterState" {
		// A browser reload must not orphan a running backend job. This is only
		// local public state recovery: no OneBot contact and no token output.
		d.qqMu.Lock()
		c, j := d.qqRoster.connection, d.qqRoster.job
		if c == nil {
			d.qqMu.Unlock()
			return map[string]any{"connected": false}, nil
		}
		result := qqRosterConnectionPublic(c).(map[string]any)
		if j != nil {
			status, err := d.qqRosterStatusLocked(qqRosterRequest{ConnectionID: c.id, JobID: j.id})
			if err == nil {
				result["job"] = status
			}
		}
		d.qqMu.Unlock()
		result["groups"] = annotateFetchedQQGroups(d.db, result["groups"].([]qqRosterGroup))
		return result, nil
	}
	snapshot, err := d.qqRosterSnapshot(q)
	if err != nil {
		return nil, err
	}
	switch op {
	case "qqRosterList":
		if len(q.Query) > 400 {
			return nil, errors.New("搜索内容过长，请缩短后再试")
		}
		query := strings.ToLower(strings.TrimSpace(q.Query))
		matches := make([]qqRosterPerson, 0)
		for _, person := range snapshot.People {
			if query == "" || strings.Contains(strings.ToLower(person.QQ+" "+person.Name+" "+person.Nickname+" "+person.Card+" "+person.SourceGroupName), query) || qqRosterMatchesSources(person, query) {
				matches = append(matches, person)
			}
		}
		pageSize := q.PageSize
		if pageSize < 1 {
			pageSize = 50
		}
		if pageSize > 200 {
			pageSize = 200
		}
		pages := max(1, (len(matches)+pageSize-1)/pageSize)
		page := min(max(q.Page, 1), pages)
		start := (page - 1) * pageSize
		return struct {
			Items             []qqRosterPerson      `json:"items"`
			Total             int                   `json:"total"`
			Page              int                   `json:"page"`
			PageSize          int                   `json:"pageSize"`
			Summary           qqRosterListSummary   `json:"summary"`
			SnapshotKey       string                `json:"snapshotKey"`
			Created           string                `json:"created"`
			ExpiresAt         string                `json:"expiresAt"`
			Identity          qqRosterIdentity      `json:"identity"`
			Options           qqRosterOptions       `json:"options"`
			CanRefilterLevels bool                  `json:"canRefilterLevels"`
			CustomerSave      *qqCustomerSaveReport `json:"customerSave,omitempty"`
		}{matches[start:min(start+pageSize, len(matches))], len(matches), page, pageSize,
			qqRosterListSummary{
				RawRows: snapshot.RawRows, ExcludedAccounts: snapshot.ExcludedAccounts,
				InvalidRows: snapshot.InvalidRows, UniqueAccounts: len(snapshot.People),
				GroupsTotal: len(snapshot.Groups), Warnings: snapshot.Warnings,
				MinimumQQLevel: snapshot.Options.MinimumQQLevel, LevelTotal: snapshot.LevelTotal,
				LevelChecked: snapshot.LevelChecked, ExcludedLowLevel: snapshot.ExcludedLowLevel,
				UnknownLevel: snapshot.UnknownLevel,
				CacheHits:    snapshot.CacheHits, FreshChecks: snapshot.FreshChecks, PendingLevel: snapshot.PendingLevel,
			},
			snapshot.Key, snapshot.Created, snapshot.Expires, snapshot.Identity, snapshot.Options, snapshot.CanRefilterLevels, cloneQQCustomerSaveReport(snapshot.CustomerSave)}, nil
	case "qqRosterExport":
		return qqRosterExport(snapshot, q.Format)
	case "qqRosterCustomerPreview", "qqRosterCustomerImport":
		// New clients already persist this completed view atomically. Keep the
		// legacy manual path only for legacy non-autosave snapshots.
		if snapshot.Options.AutoSaveCustomers {
			return nil, errors.New("本轮结果已自动保存到客户管理，无需再次手动导入")
		}
		if !q.AcceptCandidates {
			return nil, errors.New("请先确认：QQ 号码将转换为候选 @qq.com 地址，地址存在和可投递性尚未验证")
		}
		if len(snapshot.People) == 0 {
			return nil, errors.New("当前快照没有可导入的成员")
		}
		request, err := qqRosterCustomerRequest(snapshot, q.Group)
		if err != nil {
			return nil, err
		}
		release, err := d.qqCustomerGate.acquire(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		// Hold the short-lived roster lock across the local DB transaction. A new
		// collection/disconnect cannot validate an old preview concurrently.
		d.qqMu.Lock()
		defer d.qqMu.Unlock()
		if d.qqRoster.connection == nil || d.qqRoster.connection.id != q.ConnectionID || d.qqRoster.job == nil || d.qqRoster.job.id != q.JobID || d.qqRoster.job.state != "completed" || d.qqRoster.snapshot == nil || d.qqRoster.snapshot.Key != q.SnapshotKey {
			return nil, errors.New("成员快照已变化，请重新提取并检查客户名单")
		}
		expires, err := time.Parse(time.RFC3339Nano, snapshot.Expires)
		if err != nil || !time.Now().Before(expires) {
			return nil, errors.New("成员快照已过期，请重新提取")
		}
		raw, err := customerImport(ctx, d.db, request, false)
		if err != nil {
			return nil, err
		}
		report, ok := raw.(customerImportReport)
		if !ok {
			return nil, errors.New("客户检查结果格式不正确，未导入")
		}
		boundKey := qqRosterCustomerPreviewKey(snapshot, q, report.PreviewKey)
		if op == "qqRosterCustomerImport" {
			if !q.Confirm || q.PreviewKey == "" || q.PreviewKey != boundKey {
				return nil, errors.New("客户名单或成员快照已变化，请重新检查并明确确认导入")
			}
			if len(report.Invalid) != 0 {
				return nil, errors.New("客户名单存在无效行，请调整姓名或分组后重新检查")
			}
			request.PreviewKey = report.PreviewKey
			committed, err := customerImport(ctx, d.db, request, true)
			if err != nil {
				return nil, err
			}
			report = committed.(customerImportReport)
		}
		report.PreviewKey = boundKey
		return report, nil
	default:
		return nil, errors.New("未知的成员操作")
	}
}

func qqRosterMatchesSources(person qqRosterPerson, query string) bool {
	for _, group := range person.Groups {
		if strings.Contains(strings.ToLower(group.ID+" "+group.Name), query) {
			return true
		}
	}
	return false
}

func qqRosterCustomerPreviewKey(snapshot *qqRosterSnapshot, q qqRosterRequest, customerKey string) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode([]any{snapshot.Key, snapshot.JobID, snapshot.ConnectionID, snapshot.Options, q.Group, q.AcceptCandidates, customerKey})
	return hex.EncodeToString(h.Sum(nil))
}

func qqRosterCustomerRequest(snapshot *qqRosterSnapshot, group string) (customerRequest, error) {
	if len(snapshot.People) > maxCustomerImport {
		return customerRequest{}, fmt.Errorf("当前快照超过单次 %d 条客户上限，请缩小选群范围；完整名单仍可导出", maxCustomerImport)
	}
	group = strings.TrimSpace(group)
	if !validLabel(group) {
		return customerRequest{}, errors.New("客户分组须为单行，且不超过 80 字节")
	}
	var text strings.Builder
	w := csv.NewWriter(&text)
	_ = w.Write([]string{"email", "name", "group"})
	for _, person := range snapshot.People {
		// QQ is canonical and immutable in a completed snapshot. Derive a
		// candidate, never accept an arbitrary client-provided email override.
		if err := w.Write([]string{person.QQ + "@qq.com", qqRosterCustomerName(person.Name), group}); err != nil {
			return customerRequest{}, errors.New("客户名单转换失败，未导入")
		}
	}
	w.Flush()
	if w.Error() != nil || text.Len() > 2<<20 {
		return customerRequest{}, errors.New("客户名单超过 2 MiB，请缩小选群范围；完整名单仍可导出")
	}
	return customerRequest{Text: text.String(), Format: "csv", Group: group}, nil
}

// Name normalization is only for the existing customer's single-line field.
// Exports preserve original names (CSV adds formula neutralization).
func qqRosterCustomerName(name string) string {
	name = strings.Join(strings.FieldsFunc(name, unicode.IsControl), " ")
	name = strings.TrimSpace(name)
	for len(name) > 160 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func qqRosterCSVCell(value string) string {
	trimmed := strings.TrimLeftFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func qqRosterExport(snapshot *qqRosterSnapshot, format string) (any, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		format = "txt"
	}
	var text strings.Builder
	mime := "text/plain;charset=utf-8"
	switch format {
	case "txt":
		for _, person := range snapshot.People {
			text.WriteString(person.QQ)
			text.WriteByte('\n')
		}
	case "csv":
		mime = "text/csv;charset=utf-8"
		text.WriteRune('\ufeff')
		w := csv.NewWriter(&text)
		_ = w.Write([]string{"qq", "name", "nickname", "card", "email_candidate", "source_groups", "source_count", "qq_level", "level_checked_at", "level_source"})
		for _, person := range snapshot.People {
			groups := make([]string, 0, len(person.Groups))
			for _, group := range person.Groups {
				groups = append(groups, group.ID+" "+group.Name+" ("+group.Role+")")
			}
			row := []string{person.QQ, person.Name, person.Nickname, person.Card, person.QQ + "@qq.com", strings.Join(groups, " | "), fmt.Sprint(len(person.Groups))}
			level := ""
			if person.QQLevel != nil {
				level = fmt.Sprint(*person.QQLevel)
			}
			row = append(row, level, person.LevelCheckedAt, person.LevelSource)
			for i := range row {
				row[i] = qqRosterCSVCell(row[i])
			}
			if err := w.Write(row); err != nil {
				return nil, errors.New("成员 CSV 导出失败")
			}
		}
		w.Flush()
		if w.Error() != nil {
			return nil, errors.New("成员 CSV 导出失败")
		}
	case "json":
		mime = "application/json;charset=utf-8"
		encoded, err := json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			return nil, errors.New("成员 JSON 导出失败")
		}
		text.Write(encoded)
		text.WriteByte('\n')
	default:
		return nil, errors.New("成员导出格式仅支持 TXT、CSV 或 JSON")
	}
	return struct {
		Filename string `json:"filename"`
		MIME     string `json:"mime"`
		Content  string `json:"content"`
	}{"qq-members-" + time.Now().UTC().Format("20060102-150405.000000000") + "." + format, mime, text.String()}, nil
}
