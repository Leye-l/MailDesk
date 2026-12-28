package main

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"
)

// Preview contains the already-collected candidate roster, NOT a completed
// filtered snapshot. No preview identifier can authorize export or DB import.
func (d *desk) qqRosterPreviewPage(q qqRosterRequest) (any, error) {
	if len(q.Query) > 400 {
		return nil, errors.New("搜索内容过长，请缩短后再试")
	}
	preview, err := d.qqRosterPreview(q)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	rows := make([]qqRosterPerson, 0)
	for _, p := range preview.People {
		if needle == "" || strings.Contains(strings.ToLower(p.QQ+" "+p.Name+" "+p.Nickname+" "+p.Card), needle) || qqRosterMatchesSources(p, needle) {
			rows = append(rows, p)
		}
	}
	size := q.PageSize
	if size < 1 {
		size = 20
	}
	if size > 200 {
		size = 200
	}
	page := min(max(q.Page, 1), max(1, (len(rows)+size-1)/size))
	start := (page - 1) * size
	return struct {
		Items    []qqRosterPerson    `json:"items"`
		Total    int                 `json:"total"`
		Page     int                 `json:"page"`
		PageSize int                 `json:"pageSize"`
		Summary  qqRosterListSummary `json:"summary"`
		Options  qqRosterOptions     `json:"options"`
		Identity qqRosterIdentity    `json:"identity"`
		Created  string              `json:"created"`
		Complete bool                `json:"complete"`
	}{rows[start:min(start+size, len(rows))], len(rows), page, size, qqRosterListSummary{
		RawRows: preview.RawRows, ExcludedAccounts: preview.ExcludedAccounts, UniqueAccounts: len(preview.People),
		GroupsTotal: len(preview.Options.GroupIDs), Warnings: []string{}, MinimumQQLevel: preview.Options.MinimumQQLevel,
		LevelTotal: preview.LevelTotal, LevelChecked: preview.LevelChecked, ExcludedLowLevel: preview.ExcludedLowLevel,
		UnknownLevel: preview.UnknownLevel, CacheHits: preview.CacheHits, FreshChecks: preview.FreshChecks, PendingLevel: preview.PendingLevel,
	}, preview.Options, preview.Identity, preview.Created, false}, nil
}

func (d *desk) qqRosterRefilter(ctx context.Context, q qqRosterRequest) (any, error) {
	if !q.Confirm || q.MinimumQQLevel < 0 || q.MinimumQQLevel > 999 {
		return nil, errors.New("请明确确认新的等级门槛，关闭为 0，开启为 1–999 的整数")
	}
	s, err := d.qqRosterSnapshot(q)
	if err != nil {
		return nil, err
	}
	if q.MinimumQQLevel > 0 && !s.CanRefilterLevels {
		return nil, errors.New("这份名单没有完整核对账号等级，请重新提取并开启等级过滤")
	}
	all := s.EvaluatedPeople
	if all == nil && !s.CanRefilterLevels {
		all = s.People
	}
	out := make([]qqRosterPerson, 0, len(all))
	low, unknown := 0, 0
	for _, person := range all {
		if q.MinimumQQLevel == 0 {
			person.LevelState = "unfiltered"
		} else if person.QQLevel == nil {
			unknown++
			continue
		} else if *person.QQLevel < q.MinimumQQLevel {
			low++
			continue
		} else {
			person.LevelState = "passed"
		}
		out = append(out, person)
	}
	// This is a new view over the same immutable evaluated data. Do not extend
	// its original lifetime or pretend that cached metadata was queried again.
	s.Key, s.Created = rand.Text(), timestamp()
	s.People = out
	s.Options.MinimumQQLevel = q.MinimumQQLevel
	s.ExcludedLowLevel, s.UnknownLevel, s.PendingLevel = low, unknown, 0
	warnings := []string{}
	for _, warning := range s.Warnings {
		if !strings.Contains(warning, "账号等级未知") && !strings.Contains(warning, "等级未知的账号") {
			warnings = append(warnings, warning)
		}
	}
	s.Warnings = warnings
	if unknown > 0 {
		s.Warnings = append(s.Warnings, "等级未知的账号仍已排除；本次仅本地重筛，没有重新查询资料")
	}
	var save *qqCustomerSaveTx
	if s.Options.AutoSaveCustomers {
		release, err := d.qqCustomerGate.acquire(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		save, err = prepareQQRosterCustomerSave(ctx, d.db, s)
		if err != nil {
			return nil, errors.New("重新筛选的客户保存失败，原结果和已入库客户保持不变")
		}
		defer save.Rollback()
	}
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	c, j, current := d.qqRoster.connection, d.qqRoster.job, d.qqRoster.snapshot
	if c == nil || j == nil || current == nil || c.id != q.ConnectionID || j.id != q.JobID || j.state != "completed" || current.Key != q.SnapshotKey {
		return nil, errors.New("成员结果已变化，请刷新后重新筛选")
	}
	expires, err := time.Parse(time.RFC3339Nano, current.Expires)
	if err != nil || !time.Now().Before(expires) {
		return nil, errors.New("成员快照已到期，请重新提取后再筛选")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if save != nil {
		report, err := save.Commit()
		if err != nil {
			return nil, errors.New("重新筛选的客户提交失败，原结果和已入库客户保持不变")
		}
		s.CustomerSave = &report
	}
	d.qqRoster.snapshot = s
	d.qqRoster.preview = nil
	j.options = s.Options
	j.options.GroupIDs = append([]string{}, s.Options.GroupIDs...)
	j.uniqueAccounts, j.excludedLowLevel, j.unknownLevel, j.pendingLevel = len(out), low, unknown, 0
	j.updated = timestamp()
	j.warnings = append([]string{}, s.Warnings...)
	return d.qqRosterStatusLocked(qqRosterRequest{ConnectionID: c.id, JobID: j.id, Page: 1, PageSize: q.PageSize})
}
