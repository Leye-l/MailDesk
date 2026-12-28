package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
)

const maxTaskConcurrency = 100

// sharedHTTPTransport provides a high-throughput pooled HTTP/1.1 + HTTP/2
// transport shared across concurrent sending (up to 100 workers), multi-account
// inbox sync (up to 64 workers), token refreshes, and external API requests.
func sharedHTTPTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   12 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          512,
		MaxIdleConnsPerHost:   128,
		MaxConnsPerHost:       256,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   12 * time.Second,
		ResponseHeaderTimeout: 25 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// keyedFlight deduplicates concurrent in-flight work for the same key (e.g.
// refreshing the same account's OAuth token or syncing the same mailbox folder).
// Individual callers can cancel via their own ctx without aborting the shared
// leader call while other waiters remain active.
type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

type keyedFlight[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

func (g *keyedFlight[T]) Do(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[string]*flightCall[T]{}
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done:
			return c.val, c.err
		case <-ctx.Done():
			return zero, ctx.Err()
		}
	}
	c := &flightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	go func() {
		// Detach from any single caller's cancellation while preserving timeout safety.
		leaderCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		c.val, c.err = fn(leaderCtx)
		close(c.done)
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
	}()

	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// hostLimiter enforces per-mail-host socket concurrency caps so high global
// concurrency (e.g. 64 workers across mixed Outlook + 163 + QQ accounts) runs
// Outlook at full speed while automatically pacing rate-sensitive IMAP/SMTP
// providers (163/126/QQ) to avoid IP bans.
type hostLimiter struct {
	mu   sync.Mutex
	sems map[string]chan struct{}
}

func hostConcurrencyLimit(host string) int {
	h := strings.ToLower(strings.TrimSpace(host))
	switch {
	case strings.HasSuffix(h, ".163.com") || strings.HasSuffix(h, ".126.com"):
		return 8
	case strings.HasSuffix(h, ".qq.com"):
		return 10
	case strings.HasSuffix(h, ".gmail.com"):
		return 16
	default:
		return 64
	}
}

func (l *hostLimiter) Acquire(ctx context.Context, host string) (func(), error) {
	key := strings.ToLower(strings.TrimSpace(host))
	if key == "" {
		return func() {}, nil
	}
	l.mu.Lock()
	if l.sems == nil {
		l.sems = map[string]chan struct{}{}
	}
	sem, ok := l.sems[key]
	if !ok {
		sem = make(chan struct{}, hostConcurrencyLimit(key))
		l.sems[key] = sem
	}
	l.mu.Unlock()

	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() { <-sem })
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// keyedMutex serializes concurrent external API /v1/send calls targeting the
// exact same sender account while allowing distinct sender accounts to send
// fully in parallel.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[int64]*refLock
}

type refLock struct {
	mu   sync.Mutex
	refs int
}

func (k *keyedMutex) Lock(id int64) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[int64]*refLock{}
	}
	entry, ok := k.locks[id]
	if !ok {
		entry = &refLock{}
		k.locks[id] = entry
	}
	entry.refs++
	k.mu.Unlock()

	entry.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			entry.mu.Unlock()
			k.mu.Lock()
			entry.refs--
			if entry.refs == 0 {
				delete(k.locks, id)
			}
			k.mu.Unlock()
		})
	}
}

type accountSessionEntry struct {
	Account item
	Row     *sessionRow
	Persist bool
	Err     error
}

// loadAllAccountSessions replaces N+1 SQL queries and serial DPAPI decryption
// with a single LEFT JOIN read followed by bounded parallel decryption.
func (d *desk) loadAllAccountSessions(ctx context.Context) ([]accountSessionEntry, error) {
	return d.loadAccountSessionsFiltered(ctx, "", nil)
}

