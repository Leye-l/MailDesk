package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

func taskFixture(t *testing.T, senders, customers int) (*desk, taskRequest) {
	t.Helper()
	d := testDesk(t)
	if err := initTasks(d.db); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`CREATE TABLE IF NOT EXISTS customers(id INTEGER PRIMARY KEY,email TEXT COLLATE NOCASE NOT NULL UNIQUE,name TEXT NOT NULL DEFAULT '',group_name TEXT NOT NULL DEFAULT '',updated TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	q := taskRequest{Name: "Synthetic queue", Goal: customers, Concurrency: min(2, senders), AllCustomers: true, CustomerGroup: "test"}
	for n := range senders {
		sender := fmt.Sprintf("task-sender-%d@example.org", n)
		if _, err := addAddresses(d.db, action{Text: sender}); err != nil {
			t.Fatal(err)
		}
		id, err := accountKey(d.db, sender)
		if err != nil {
			t.Fatal(err)
		}
		cfg := smtpConfig{Provider: "custom", Sender: sender, Username: sender, Host: "smtp.example.org", Port: 465, Security: "tls", Password: "synthetic-never-real-password"}
		if err = d.storeLogin(t.Context(), id, sender, smtpRegistration, smtpRegistration, "smtp", savedLogin{SMTP: &cfg}, false); err != nil {
			t.Fatal(err)
		}
		q.SenderIDs = append(q.SenderIDs, id)
	}
	for n := range customers {
		if _, err := d.db.Exec("INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)", fmt.Sprintf("task-recipient-%d@example.org", n), "Customer", "test", timestamp()); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := save(d.db, item{Kind: "template", Label: "Synthetic task template", Subject: "Synthetic task subject", Body: "Synthetic workflow test body.", Format: "Text"})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := saved.(item)
	q.TemplateID, q.TemplateUpdated = tmpl.ID, tmpl.Updated
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := d.stopTasks(ctx); err != nil {
			t.Error(err)
		}
	})
	return d, q
}

func createTestTask(t *testing.T, d *desk, q taskRequest) taskSummary {
	t.Helper()
	raw, err := d.createTask(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return raw.(taskSummary)
}
func startTestTask(t *testing.T, d *desk, s taskSummary, resume bool) taskSummary {
	t.Helper()
	raw, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, resume)
	if err != nil {
		t.Fatal(err)
	}
	return raw.(taskSummary)
}
func waitTask(t *testing.T, d *desk, id int64, state string) taskSummary {
	t.Helper()
	until := time.Now().Add(7 * time.Second)
	for time.Now().Before(until) {
		s, err := d.taskSummary(id)
		if err != nil {
			t.Fatal(err)
		}
		if s.State == state {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
	s, _ := d.taskSummary(id)
	t.Fatalf("wait %s: %+v", state, s)
	return s
}

func TestTaskSnapshotGoalIdempotencyAndProtection(t *testing.T) {
	d, q := taskFixture(t, 2, 8)
	q.Goal = 3
	q.CreateKey = "11111111-1111-4111-8111-111111111111"
	s := createTestTask(t, d, q)
	if s.Total != 3 || s.Goal != 3 || s.Pending != 3 || s.State != "draft" {
		t.Fatalf("invalid snapshot %+v", s)
	}
	again := createTestTask(t, d, q)
	if again.ID != s.ID {
		t.Fatal("create replay duplicated task")
	}
	q.Name = "changed"
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("changed creation replay accepted")
	}
	var sealed []byte
	if err := d.db.QueryRow("SELECT body FROM mail_tasks WHERE id=?", s.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "Synthetic workflow") {
		t.Fatal("plaintext body persisted")
	}
	if _, err := d.db.Exec("DELETE FROM customers"); err != nil {
		t.Fatal(err)
	}
	detail, err := d.taskDetail(taskRequest{ID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if detail.(map[string]any)["body"] != "Synthetic workflow test body." {
		t.Fatal("body snapshot lost")
	}
	b, _ := json.Marshal(detail)
	if strings.Contains(string(b), "synthetic-never-real-password") {
		t.Fatal("secret exposed")
	}
	if _, err = d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated}, false); err == nil {
		t.Fatal("started without explicit confirmation")
	}
	d, q = taskFixture(t, 1, 4)
	q.Goal = 0
	s = createTestTask(t, d, q)
	if s.Goal != 4 || s.Total != 4 {
		t.Fatal("zero goal did not snapshot all", s)
	}
}

func TestTaskConcurrencyPerSenderAndAtomicLogs(t *testing.T) {
	d, q := taskFixture(t, 3, 12)
	q.Goal = 10
	q.Concurrency = 2
	var current, peak atomic.Int32
	var mu sync.Mutex
	active := map[string]int{}
	seen := map[string]bool{}
	d.smtpExchange = func(ctx context.Context, cfg smtpConfig, i *item, files []attachment) error {
		if i == nil {
			t.Error("unexpected SMTP check")
			return nil
		}
		n := current.Add(1)
		for {
			old := peak.Load()
			if old >= n || peak.CompareAndSwap(old, n) {
				break
			}
		}
		mu.Lock()
		active[cfg.Sender]++
		if active[cfg.Sender] != 1 {
			t.Error("parallel same sender")
		}
		if seen[i.Recipient] {
			t.Error("duplicate recipient")
		}
		seen[i.Recipient] = true
		mu.Unlock()
		var count int
		if err := d.db.QueryRow("SELECT count(*) FROM task_recipients WHERE email=? AND state='sending' AND log_id IS NOT NULL", i.Recipient).Scan(&count); err != nil || count != 1 {
			t.Error("network before reservation", err, count)
		}
		time.Sleep(12 * time.Millisecond)
		mu.Lock()
		active[cfg.Sender]--
		mu.Unlock()
		current.Add(-1)
		return nil
	}
	s := createTestTask(t, d, q)
	startTestTask(t, d, s, false)
	s = waitTask(t, d, s.ID, "completed")
	if s.Accepted != 10 || s.Pending != 0 || s.Total != 10 || peak.Load() != 2 {
		t.Fatal("bad concurrency/result", s, peak.Load())
	}
	var logs int
	if err := d.db.QueryRow("SELECT count(*) FROM delivery_results r JOIN delivery_channels c ON c.log_id=r.log_id WHERE r.state='accepted' AND c.channel='smtp'").Scan(&logs); err != nil || logs != 10 {
		t.Fatal("missing atomic logs", err, logs)
	}
}

func TestTaskPauseResumeCancelAndBusy(t *testing.T) {
	for _, cancelTask := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelTask), func(t *testing.T) {
			d, q := taskFixture(t, 2, 10)
			entered := make(chan struct{}, 2)
			release := make(chan struct{})
			var calls atomic.Int32
			d.smtpExchange = func(ctx context.Context, cfg smtpConfig, i *item, files []attachment) error {
				calls.Add(1)
				entered <- struct{}{}
				<-release
				return nil
			}
			s := createTestTask(t, d, q)
			s = startTestTask(t, d, s, false)
			<-entered
			<-entered
			if err := d.beginAuth(); err == nil {
				d.endAuth()
				t.Fatal("manual auth ran while task active")
			}
			target, final := "paused", "paused"
			if cancelTask {
				target, final = "cancelled", "cancelled"
			}
			if _, err := d.controlTask(taskRequest{ID: s.ID, Updated: s.Updated}, target); err != nil {
				t.Fatal(err)
			}
			close(release)
			s = waitTask(t, d, s.ID, final)
			if calls.Load() != 2 || s.Accepted != 2 || s.Pending != 8 {
				t.Fatal("claimed after stop", calls.Load(), s)
			}
			if !cancelTask {
				d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
				startTestTask(t, d, s, true)
				s = waitTask(t, d, s.ID, "completed")
				if s.Accepted != 10 || calls.Load() != 10 {
					t.Fatal("resume repeated attempted mail", s, calls.Load())
				}
			} else if _, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, true); err == nil {
				t.Fatal("resumed cancelled task")
			}
		})
	}
}

func TestTaskFailureNeverRetriesOrFailsOver(t *testing.T) {
	for _, failure := range []string{"throttled", "unauthorized", "unknown", "rejected"} {
		t.Run(failure, func(t *testing.T) {
			// Single-sender task pauses on provider throttle/unauthorized when no other sender remains,
			// and never retries or leaks raw remote errors for the attempted recipient.
			d, q := taskFixture(t, 1, 5)
			q.Concurrency = 1
			var calls atomic.Int32
			d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error {
				if calls.Add(1) == 1 {
					return &deliveryError{failure, "synthetic failure with secret-must-not-be-logged"}
				}
				return nil
			}
			s := createTestTask(t, d, q)
			startTestTask(t, d, s, false)
			if failure == "throttled" || failure == "unauthorized" {
				s = waitTask(t, d, s.ID, "paused")
				if calls.Load() != 1 || s.Pending != 4 {
					t.Fatal("auto-failover after provider rejection", calls.Load(), s)
				}
				if failure == "unauthorized" {
					// Unauthorized single sender is marked reauth until reconnected.
					if _, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, true); err == nil {
						t.Fatal("expected reauth sender to block blind resume when 0 healthy senders remain")
					}
					_, _ = d.db.Exec("UPDATE auth_sessions SET state='active'")
					d.mu.Lock()
					if row, ok := d.volatile[s.Senders[0].ID]; ok {
						row.State = "active"
						d.volatile[s.Senders[0].ID] = row
					}
					d.mu.Unlock()
				}
				startTestTask(t, d, s, true)
			}
			s = waitTask(t, d, s.ID, "completed")
			if s.Accepted != 4 || calls.Load() != 5 {
				t.Fatal("failed recipient retried", s, calls.Load())
			}
			detail, err := d.taskDetail(taskRequest{ID: s.ID})
			if err != nil {
				t.Fatal(err)
			}
			b, _ := json.Marshal(detail)
			if strings.Contains(string(b), "secret-must-not-be-logged") {
				t.Fatal("raw remote error exposed")
			}
			if _, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, true); err == nil {
				t.Fatal("completed task resumed")
			}
		})
	}
}

func TestTaskMultiSenderPoolFaultToleranceRetiresBadSendersWithoutStalling(t *testing.T) {
	d, q := taskFixture(t, 3, 12)
	q.Concurrency = 3
	s := createTestTask(t, d, q)
	badAuthSender := s.Senders[0].Sender
	throttledSender := s.Senders[1].Sender
	healthySender := s.Senders[2].Sender

	var calls atomic.Int32
	var badAuthCalls, throttledCalls, healthyCalls atomic.Int32
	d.smtpExchange = func(_ context.Context, cfg smtpConfig, _ *item, _ []attachment) error {
		calls.Add(1)
		switch {
		case strings.EqualFold(cfg.Sender, badAuthSender):
			badAuthCalls.Add(1)
			return &deliveryError{"unauthorized", "535 auth failed"}
		case strings.EqualFold(cfg.Sender, throttledSender):
			throttledCalls.Add(1)
			return &deliveryError{"throttled", "421 rate limit"}
		case strings.EqualFold(cfg.Sender, healthySender):
			healthyCalls.Add(1)
			return nil
		default:
			return nil
		}
	}

	// Must complete without pausing: badAuthSender and throttledSender are retired on first failure,
	// failed recipients are NEVER retried, and healthySender completes all remaining recipients.
	startTestTask(t, d, s, false)
	done := waitTask(t, d, s.ID, "completed")
	if calls.Load() != 12 {
		t.Fatalf("expected exactly 12 attempts without retries, got %d", calls.Load())
	}
	if badAuthCalls.Load() != 1 || throttledCalls.Load() != 1 || healthyCalls.Load() != 10 {
		t.Fatalf("expected bad senders retired after 1 error: auth=%d throttled=%d healthy=%d",
			badAuthCalls.Load(), throttledCalls.Load(), healthyCalls.Load())
	}
	if done.Accepted != 10 || done.Unauthorized != 1 || done.Throttled != 1 || done.Pending != 0 {
		t.Fatalf("unexpected final counts: %+v", done)
	}
	if !strings.Contains(done.Note, "自动剔除 2 个") {
		t.Fatalf("expected completion note to summarize retired senders, got %q", done.Note)
	}
	// Verify unauthorized sender was marked reauth via sessionInfo.
	info, err := d.sessionInfo(item{ID: s.Senders[0].ID, Sender: badAuthSender})
	if err != nil || info.State != "reauth" {
		t.Fatalf("expected bad auth sender marked reauth, got err=%v state=%q", err, info.State)
	}

	// Verify deleting one sender from a paused multi-sender task still allows resuming with remaining healthy senders.
	d2, q2 := taskFixture(t, 3, 6)
	q2.Concurrency = 2
	s2 := createTestTask(t, d2, q2)
	if _, err := d2.db.Exec("UPDATE mail_tasks SET state='paused' WHERE id=?", s2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.db.Exec("DELETE FROM items WHERE id=? AND kind='account'", s2.Senders[0].ID); err != nil {
		t.Fatal(err)
	}
	s2, _ = d2.taskSummary(s2.ID)
	d2.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { return nil }
	startTestTask(t, d2, s2, true)
	done2 := waitTask(t, d2, s2.ID, "completed")
	if done2.Accepted != 6 || !strings.Contains(done2.Note, "自动剔除 1 个") {
		t.Fatalf("expected resumed task to skip deleted sender and finish all 6: %+v", done2)
	}
}

func TestTaskCrashRecoveryUnknownNotReclaimed(t *testing.T) {
	d, q := taskFixture(t, 1, 3)
	s := createTestTask(t, d, q)
	if _, err := d.db.Exec("UPDATE mail_tasks SET state='running' WHERE id=?", s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec("UPDATE task_recipients SET state='sending' WHERE id=(SELECT min(id) FROM task_recipients WHERE task_id=?)", s.ID); err != nil {
		t.Fatal(err)
	}
	if err := recoverTasks(d.db); err != nil {
		t.Fatal(err)
	}
	s, _ = d.taskSummary(s.ID)
	if s.State != "interrupted" || s.Unknown != 1 || s.Pending != 2 {
		t.Fatal("bad recovery", s)
	}
	var calls atomic.Int32
	d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
	startTestTask(t, d, s, true)
	s = waitTask(t, d, s.ID, "completed")
	if calls.Load() != 2 || s.Unknown != 1 || s.Accepted != 2 {
		t.Fatal("crashed recipient resent", s, calls.Load())
	}
}

func TestTaskClaimSQLFailureSendsNothing(t *testing.T) {
	d, q := taskFixture(t, 1, 2)
	var calls atomic.Int32
	d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
	s := createTestTask(t, d, q)
	if _, err := d.db.Exec(`CREATE TRIGGER task_claim_fail BEFORE INSERT ON delivery_results BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	startTestTask(t, d, s, false)
	s = waitTask(t, d, s.ID, "paused")
	var logs int
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if calls.Load() != 0 || logs != 0 || s.Pending != 2 {
		t.Fatal("partial reserve or network after failure", calls.Load(), logs, s)
	}
}

