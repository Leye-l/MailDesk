package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const concurrentImportRun = "9f53ea8e-69c5-4578-861f-763d8b15e406"

func concurrentWait(t *testing.T, ready <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal(label)
	}
}

func concurrencyPeak(peak *atomic.Int32, current int32) {
	for old := peak.Load(); current > old && !peak.CompareAndSwap(old, current); old = peak.Load() {
	}
}

func TestConcurrentCredentialImportAdmission(t *testing.T) {
	d := testDesk(t)
	opt := credentialImportOptions{RunID: concurrentImportRun, Remember: true, Group: "合成并发"}
	for range credentialBatchConcurrency {
		if err := d.beginCredentialImport(opt, "common"); err != nil {
			t.Fatal("same import run did not share admission", err)
		}
	}
	for _, other := range []credentialImportOptions{
		opt,
		{RunID: "abf2e504-5e14-4bdb-97b8-77a81ef43144"},
		{},
		{RunID: concurrentImportRun, Remember: false, Group: opt.Group},
	} {
		if err := d.beginCredentialImport(other, "common"); err == nil {
			t.Fatal("over-capacity, unrelated or changed-option request admitted")
		}
	}
	if err := d.beginCredentialImport(opt, "organizations"); err == nil {
		t.Fatal("changed tenant admitted")
	}
	for remaining := credentialBatchConcurrency; remaining > 0; remaining-- {
		if err := d.beginAuth(); err == nil {
			t.Fatal("manual login/send lost exclusive admission")
		}
		if _, err := d.api(t.Context(), "quit", apiRequest{}); err == nil {
			t.Fatal("quit admitted during in-flight import")
		}
		d.endCredentialImport()
		if d.busy != (remaining > 1) || d.credentialImport.active != remaining-1 {
			t.Fatal("busy released before final batch or lease reference leaked")
		}
	}
	if d.credentialImport != (credentialImportLease{}) {
		t.Fatal("run ID retained after draining")
	}
	if err := d.beginAuth(); err != nil {
		t.Fatal("manual admission not restored", err)
	}
	if err := d.beginCredentialImport(opt, "common"); err == nil {
		t.Fatal("import joined an unrelated manual flow")
	}
	d.endAuth()
	if err := d.beginCredentialImport(credentialImportOptions{}, "common"); err != nil {
		t.Fatal("old client rejected", err)
	}
	if err := d.beginCredentialImport(credentialImportOptions{}, "common"); err == nil {
		t.Fatal("old client must remain exclusive")
	}
	d.endCredentialImport()
	for _, id := range []string{"bad-run-id", concurrentImportRun + " ", strings.Repeat("a", 400)} {
		if err := d.beginCredentialImport(credentialImportOptions{RunID: id}, "common"); err == nil || d.busy {
			t.Fatal("invalid run identifier accepted or held busy")
		}
	}
}

func TestConcurrentCredentialImportActualOverlapAndCancellation(t *testing.T) {
	for _, cancelOne := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelOne), func(t *testing.T) {
			d := testDesk(t)
			var calls, active, peak, entered atomic.Int32
			ready, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			issuer := largeImportIssuer(&calls)
			d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "login.microsoftonline.com" {
					n := active.Add(1)
					defer active.Add(-1)
					concurrencyPeak(&peak, n)
					if entered.Add(1) == 16 {
						close(ready)
					}
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				return issuer.RoundTrip(req)
			})
			type outcome struct {
				batch  int
				report credentialReport
				err    error
			}
			done := make(chan outcome, 4)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			for batch := range 4 {
				go func() {
					lines := make([]string, 20)
					for index := range lines {
						sender := largeImportSender(batch*20 + index)
						lines[index] = managedRecord(sender, largeImportRefreshPrefix+sender)
					}
					parent := t.Context()
					if batch == 0 {
						parent = ctx
					}
					value, err := d.api(parent, "importCredentials", apiRequest{action: action{Text: strings.Join(lines, "\n")}, Credential: credentialInput{Tenant: "common"}, ImportOptions: &credentialImportOptions{RunID: concurrentImportRun, Remember: false}})
					r, _ := value.(credentialReport)
					done <- outcome{batch, r, err}
				}()
			}
			concurrentWait(t, ready, "four batches did not reach sixteen concurrent identity checks")
			if peak.Load() != 16 {
				t.Fatal("wrong global import concurrency", peak.Load())
			}
			if err := d.beginAuth(); err == nil {
				t.Fatal("manual operation was not excluded")
			}
			remaining := 4
			if cancelOne {
				cancel()
				select {
				case got := <-done:
					if got.batch != 0 || got.err != nil || len(got.report.Failed) != 20 || got.report.Imported != 0 {
						t.Fatal("canceled batch fabricated success", got.batch, got.err, got.report)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("one canceled batch did not drain")
				}
				remaining--
				if err := d.beginAuth(); err == nil {
					t.Fatal("canceled batch released other batches' admission")
				}
			}
			unblock()
			for range remaining {
				select {
				case got := <-done:
					if got.err != nil || got.report.Imported != 20 || len(got.report.Failed) != 0 {
						t.Fatal("parallel import lost a receipt", got.batch, got.err, got.report)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("parallel imports did not drain")
				}
			}
			want := 80
			if cancelOne {
				want = 60
			}
			if active.Load() != 0 || peak.Load() > 16 || largeImportAccountCount(t, d) != want || d.busy || d.credentialImport.active != 0 {
				t.Fatal("parallel import count/bound/admission incorrect", active.Load(), largeImportAccountCount(t, d))
			}
			largeImportAssertNoOtherWrites(t, d)
		})
	}
}

