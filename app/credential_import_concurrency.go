package main

import (
	"context"
	"errors"
	"strings"
	"sync"
)

const credentialBatchConcurrency = 4
const credentialWorkerConcurrency = 4

// A run ID groups requests, not accounts or credentials. It stays in memory
// while requests are active and is never included in a receipt or persisted.
// General login/send/maintenance admission continues to use beginAuth.
type credentialImportLease struct {
	options credentialImportOptions
	tenant  string
	active  int
}

func (d *desk) beginCredentialImport(options credentialImportOptions, tenant string) error {
	options.RunID = strings.ToLower(options.RunID)
	if options.RunID != "" && !clientID.MatchString(options.RunID) {
		return errors.New("导入运行标识格式不正确，请重新开始导入")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("程序正在退出")
	}
	lease := &d.credentialImport
	if lease.active > 0 {
		if options.RunID == "" || lease.options != options || lease.tenant != tenant || !d.busy || d.pending != nil {
			return errors.New("另一个导入或登录流程正在运行，请等待完成后重试")
		}
		if lease.active >= credentialBatchConcurrency {
			return errors.New("同时导入批次不能超过 4 个，请等待在途批次完成")
		}
		lease.active++
		return nil
	}
	if d.inUseLocked() {
		return errors.New("请先在原窗口完成或取消登录与发送，确认将在两分钟后失效")
	}
	d.busy = true
	*lease = credentialImportLease{options: options, tenant: tenant, active: 1}
	return nil
}

func (d *desk) endCredentialImport() {
	d.mu.Lock()
	defer d.mu.Unlock()
	lease := &d.credentialImport
	lease.active--
	if lease.active == 0 {
		*lease = credentialImportLease{}
		d.busy = false
	}
}

// Dispatch only a fixed population of workers. The return value is the first
// never-dispatched index, so callers can explicitly report canceled rows rather
// than treating zero-value results as successes. All started work is drained.
func runCredentialWorkers(ctx context.Context, count int, process func(int)) int {
	work := make(chan int)
	var workers sync.WaitGroup
	for range min(credentialWorkerConcurrency, count) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for idx := range work {
				process(idx)
			}
		}()
	}
	queued := 0
dispatch:
	for queued < count {
		if ctx.Err() != nil {
			break
		}
		select {
		case work <- queued:
			queued++
		case <-ctx.Done():
			break dispatch
		}
	}
	close(work)
	workers.Wait()
	return queued
}