func TestTaskNeverOpensInteractive(t *testing.T) {
	d, q := taskFixture(t, 1, 2)
	s := createTestTask(t, d, q)
	if _, err := d.db.Exec("DELETE FROM auth_sessions"); err != nil {
		t.Fatal(err)
	}
	d.volatile = nil
	d.auth = func(context.Context, string, string) (result public.AuthResult, err error) {
		t.Error("interactive must not run")
		return result, errors.New("unexpected interactive")
	}
	if _, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, false); err == nil {
		t.Fatal("started missing session")
	}
}

func TestTaskFinalWriteFailureStaysUnknownAcrossRecovery(t *testing.T) {
	d, q := taskFixture(t, 1, 3)
	var calls atomic.Int32
	d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
	s := createTestTask(t, d, q)
	if _, err := d.db.Exec(`CREATE TRIGGER task_result_fail BEFORE UPDATE ON delivery_results BEGIN SELECT RAISE(ABORT,'synthetic final write failure'); END;`); err != nil {
		t.Fatal(err)
	}
	startTestTask(t, d, s, false)
	s = waitTask(t, d, s.ID, "paused")
	if calls.Load() != 1 || s.Unknown != 1 || s.Pending != 2 {
		t.Fatal("final-write failure reclaims recipient", s, calls.Load())
	}
	var state string
	if err := d.db.QueryRow("SELECT state FROM delivery_results ORDER BY log_id LIMIT 1").Scan(&state); err != nil || state != "unknown" {
		t.Fatal("history falsely accepted failed commit", err, state)
	}
	if _, err := d.db.Exec("DROP TRIGGER task_result_fail"); err != nil {
		t.Fatal(err)
	}
	if err := recoverTasks(d.db); err != nil {
		t.Fatal(err)
	}
	s, _ = d.taskSummary(s.ID)
	startTestTask(t, d, s, true)
	s = waitTask(t, d, s.ID, "completed")
	if calls.Load() != 3 || s.Accepted != 2 || s.Unknown != 1 {
		t.Fatal("unknown retried after restart", s, calls.Load())
	}
}

