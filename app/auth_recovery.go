package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	defaultAuthRecoveryConcurrency = 20
	maxAuthRecoveryConcurrency     = 32
	maxAuthRecoveryErrors          = 2000
)

type authRecoveryRequest struct {
	Group       string
	IncludeAll  bool
	Concurrency int
}

type authRecoveryError struct {
	ID        int64  `json:"id"`
	Sender    string `json:"sender"`
	Updated   string `json:"updated"`
	Reason    string `json:"reason"`
	Permanent bool   `json:"permanent"`
}

type authRecoverySnapshot struct {
	Running         bool                `json:"running"`
	Total           int                 `json:"total"`
	Skipped         int                 `json:"skipped"`
	Completed       int                 `json:"completed"`
	Recovered       int                 `json:"recovered"`
	PermanentFailed int                 `json:"permanentFailed"`
	TransientFailed int                 `json:"transientFailed"`
	Concurrency     int                 `json:"concurrency"`
	StartedAt       string              `json:"startedAt,omitempty"`
	FinishedAt      string              `json:"finishedAt,omitempty"`
	Cancelled       bool                `json:"cancelled"`
	Errors          []authRecoveryError `json:"errors"`
	ReauthRemaining int                 `json:"reauthRemaining"`
	AvailableTotal  int                 `json:"availableTotal"`
}

type authRecoveryRuntime struct {
	mu       sync.Mutex
	snapshot authRecoverySnapshot
	cancel   context.CancelFunc
	done     chan struct{}
}

func (d *desk) authRecoveryCounts() (reauthCount int, availableCount int) {
	d.mu.Lock()
	volatileSnap := make(map[int64]sessionRow, len(d.volatile))
	for k, v := range d.volatile {
		volatileSnap[k] = v
	}
	d.mu.Unlock()

	seen := make(map[int64]bool, len(volatileSnap))
	for id, row := range volatileSnap {
		seen[id] = true
		if row.State == "reauth" {
			reauthCount++
		} else if row.State != "" && row.State != "none" {
			availableCount++
		}
	}
	rows, err := d.db.Query(`SELECT s.account_id,s.state FROM auth_sessions s JOIN items i ON i.id=s.account_id AND i.kind='account'`)
	if err != nil {
		return reauthCount, availableCount
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var state string
		if err = rows.Scan(&id, &state); err != nil {
			continue
		}
		if seen[id] {
			continue
		}
		if state == "reauth" {
			reauthCount++
		} else if state != "" && state != "none" {
			availableCount++
		}
	}
	return reauthCount, availableCount
}

func cloneAuthRecoverySnapshot(s authRecoverySnapshot, reauthCount, availableCount int) authRecoverySnapshot {
	out := s
	if out.Errors == nil {
		out.Errors = []authRecoveryError{}
	} else {
		out.Errors = append([]authRecoveryError(nil), out.Errors...)
	}
	out.ReauthRemaining = reauthCount
	out.AvailableTotal = availableCount
	return out
}

func (d *desk) authRecoverAPI(ctx context.Context, op string, q authRecoveryRequest) (any, error) {
	switch op {
	case "authRecoverStart":
		return d.startAuthRecovery(ctx, q)
	case "authRecoverStatus":
		return d.authRecoveryStatus(), nil
	case "authRecoverCancel":
		return d.cancelAuthRecovery(), nil
	}
	return nil, errors.New("不支持的授权恢复操作")
}

func (d *desk) authRecoveryStatus() authRecoverySnapshot {
	d.authRecoverMu.Lock()
	var snap authRecoverySnapshot
	if d.authRecover != nil {
		d.authRecover.mu.Lock()
		snap = d.authRecover.snapshot
		d.authRecover.mu.Unlock()
	}
	d.authRecoverMu.Unlock()
	reauthCount, availableCount := d.authRecoveryCounts()
	return cloneAuthRecoverySnapshot(snap, reauthCount, availableCount)
}

