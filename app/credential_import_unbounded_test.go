package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const largeImportRefreshPrefix = "synthetic-large-refresh:"
const largeImportAccessPrefix = "synthetic-large-access:"

func largeImportSender(index int) string {
	return fmt.Sprintf("large%04d@example.org", index)
}

func largeImportText(count int) string {
	lines := make([]string, count)
	for index := range lines {
		sender := largeImportSender(index)
		lines[index] = managedRecord(sender, largeImportRefreshPrefix+sender)
	}
	return strings.Join(lines, "\n")
}

// Every request is handled in memory. An unexpected host or endpoint fails;
// these tests never use the default network transport or real credentials.
func largeImportIssuer(calls *atomic.Int32) http.RoundTripper {
	return roundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "login.microsoftonline.com":
			calls.Add(1)
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			sender := strings.TrimPrefix(req.Form.Get("refresh_token"), largeImportRefreshPrefix)
			if req.Form.Get("grant_type") != "refresh_token" || !address(sender) {
				return nil, errors.New("unexpected synthetic identity grant")
			}
			return jsonHTTP(200, `{"access_token":"`+largeImportAccessPrefix+sender+`","refresh_token":"rotated-synthetic","expires_in":7200,"token_type":"Bearer","scope":"https://graph.microsoft.com/User.Read https://graph.microsoft.com/Mail.Send"}`), nil
		case "graph.microsoft.com":
			sender := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "+largeImportAccessPrefix)
			if !address(sender) || req.Method != http.MethodGet {
				return nil, errors.New("unexpected synthetic profile request")
			}
			return jsonHTTP(200, `{"id":"synthetic-large-import","mail":"`+sender+`","userPrincipalName":"`+sender+`"}`), nil
		default:
			return nil, errors.New("unexpected synthetic import host")
		}
	})
}

func largeImportAccountCount(t *testing.T, d *desk) int {
	t.Helper()
	var count int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='account'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func largeImportAssertNoOtherWrites(t *testing.T, d *desk) {
	t.Helper()
	var count int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind!='account'").Scan(&count); err != nil || count != 0 {
		t.Fatal("import wrote non-account items", count, err)
	}
}

func TestCredentialUnlimitedImportBeyondHundred(t *testing.T) {
	for _, count := range []int{101, 257} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			d := testDesk(t)
			var calls atomic.Int32
			d.identityTransport = largeImportIssuer(&calls)
			persist := count == 101
			got, err := d.importCredentialsWith(t.Context(), largeImportText(count), "common", &credentialImportOptions{Remember: persist, Group: "合成大批导入"})
			if err != nil {
				t.Fatal(err)
			}
			report := got.(credentialReport)
			if report.Imported != count || report.Updated != 0 || report.Duplicates != 0 || len(report.Failed) != 0 || calls.Load() != int32(count) || largeImportAccountCount(t, d) != count {
				t.Fatal("more than100 rows were truncated or rejected", report.Imported, len(report.Failed), calls.Load())
			}
			encoded, err := json.Marshal(report)
			if err != nil || strings.Contains(string(encoded), largeImportRefreshPrefix) || strings.Contains(string(encoded), largeImportAccessPrefix) || strings.Contains(string(encoded), "ignored-password") {
				t.Fatal("import result leaked source credentials")
			}
			var persisted int
			wantPersisted := 0
			if persist {
				wantPersisted = count
			}
			if err = d.db.QueryRow("SELECT count(*) FROM auth_sessions").Scan(&persisted); err != nil || persisted != wantPersisted {
				t.Fatal("remember option did not preserve existing behavior", err)
			}
			largeImportAssertNoOtherWrites(t, d)
		})
	}
}

func TestCredentialUnlimitedImportDuplicatesAndOriginalLines(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = largeImportIssuer(&calls)
	sender := largeImportSender(0)
	line := managedRecord(sender, largeImportRefreshPrefix+sender)
	lines := []string{"\ufeff" + line, "", "bad-row"}
	for range 350 {
		lines = append(lines, managedRecord(strings.ToUpper(sender), largeImportRefreshPrefix+sender))
	}
	lines = append(lines, "invalid|only|three")
	got, err := d.importCredentialsWith(t.Context(), strings.Join(lines, "\r\n"), "common", &credentialImportOptions{Remember: false})
	if err != nil {
		t.Fatal(err)
	}
	report := got.(credentialReport)
	if report.Imported != 1 || report.Updated != 0 || report.Duplicates != 350 || len(report.Failed) != 2 || report.Failed[0].Line != 3 || report.Failed[1].Line != len(lines) || calls.Load() != 1 {
		t.Fatal("deduplication or original line reporting changed", report)
	}
	// Large duplicate files still skip existing mailboxes without identity calls.
	got, err = d.importCredentialsWith(t.Context(), strings.Repeat(line+"\n", 501), "common", &credentialImportOptions{Remember: false, UpdateExisting: false})
	if err != nil {
		t.Fatal(err)
	}
	report = got.(credentialReport)
	if report.Imported != 0 || report.Updated != 0 || report.Duplicates != 501 || len(report.Failed) != 0 || calls.Load() != 1 || largeImportAccountCount(t, d) != 1 {
		t.Fatal("existing duplicate was revalidated or rewritten", report)
	}
	largeImportAssertNoOtherWrites(t, d)
}