func TestTaskPauseAndShutdownCancelPreparationNotInflight(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		t.Run(fmt.Sprint(shutdown), func(t *testing.T) {
			d, q := taskFixture(t, 1, 3)
			sender := fmt.Sprintf("task-sender-%d@example.org", 0)
			id, err := accountKey(d.db, sender)
			if err != nil {
				t.Fatal(err)
			}
			if err = d.storeLogin(t.Context(), id, sender, managedClient, "common", "msal", savedLogin{SDK: []byte("synthetic-cached-session"), Expires: time.Now().Add(time.Hour)}, false); err != nil {
				t.Fatal(err)
			}
			entered := make(chan struct{})
			var calls atomic.Int32
			d.sessionLogin = func(ctx context.Context, app, tenant, sender string, cache []byte, force bool) (public.AuthResult, []byte, error) {
				if force {
					t.Error("interactive session flag used")
				}
				close(entered)
				<-ctx.Done()
				return public.AuthResult{}, nil, ctx.Err()
			}
			d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
			s := createTestTask(t, d, q)
			s = startTestTask(t, d, s, false)
			<-entered
			start := time.Now()
			if shutdown {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if err = d.stopTasks(ctx); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err = d.controlTask(taskRequest{ID: s.ID, Updated: s.Updated}, "paused"); err != nil {
					t.Fatal(err)
				}
			}
			s = waitTask(t, d, s.ID, "paused")
			if time.Since(start) > time.Second || s.Pending != 3 || s.Sending != 0 || calls.Load() != 0 {
				t.Fatal("preparation did not cancel promptly", s, calls.Load())
			}
		})
	}
}