// loadAccountSessionsFiltered pushes optional group and account-ID filters into
// SQL before parallel DPAPI decryption so targeted operations over 10,000+
// accounts only decrypt the needed subset.
func (d *desk) loadAccountSessionsFiltered(ctx context.Context, group string, accountIDs []int64) ([]accountSessionEntry, error) {
	type rawRecord struct {
		account item
		client  sql.NullString
		tenant  sql.NullString
		mode    sql.NullString
		state   sql.NullString
		updated sql.NullString
		blob    []byte
	}
	where := " WHERE i.kind='account'"
	args := []any{}
	if group != "" {
		where += " AND i.label=?"
		args = append(args, group)
	}
	if len(accountIDs) > 0 && len(accountIDs) <= 500 {
		holders := make([]string, 0, len(accountIDs))
		for _, id := range accountIDs {
			if id > 0 {
				holders = append(holders, "?")
				args = append(args, id)
			}
		}
		if len(holders) > 0 {
			where += " AND i.id IN (" + strings.Join(holders, ",") + ")"
		}
	}
	rows, err := d.db.QueryContext(ctx, `SELECT i.id,i.sender,i.updated,i.label,
 s.client,s.tenant,s.mode,s.state,s.updated,s.payload
 FROM items i LEFT JOIN auth_sessions s ON s.account_id=i.id`+where+` ORDER BY i.id`, args...)
	if err != nil {
		return nil, err
	}
	filterSet := map[int64]bool{}
	if len(accountIDs) > 500 {
		for _, id := range accountIDs {
			if id > 0 {
				filterSet[id] = true
			}
		}
	}
	records := []rawRecord{}
	for rows.Next() {
		var r rawRecord
		r.account.Kind = "account"
		if err = rows.Scan(&r.account.ID, &r.account.Sender, &r.account.Updated, &r.account.Label,
			&r.client, &r.tenant, &r.mode, &r.state, &r.updated, &r.blob); err != nil {
			rows.Close()
			return nil, err
		}
		if len(filterSet) > 0 && !filterSet[r.account.ID] {
			continue
		}
		records = append(records, r)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	volatileSnap := make(map[int64]sessionRow, len(d.volatile))
	for k, v := range d.volatile {
		volatileSnap[k] = v
	}
	d.mu.Unlock()

	out := make([]accountSessionEntry, len(records))
	if len(records) == 0 {
		return out, nil
	}
	workerCount := min(max(2, runtime.NumCPU()), 12)
	if len(records) < workerCount {
		workerCount = max(1, len(records))
	}

	jobs := make(chan int, len(records))
	for i := range records {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					out[idx] = accountSessionEntry{Account: records[idx].account, Err: ctx.Err()}
					continue
				}
				r := records[idx]
				entry := accountSessionEntry{Account: r.account}
				if v, ok := volatileSnap[r.account.ID]; ok && strings.EqualFold(v.Sender, r.account.Sender) {
					copyRow := v
					entry.Row = &copyRow
					entry.Persist = false
					out[idx] = entry
					continue
				}
				if !r.client.Valid || len(r.blob) == 0 {
					out[idx] = entry
					continue
				}
				plain, decErr := winProtect(r.blob, loginEntropy(r.account.ID, r.client.String, r.tenant.String, r.account.Sender), true)
				if decErr != nil {
					entry.Err = errors.New("本机授权读取失败，请清除本机登录后重新授权")
					out[idx] = entry
					continue
				}
				row := sessionRow{
					Client:  r.client.String,
					Tenant:  r.tenant.String,
					Sender:  r.account.Sender,
					Mode:    r.mode.String,
					State:   r.state.String,
					Updated: r.updated.String,
				}
				unmarshalErr := json.Unmarshal(plain, &row.Content)
				clear(plain)
				if unmarshalErr != nil {
					entry.Err = errors.New("本机授权格式异常，请清除后重新授权")
					out[idx] = entry
					continue
				}
				entry.Row = &row
				entry.Persist = true
				out[idx] = entry
			}
		}()
	}
	wg.Wait()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type cachedTaskApproval struct {
	transport string
	token     string
	expires   time.Time
	smtp      *smtpConfig
}

// taskCredentialCache avoids repeating SQLite lookups and Windows DPAPI calls
// on every individual email during multi-worker task runs and concurrent /v1/send.
type taskCredentialCache struct {
	mu      sync.RWMutex
	entries map[int64]cachedTaskApproval
}

func newTaskCredentialCache() *taskCredentialCache {
	return &taskCredentialCache{entries: map[int64]cachedTaskApproval{}}
}

func (c *taskCredentialCache) get(accountID int64) (*approval, bool) {
	c.mu.RLock()
	entry, ok := c.entries[accountID]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if entry.smtp != nil {
		cfg := *entry.smtp
		return &approval{accountID: accountID, transport: "smtp", smtp: &cfg}, true
	}
	if entry.token != "" && entry.expires.After(time.Now().Add(45*time.Second)) {
		return &approval{accountID: accountID, transport: entry.transport, token: entry.token}, true
	}
	return nil, false
}

func (c *taskCredentialCache) put(accountID int64, p *approval, expires time.Time) {
	if p == nil {
		return
	}
	entry := cachedTaskApproval{transport: p.transport, token: p.token, expires: expires}
	if p.smtp != nil {
		cfg := *p.smtp
		entry.smtp = &cfg
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[int64]cachedTaskApproval{}
	}
	// Bound memory growth on long-running processes with thousands of accounts.
	if len(c.entries) > 2048 {
		now := time.Now()
		for k, e := range c.entries {
			if e.smtp == nil && !e.expires.After(now.Add(45*time.Second)) {
				e.token = ""
				delete(c.entries, k)
			}
		}
	}
	c.entries[accountID] = entry
	c.mu.Unlock()
}

// prewarmFromEntries seeds the task cache directly from startTask's already
// parallel-decrypted account snapshot, eliminating cold-start SQL/DPAPI bursts.
func (c *taskCredentialCache) prewarmFromEntries(senders []taskSender, byID map[int64]accountSessionEntry) {
	now := time.Now()
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[int64]cachedTaskApproval{}
	}
	for _, sender := range senders {
		entry, ok := byID[sender.ID]
		if !ok || entry.Row == nil || entry.Row.State == "reauth" {
			continue
		}
		row := entry.Row
		if row.Mode == "smtp" && row.Content.SMTP != nil {
			if q, err := validateSMTP(*row.Content.SMTP); err == nil && strings.EqualFold(q.Sender, sender.Sender) {
				cfg := q
				c.entries[sender.ID] = cachedTaskApproval{transport: "smtp", smtp: &cfg}
			}
		} else if row.Content.External != nil {
			s := row.Content.External
			if s.Token != "" && s.Expires.After(now.Add(45*time.Second)) && strings.EqualFold(s.Sender, sender.Sender) {
				tr := "graph"
				if s.Transport == "outlook" {
					tr = "outlook"
				}
				c.entries[sender.ID] = cachedTaskApproval{transport: tr, token: s.Token, expires: s.Expires}
			}
		}
	}
	c.mu.Unlock()
}

func (c *taskCredentialCache) evict(accountID int64) {
	c.mu.Lock()
	if e, ok := c.entries[accountID]; ok {
		if e.smtp != nil {
			e.smtp.Password = ""
		}
		e.token = ""
		delete(c.entries, accountID)
	}
	c.mu.Unlock()
}

func (c *taskCredentialCache) clearAll() {
	c.mu.Lock()
	for k, e := range c.entries {
		if e.smtp != nil {
			e.smtp.Password = ""
		}
		e.token = ""
		delete(c.entries, k)
	}
	c.mu.Unlock()
}