func TestCredentialUnlimitedImportFixedWorkersAndCancelledRows(t *testing.T) {
	d := testDesk(t)
	const count = 1200
	var entered, active, peak atomic.Int32
	ready := make(chan struct{})
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "login.microsoftonline.com" {
			return nil, errors.New("unexpected synthetic blocked host")
		}
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		if entered.Add(1) == 4 {
			close(ready)
		}
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	base := runtime.NumGoroutine()
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := d.importCredentialsWith(ctx, largeImportText(count), "common", &credentialImportOptions{Remember: false})
		done <- result{value, err}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("four fixed workers did not begin")
	}
	if peak.Load() != 4 || runtime.NumGoroutine()-base > 32 {
		t.Fatal("credential rows created an unbounded worker population", peak.Load(), runtime.NumGoroutine()-base)
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		report := outcome.value.(credentialReport)
		if report.Imported != 0 || report.Updated != 0 || report.Duplicates != 0 || len(report.Failed) != count || active.Load() != 0 || entered.Load() != 4 || largeImportAccountCount(t, d) != 0 {
			t.Fatal("cancelled pending rows were lost or counted as success", report.Imported, len(report.Failed), entered.Load(), active.Load())
		}
		for index, failure := range report.Failed {
			if failure.Line != index+1 || failure.Reason != "导入已取消或超时，此项未更新；已完成项仍保留" {
				t.Fatal("cancelled line result is incomplete", failure.Line)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled fixed workers did not drain")
	}
	largeImportAssertNoOtherWrites(t, d)
}

func TestCredentialUnlimitedImportCancellationKeepsCompleted(t *testing.T) {
	d := testDesk(t)
	const count = 257
	var calls atomic.Int32
	issuer := largeImportIssuer(&calls)
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			if req.Form.Get("refresh_token") != largeImportRefreshPrefix+largeImportSender(0) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
		}
		return issuer.RoundTrip(req)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := d.importCredentialsWith(ctx, largeImportText(count), "common", &credentialImportOptions{Remember: false})
		done <- result{value, err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for largeImportAccountCount(t, d) != 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if largeImportAccountCount(t, d) != 1 {
		t.Fatal("synthetic first account was not committed")
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatal(outcome.err)
		}
		report := outcome.value.(credentialReport)
		if report.Imported != 1 || report.Updated != 0 || report.Duplicates != 0 || len(report.Failed) != count-1 || largeImportAccountCount(t, d) != 1 {
			t.Fatal("partial cancellation did not retain exact completed receipt", report.Imported, len(report.Failed))
		}
		for index, failure := range report.Failed {
			if failure.Line != index+2 {
				t.Fatal("partial cancellation original lines lost", failure.Line)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("partial cancellation did not drain")
	}
	largeImportAssertNoOtherWrites(t, d)
}

func TestCredentialUnlimitedImportSizeIdentityAndRefreshLimitsRemain(t *testing.T) {
	d := testDesk(t)
	var calls atomic.Int32
	d.identityTransport = largeImportIssuer(&calls)
	for _, raw := range []string{strings.Repeat("x", (2<<20)+1), string([]byte{0xff})} {
		if _, err := d.importCredentialsWith(t.Context(), raw, "common", nil); err == nil {
			t.Fatal("size or UTF8 bound removed")
		}
	}
	// File-size boundary is independent from line validity: accepted request,
	// rejected record, and no contact with the injected identity transport.
	got, err := d.importCredentialsWith(t.Context(), strings.Repeat("x", 2<<20), "common", nil)
	if err != nil {
		t.Fatal("exact size boundary rejected", err)
	}
	if report := got.(credentialReport); report.Imported != 0 || len(report.Failed) != 1 || report.Failed[0].Line != 1 || calls.Load() != 0 {
		t.Fatal("oversize record validation changed", report)
	}
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "graph.microsoft.com" {
			return jsonHTTP(200, `{"id":"synthetic-mismatch","mail":"other@example.org","userPrincipalName":"other@example.org"}`), nil
		}
		return largeImportIssuer(&calls).RoundTrip(req)
	})
	got, err = d.importCredentialsWith(t.Context(), largeImportText(101), "common", &credentialImportOptions{Remember: false})
	if err != nil {
		t.Fatal(err)
	}
	if report := got.(credentialReport); report.Imported != 0 || report.Updated != 0 || len(report.Failed) != 101 || largeImportAccountCount(t, d) != 0 {
		t.Fatal("identity mismatch wrote accounts", report.Imported, len(report.Failed))
	}
	if _, err = d.refreshLogins(t.Context(), make([]item, 101)); err == nil || !strings.Contains(err.Error(), "1 到 100") {
		t.Fatal("unrelated refresh selection limit changed", err)
	}
	largeImportAssertNoOtherWrites(t, d)
}
