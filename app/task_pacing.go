package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"math/big"
	"sync"
	"time"
)

const maxTaskDelayMs = 60000

// Replaceable only by local tests.
var taskPacingRandom io.Reader = rand.Reader

func initTaskPacing(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_pacing(
 task_id INTEGER PRIMARY KEY REFERENCES mail_tasks(id) ON DELETE CASCADE,
 delay_min_ms INTEGER NOT NULL CHECK(delay_min_ms>=0),
 delay_max_ms INTEGER NOT NULL CHECK(delay_max_ms>=delay_min_ms));`)
	return err
}

func validateTaskPacing(minMs, maxMs int) error {
	if minMs < 0 || maxMs < 0 || minMs > maxTaskDelayMs || maxMs > maxTaskDelayMs {
		return errors.New("发送间隔应在 0–60 秒之间")
	}
	if maxMs < minMs {
		return errors.New("最大发送间隔不能小于最小发送间隔")
	}
	return nil
}

func writeTaskPacing(ctx context.Context, tx *sql.Tx, taskID int64, minMs, maxMs int) error {
	if minMs == 0 && maxMs == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO task_pacing(task_id,delay_min_ms,delay_max_ms) VALUES(?,?,?)", taskID, minMs, maxMs)
	return err
}

func loadTaskPacing(db storeReader, s *taskSummary) error {
	err := db.QueryRow("SELECT delay_min_ms,delay_max_ms FROM task_pacing WHERE task_id=?", s.ID).Scan(&s.DelayMinMs, &s.DelayMaxMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func nextTaskDelay(minMs, maxMs int) time.Duration {
	if maxMs <= 0 {
		return 0
	}
	if maxMs <= minMs {
		return time.Duration(minMs) * time.Millisecond
	}
	span := int64(maxMs - minMs + 1)
	n, err := rand.Int(taskPacingRandom, big.NewInt(span))
	if err != nil {
		return time.Duration(minMs) * time.Millisecond
	}
	return time.Duration(minMs+int(n.Int64())) * time.Millisecond
}

func hasPendingTaskRecipient(db storeReader, taskID int64) bool {
	var one int
	return db.QueryRow("SELECT 1 FROM task_recipients WHERE task_id=? AND state='pending' LIMIT 1", taskID).Scan(&one) == nil
}

// taskPacer serializes dispatch cadence across all workers of a task so that
// multi-worker runs do not create bursts when slow pacing is enabled.
type taskPacer struct {
	minMs    int
	maxMs    int
	mu       sync.Mutex
	started  bool
	nextSlot time.Time
	closed   bool
	done     chan struct{}
}

func newTaskPacer(minMs, maxMs int) *taskPacer {
	if maxMs <= 0 {
		return nil
	}
	return &taskPacer{
		minMs: minMs,
		maxMs: maxMs,
		done:  make(chan struct{}),
	}
}

func (p *taskPacer) wait(ctx context.Context) bool {
	if p == nil {
		return ctx.Err() == nil
	}
	p.mu.Lock()
	if p.closed || ctx.Err() != nil {
		p.mu.Unlock()
		return false
	}
	now := time.Now()
	if !p.started {
		p.started = true
		p.nextSlot = now.Add(nextTaskDelay(p.minMs, p.maxMs))
		p.mu.Unlock()
		return true
	}
	slot := p.nextSlot
	if slot.Before(now) {
		slot = now
	}
	p.nextSlot = slot.Add(nextTaskDelay(p.minMs, p.maxMs))
	waitFor := slot.Sub(now)
	done := p.done
	p.mu.Unlock()

	if waitFor <= 0 {
		select {
		case <-ctx.Done():
			return false
		case <-done:
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(waitFor)
	defer timer.Stop()
	select {
	case <-timer.C:
		select {
		case <-done:
			return false
		default:
			return ctx.Err() == nil
		}
	case <-ctx.Done():
		return false
	case <-done:
		return false
	}
}

func (p *taskPacer) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.done)
	}
	p.mu.Unlock()
}