func TestConcurrentCredentialRefreshCancellation(t *testing.T) {
	d := testDesk(t)
	rows := make([]item, 40)
	for index := range rows {
		rows[index] = lifecycleFixture(t, d, fmt.Sprintf("refresh%02d@example.org", index), true, time.Now().Add(time.Hour))
	}
	var active, entered, peak atomic.Int32
	ready := make(chan struct{})
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		n := active.Add(1)
		defer active.Add(-1)
		concurrencyPeak(&peak, n)
		if entered.Add(1) == 4 {
			close(ready)
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan refreshReport, 1)
	go func() {
		got, err := d.refreshLogins(ctx, rows)
		if err != nil {
			t.Error(err)
			done <- refreshReport{}
			return
		}
		done <- got.(refreshReport)
	}()
	concurrentWait(t, ready, "refresh pool did not overlap four requests")
	cancel()
	select {
	case report := <-done:
		if report.Refreshed != 0 || len(report.Failed) != 40 || peak.Load() != 4 || active.Load() != 0 || d.busy {
			t.Fatal("refresh cancellation lost rows, leaked work or fabricated success", report, peak.Load(), active.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh cancellation did not drain")
	}
}

func TestConcurrentCredentialBackgroundRenewal(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelRun), func(t *testing.T) {
			d := testDesk(t)
			for index := range 22 {
				lifecycleFixture(t, d, fmt.Sprintf("renew%02d@example.org", index), true, time.Now().Add(time.Minute))
			}
			var calls, active, entered, peak atomic.Int32
			ready, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			issuer := lifecycleIssuer(&calls)
			d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "login.microsoftonline.com" {
					n := active.Add(1)
					defer active.Add(-1)
					concurrencyPeak(&peak, n)
					if entered.Add(1) == 4 {
						close(ready)
					}
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				return issuer.RoundTrip(req)
			})
			done := make(chan error, 1)
			go func() { done <- d.prepareAuthorization(t.Context()) }()
			concurrentWait(t, ready, "background renewal remained serial")
			if err := d.beginAuth(); err == nil {
				t.Fatal("background worker did not reserve manual admission")
			}
			if cancelRun {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if err := d.cancelAuthorizationRenewal(ctx); err != nil {
					t.Fatal(err)
				}
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal("background cancellation not propagated", err)
				}
				if calls.Load() != 0 || entered.Load() != 4 {
					t.Fatal("canceled background performed or added work", calls.Load(), entered.Load())
				}
			} else {
				unblock()
				if err := <-done; err != nil || calls.Load() != 20 {
					t.Fatal("background pass cap changed", err, calls.Load())
				}
				if err := d.prepareAuthorization(t.Context()); err != nil || calls.Load() != 22 {
					t.Fatal("cursor starved remaining accounts", err, calls.Load())
				}
			}
			if peak.Load() != 4 || active.Load() != 0 || d.busy || d.renewDone != nil || d.renewCancel != nil {
				t.Fatal("background worker/admission did not drain", peak.Load(), active.Load())
			}
		})
	}
}
