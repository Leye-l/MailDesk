package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

// The source is replaceable only by local tests. No clock/PRNG fallback is used
// if the operating system randomness provider fails.
var taskProbeRandom io.Reader = rand.Reader

func initTaskProbeEmails(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS task_probe_emails(
 task_id INTEGER PRIMARY KEY REFERENCES mail_tasks(id) ON DELETE CASCADE,
 email TEXT NOT NULL,
 position INTEGER NOT NULL CHECK(position>=1));`)
	return err
}

func validateProbeEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if email == "" {
		return "", nil
	}
	if !address(email) || !draftAddress(email) || strings.Contains(email, "{{") || strings.Contains(email, "}}") {
		return "", errors.New("检测邮箱格式不正确，请填写一个有效的单个邮箱地址")
	}
	return email, nil
}

// insertTaskProbeEmail places probeEmail at a uniformly random index in
// [0, len(filtered)]. If probeEmail already exists in emails (case-insensitive),
// it is deduplicated before random placement so task_recipients UNIQUE(task_id, email)
// is preserved while still placing the probe email at a random sending position.
func insertTaskProbeEmail(emails []string, probeEmail string) ([]string, int, error) {
	if probeEmail == "" {
		return emails, 0, nil
	}
	filtered := make([]string, 0, len(emails))
	for _, existing := range emails {
		if !strings.EqualFold(existing, probeEmail) {
			filtered = append(filtered, existing)
		}
	}
	if len(filtered)+1 > maxTaskRecipients {
		return nil, 0, fmt.Errorf("加入检测邮箱后总收件人超过%d位，请将目标数量上限调至%d或缩小范围", maxTaskRecipients, maxTaskRecipients-1)
	}
	n, err := rand.Int(taskProbeRandom, big.NewInt(int64(len(filtered)+1)))
	if err != nil {
		return nil, 0, errors.New("检测邮箱随机位置生成失败，任务未创建；请稍后重试")
	}
	pos := int(n.Int64())
	merged := make([]string, 0, len(filtered)+1)
	merged = append(merged, filtered[:pos]...)
	merged = append(merged, probeEmail)
	merged = append(merged, filtered[pos:]...)
	return merged, pos + 1, nil
}

func writeTaskProbeEmail(ctx context.Context, tx *sql.Tx, taskID int64, email string, position int) error {
	if email == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO task_probe_emails(task_id,email,position) VALUES(?,?,?)", taskID, email, position)
	return err
}

func loadTaskProbeEmail(db storeReader, s *taskSummary) error {
	err := db.QueryRow("SELECT email,position FROM task_probe_emails WHERE task_id=?", s.ID).Scan(&s.ProbeEmail, &s.ProbePosition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
