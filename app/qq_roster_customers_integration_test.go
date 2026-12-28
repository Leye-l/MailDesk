package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func qqSavedCustomerCount(t *testing.T, d *desk) int {
	t.Helper()
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM customers").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQQRosterCustomerAutoSaveCompletionAndRefilter(t *testing.T) {
	d, f, q := qqPipelineDesk(t, 4)
	f.levels["10000"] = 15
	delete(f.levels, "10002")
	q.AutoSaveCustomers = true
	q = qqRosterTestStart(t, d, q)
	s := qqRosterTestWait(t, d, q, "completed")
	qqPipelineDrain(t, d)
	if s.Total != 2 || s.CustomerSave == nil || s.CustomerSave.Added != 2 || s.CustomerSave.Total != 2 || s.Options.CustomerGroup != "QQ群成员" {
		t.Fatalf("complete must mean all filtered customers persisted: %+v", s)
	}
	if qqSavedCustomerCount(t, d) != 2 {
		t.Fatal("pending, low or unknown people leaked into customers")
	}
	q.SnapshotKey = s.SnapshotKey
	if _, err := d.qqRosterExtras(context.Background(), "qqRosterCustomerImport", q); err == nil {
		t.Fatal("autosaved snapshots must not re-enter legacy lock-order import path")
	}
	copy, err := d.qqRosterSnapshot(q)
	if err != nil {
		t.Fatal(err)
	}
	copy.CustomerSave.Added = 999
	fresh, _ := d.qqRosterSnapshot(q)
	if fresh.CustomerSave.Added != 2 {
		t.Fatal("customer save receipt shares mutable memory")
	}
	f.mu.Lock()
	profiles := f.profiles
	f.mu.Unlock()
	q.MinimumQQLevel = 0
	raw, err := d.qqRosterExtras(context.Background(), "qqRosterRefilter", q)
	if err != nil {
		t.Fatal(err)
	}
	s = raw.(qqRosterStatus)
	if s.CustomerSave == nil || s.CustomerSave.Added != 2 || s.CustomerSave.Updated != 2 || s.Total != 4 || qqSavedCustomerCount(t, d) != 4 {
		t.Fatal("lowering threshold must atomically save newly included people", s)
	}
	q.SnapshotKey, q.MinimumQQLevel = s.SnapshotKey, 999
	raw, err = d.qqRosterExtras(context.Background(), "qqRosterRefilter", q)
	if err != nil || raw.(qqRosterStatus).Total != 0 || qqSavedCustomerCount(t, d) != 4 {
		t.Fatal("raising view threshold must never delete existing customers", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.profiles != profiles {
		t.Fatal("local re-filter performed network queries")
	}
}

func TestQQRosterCustomerAutoSaveFailureAndCancellationAtomic(t *testing.T) {
	t.Run("cancel-database-wait", func(t *testing.T) {
		d, _, q := qqPipelineDesk(t, 2)
		q.AutoSaveCustomers, q.MinimumQQLevel = true, 0
		// Occupy the single SQLite connection. Preparing a save must wait
		// without holding qqMu, so cancellation can still abort the job.
		tx, err := d.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		q = qqRosterTestStart(t, d, q)
		deadline := time.Now().Add(2 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			d.qqMu.Lock()
			ready = d.qqRoster.job.phase == "保存客户到数据库"
			d.qqMu.Unlock()
			if ready {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !ready {
			t.Fatal("save never reached database preparation")
		}
		if _, err = d.qqRosterCancel(q); err != nil {
			t.Fatal(err)
		}
		qqPipelineDrain(t, d)
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if qqSavedCustomerCount(t, d) != 0 {
			t.Fatal("cancelled database preparation saved contacts")
		}
	})
	t.Run("write-error", func(t *testing.T) {
		d, _, q := qqPipelineDesk(t, 3)
		if _, err := d.db.Exec(`CREATE TRIGGER reject_customer BEFORE INSERT ON customers BEGIN SELECT RAISE(ABORT,'PRIVATE_SQL_BODY'); END`); err != nil {
			t.Fatal(err)
		}
		q.AutoSaveCustomers = true
		q = qqRosterTestStart(t, d, q)
		s := qqRosterTestWait(t, d, q, "failed")
		qqPipelineDrain(t, d)
		if qqSavedCustomerCount(t, d) != 0 || s.CustomerSave != nil || s.SnapshotKey != "" || strings.Contains(s.Error, "PRIVATE_SQL_BODY") {
			t.Fatal("failed save published a successful snapshot or partial customers", s)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		d, f, q := qqPipelineDesk(t, 3)
		f.gate = make(chan struct{})
		q.AutoSaveCustomers = true
		q = qqRosterTestStart(t, d, q)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			f.mu.Lock()
			n := f.profiles
			f.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := d.qqRosterCancel(q); err != nil {
			t.Fatal(err)
		}
		qqPipelineDrain(t, d)
		if qqSavedCustomerCount(t, d) != 0 {
			t.Fatal("cancelled candidate roster was automatically imported")
		}
	})
}
