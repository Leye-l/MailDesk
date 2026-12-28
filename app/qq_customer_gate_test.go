package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Observing Done means acquire reached its blocking select, after a refilter
// has captured its immutable snapshot. This avoids scheduler-delay sleeps.
type qqGateObservedContext struct {
	context.Context
	once    sync.Once
	entered chan struct{}
}

func (c *qqGateObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func qqGateAwait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("gate operation did not reach its expected state")
	}
}

func TestQQCustomerGateMutualExclusionAndCancellation(t *testing.T) {
	var gate qqCustomerSaveGate
	release, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &qqGateObservedContext{Context: parent, entered: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		unlock, err := gate.acquire(ctx)
		if unlock != nil {
			unlock()
		}
		result <- err
	}()
	qqGateAwait(t, ctx.entered)
	select {
	case err := <-result:
		t.Fatal("second holder entered occupied gate", err)
	default:
	}
	cancel()
	select {
	case err = <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("waiting acquire did not preserve cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled gate waiter did not return")
	}
	release()
	release = nil
	unlock, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal("cancelled waiter leaked gate token", err)
	}
	unlock()
	if unlock, err = gate.acquire(parent); !errors.Is(err, context.Canceled) || unlock != nil {
		t.Fatal("already-cancelled context acquired free gate", err)
	}
}

func TestQQCustomerGateManualWaitDoesNotHoldRosterMutex(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	release, err := d.qqCustomerGate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	parent, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx := &qqGateObservedContext{Context: parent, entered: make(chan struct{})}
	type outcome struct {
		value any
		err   error
	}
	result := make(chan outcome, 1)
	go func() {
		value, err := d.qqRosterExtras(ctx, "qqRosterCustomerPreview", q)
		result <- outcome{value, err}
	}()
	qqGateAwait(t, ctx.entered)
	if !d.qqMu.TryLock() {
		t.Fatal("manual import held qqMu while waiting for customer gate")
	}
	d.qqMu.Unlock()
	select {
	case out := <-result:
		t.Fatal("manual preview crossed occupied gate", out.err)
	default:
	}
	release()
	release = nil
	var out outcome
	select {
	case out = <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("manual preview did not resume after release")
	}
	if out.err != nil {
		t.Fatal(out.err)
	}
	preview := out.value.(customerImportReport)
	q.PreviewKey, q.Confirm = preview.PreviewKey, true
	raw, err := d.qqRosterExtras(parent, "qqRosterCustomerImport", q)
	if err != nil || raw.(customerImportReport).Added != 2 {
		t.Fatal("manual import failed after gate release", raw, err)
	}
	qqCustomerTestCounts(t, d.db, 2, 0, 0)
}

func TestQQCustomerGateStaleAutoRollbackReleasesDatabaseAndGate(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	d.qqRoster.snapshot.Options.AutoSaveCustomers = true
	q.Confirm = true
	release, err := d.qqCustomerGate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	parent, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx := &qqGateObservedContext{Context: parent, entered: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := d.qqRosterRefilter(ctx, q)
		result <- err
	}()
	qqGateAwait(t, ctx.entered)
	// A new legacy generation is now current while the old auto-refilter is
	// waiting. Its staged SQL must roll back on the final snapshot-key check.
	d.qqMu.Lock()
	d.qqRoster.snapshot.Key = "NEW-LEGACY-SNAPSHOT"
	d.qqRoster.snapshot.Options.AutoSaveCustomers = false
	q.SnapshotKey = d.qqRoster.snapshot.Key
	d.qqMu.Unlock()
	release()
	release = nil
	select {
	case err = <-result:
		if err == nil {
			t.Fatal("stale auto-refilter published its prepared transaction")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale auto-refilter deadlocked")
	}
	qqCustomerTestCounts(t, d.db, 0, 0, 0)
	raw, err := d.qqRosterExtras(parent, "qqRosterCustomerPreview", q)
	if err != nil {
		t.Fatal("stale auto-refilter leaked gate or DB transaction", err)
	}
	q.PreviewKey = raw.(customerImportReport).PreviewKey
	raw, err = d.qqRosterExtras(parent, "qqRosterCustomerImport", q)
	if err != nil || raw.(customerImportReport).Added != 2 {
		t.Fatal("new legacy import failed after stale rollback", raw, err)
	}
	qqCustomerTestCounts(t, d.db, 2, 0, 0)
}