func (d *desk) cancelAuthRecovery() authRecoverySnapshot {
	d.authRecoverMu.Lock()
	rt := d.authRecover
	d.authRecoverMu.Unlock()
	if rt != nil {
		rt.mu.Lock()
		if rt.snapshot.Running {
			rt.snapshot.Cancelled = true
		}
		cancel := rt.cancel
		rt.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	return d.authRecoveryStatus()
}

func (d *desk) stopAuthRecovery(ctx context.Context) error {
	d.authRecoverMu.Lock()
	rt := d.authRecover
	d.authRecoverMu.Unlock()
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	cancel := rt.cancel
	done := rt.done
	running := rt.snapshot.Running
	rt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if !running || done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *desk) startAuthRecovery(ctx context.Context, q authRecoveryRequest) (authRecoverySnapshot, error) {
	d.tasks.mu.Lock()
	taskRunning := d.tasks.id != 0
	d.tasks.mu.Unlock()
	if taskRunning {
		return authRecoverySnapshot{}, errors.New("请先暂停或等待当前发送任务结束，再批量恢复邮箱授权")
	}

	d.authRecoverMu.Lock()
	if d.authRecover != nil {
		d.authRecover.mu.Lock()
		running := d.authRecover.snapshot.Running
		d.authRecover.mu.Unlock()
		if running {
			d.authRecoverMu.Unlock()
			return authRecoverySnapshot{}, errors.New("已有授权恢复任务正在运行中")
		}
	}
	d.authRecoverMu.Unlock()

	group := strings.TrimSpace(q.Group)
	if !validLabel(group) {
		return authRecoverySnapshot{}, errors.New("分组名称无效")
	}
	concurrency := q.Concurrency
	if concurrency <= 0 {
		concurrency = defaultAuthRecoveryConcurrency
	}
	if concurrency > maxAuthRecoveryConcurrency {
		concurrency = maxAuthRecoveryConcurrency
	}

	entries, err := d.loadAccountSessionsFiltered(ctx, group, nil)
	if err != nil {
		return authRecoverySnapshot{}, err
	}

	candidates := make([]accountSessionEntry, 0, len(entries))
	skipped := 0
	for _, entry := range entries {
		if entry.Err != nil || entry.Row == nil {
			continue
		}
		if !q.IncludeAll && entry.Row.State != "reauth" {
			continue
		}
		if !renewableAuthorization(entry.Row) {
			skipped++
			continue
		}
		candidates = append(candidates, entry)
	}

	now := timestamp()
	if len(candidates) == 0 {
		reauthCount, availableCount := d.authRecoveryCounts()
		snap := authRecoverySnapshot{
			Running:     false,
			Total:       0,
			Skipped:     skipped,
			Completed:   0,
			Concurrency: concurrency,
			StartedAt:   now,
			FinishedAt:  now,
			Errors:      []authRecoveryError{},
		}
		d.authRecoverMu.Lock()
		d.authRecover = &authRecoveryRuntime{snapshot: snap}
		d.authRecoverMu.Unlock()
		return cloneAuthRecoverySnapshot(snap, reauthCount, availableCount), nil
	}

	parentCtx := context.Background()
	if d.stopping != nil {
		parentCtx = d.stopping
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	rt := &authRecoveryRuntime{
		snapshot: authRecoverySnapshot{
			Running:     true,
			Total:       len(candidates),
			Skipped:     skipped,
			Concurrency: concurrency,
			StartedAt:   now,
			Errors:      []authRecoveryError{},
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}

	d.authRecoverMu.Lock()
	if d.authRecover != nil {
		d.authRecover.mu.Lock()
		already := d.authRecover.snapshot.Running
		d.authRecover.mu.Unlock()
		if already {
			d.authRecoverMu.Unlock()
			cancel()
			return authRecoverySnapshot{}, errors.New("已有授权恢复任务正在运行中")
		}
	}
	d.authRecover = rt
	d.authRecoverMu.Unlock()

	go d.runAuthRecovery(runCtx, rt, candidates, concurrency)

	reauthCount, availableCount := d.authRecoveryCounts()
	rt.mu.Lock()
	snap := cloneAuthRecoverySnapshot(rt.snapshot, reauthCount, availableCount)
	rt.mu.Unlock()
	return snap, nil
}

func (d *desk) runAuthRecovery(ctx context.Context, rt *authRecoveryRuntime, candidates []accountSessionEntry, concurrency int) {
	defer func() {
		rt.mu.Lock()
		rt.snapshot.Running = false
		rt.snapshot.FinishedAt = timestamp()
		if ctx.Err() != nil {
			rt.snapshot.Cancelled = true
		}
		rt.cancel = nil
		done := rt.done
		rt.mu.Unlock()
		if done != nil {
			close(done)
		}
	}()

	workerCount := min(max(1, concurrency), len(candidates))
	jobs := make(chan accountSessionEntry, len(candidates))
	for _, c := range candidates {
		jobs <- c
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range jobs {
				if ctx.Err() != nil {
					return
				}
				fresh, err := d.renewAuthorizationWith(ctx, entry.Account, *entry.Row, entry.Persist, true, true)
				if ctx.Err() != nil && errors.Is(err, context.Canceled) {
					return
				}
				rt.mu.Lock()
				rt.snapshot.Completed++
				if err == nil && fresh != nil {
					rt.snapshot.Recovered++
					d.sendCredCache.evict(entry.Account.ID)
					d.clearInboxTokensFor(entry.Account.ID)
				} else {
					perm := permanentAuthorization(err)
					if perm {
						rt.snapshot.PermanentFailed++
					} else {
						rt.snapshot.TransientFailed++
					}
					if len(rt.snapshot.Errors) < maxAuthRecoveryErrors {
						updated := entry.Account.Updated
						if fresh != nil && fresh.AccountUpdated != "" {
							updated = fresh.AccountUpdated
						}
						reason := "授权恢复失败"
						if err != nil {
							reason = err.Error()
						}
						rt.snapshot.Errors = append(rt.snapshot.Errors, authRecoveryError{
							ID:        entry.Account.ID,
							Sender:    entry.Account.Sender,
							Updated:   updated,
							Reason:    reason,
							Permanent: perm,
						})
					}
				}
				rt.mu.Unlock()
			}
		}()
	}
	wg.Wait()
	// Ensure any stale send cache entries are dropped after bulk recovery.
	_ = time.Now()
}