func TestTaskCorruptSnapshotFailsClosedAndReleasesBusy(t *testing.T) {
	for _, name := range []string{"empty-senders", "null-senders", "zero-concurrency", "too-many-workers", "workers-over-senders", "duplicate-sender-id", "duplicate-address", "invalid-sender-address", "invalid-sender-id", "too-many-recipients", "zero-goal"} {
		t.Run(name, func(t *testing.T) {
			d, q := taskFixture(t, 2, 3)
			s := createTestTask(t, d, q)
			var calls atomic.Int32
			d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error { calls.Add(1); return nil }
			field := "senders"
			var value any
			senders := append([]taskSender{}, s.Senders...)
			switch name {
			case "empty-senders":
				value = "[]"
			case "null-senders":
				value = "null"
			case "zero-concurrency":
				field, value = "concurrency", 0
			case "too-many-workers":
				field, value = "concurrency", maxTaskConcurrency+1
			case "workers-over-senders":
				field, value = "concurrency", 3
			case "duplicate-sender-id":
				senders[1].ID = senders[0].ID
			case "duplicate-address":
				senders[1].Sender = strings.ToUpper(senders[0].Sender)
			case "invalid-sender-address":
				senders[1].Sender = "not-an-address"
			case "invalid-sender-id":
				senders[1].ID = 0
			case "too-many-recipients":
				field, value = "total", maxTaskRecipients+1
			case "zero-goal":
				field, value = "goal", 0
			}
			if value == nil {
				raw, err := json.Marshal(senders)
				if err != nil {
					t.Fatal(err)
				}
				value = string(raw)
			}
			// Field names are fixed by this test's switch, never supplied by a client.
			if _, err := d.db.Exec("UPDATE mail_tasks SET "+field+"=? WHERE id=?", value, s.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := d.startTask(t.Context(), taskRequest{ID: s.ID, Updated: s.Updated, Confirm: true}, false); err == nil {
				t.Fatal("corrupt snapshot started")
			}
			d.mu.Lock()
			busy := d.busy
			d.mu.Unlock()
			d.tasks.mu.Lock()
			runtimeID, done := d.tasks.id, d.tasks.done
			d.tasks.mu.Unlock()
			if busy || runtimeID != 0 || done != nil || calls.Load() != 0 {
				t.Fatal("failed start leaked worker or busy state", busy, runtimeID, done, calls.Load())
			}
			var state string
			if err := d.db.QueryRow("SELECT state FROM mail_tasks WHERE id=?", s.ID).Scan(&state); err != nil || state != "draft" {
				t.Fatal("failed start changed persisted state", err, state)
			}
		})
	}
}
