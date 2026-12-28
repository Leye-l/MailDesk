package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("synthetic rng error") }

func TestTaskProbeEmailRandomInsertionAndQueueExecution(t *testing.T) {
	// Test deterministic start (0), middle (2), and end (4) positions among 4 customers.
	for _, tc := range []struct {
		name     string
		randByte byte
		wantPos  int // 1-based
	}{
		{name: "first", randByte: 0, wantPos: 1},
		{name: "middle", randByte: 2, wantPos: 3},
		{name: "last", randByte: 4, wantPos: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := taskProbeRandom
			taskProbeRandom = bytes.NewReader([]byte{tc.randByte})
			t.Cleanup(func() { taskProbeRandom = orig })

			d, q := taskFixture(t, 1, 4)
			q.Goal = 4
			q.Concurrency = 1
			q.ProbeEmail = "  probe-check@example.org  "
			q.CreateKey = fmt.Sprintf("22222222-2222-4222-8222-22222222220%d", tc.wantPos)

			s := createTestTask(t, d, q)
			if s.Total != 5 || s.Goal != 5 || s.Pending != 5 {
				t.Fatalf("unexpected totals: %+v", s)
			}
			if s.ProbeEmail != "probe-check@example.org" || s.ProbePosition != tc.wantPos {
				t.Fatalf("unexpected probe metadata: email=%q pos=%d want=%d", s.ProbeEmail, s.ProbePosition, tc.wantPos)
			}

			// Replay with same CreateKey keeps the exact frozen task & position.
			again := createTestTask(t, d, q)
			if again.ID != s.ID || again.ProbePosition != tc.wantPos || again.ProbeEmail != "probe-check@example.org" {
				t.Fatalf("idempotent replay mismatch: %+v", again)
			}
			// Changing ProbeEmail on the same CreateKey must be rejected.
			changed := q
			changed.ProbeEmail = "other-probe@example.org"
			if _, err := d.createTask(t.Context(), changed); err == nil {
				t.Fatal("changed probe email on same CreateKey should fail")
			}

			// Probe email must NOT be added to the customers table.
			var customerCount int
			if err := d.db.QueryRow("SELECT count(*) FROM customers WHERE lower(email)=lower(?)", "probe-check@example.org").Scan(&customerCount); err != nil || customerCount != 0 {
				t.Fatalf("probe email polluted customers table: err=%v count=%d", err, customerCount)
			}

			// Verify taskDetail exposes probeRecipient and isProbe flag.
			rawDetail, err := d.taskDetail(taskRequest{ID: s.ID, Page: 1})
			if err != nil {
				t.Fatal(err)
			}
			detail := rawDetail.(map[string]any)
			probeRec, ok := detail["probeRecipient"].(map[string]any)
			if !ok || probeRec["email"] != "probe-check@example.org" || probeRec["state"] != "pending" || probeRec["position"] != tc.wantPos {
				t.Fatalf("unexpected probeRecipient before send: %#v", detail["probeRecipient"])
			}
			items := detail["items"].([]map[string]any)
			if len(items) != 5 || items[tc.wantPos-1]["email"] != "probe-check@example.org" || items[tc.wantPos-1]["isProbe"] != true {
				t.Fatalf("probe row not at expected index %d: %#v", tc.wantPos-1, items)
			}

			// Execute task with concurrency=1 and confirm exact delivery order.
			var mu sync.Mutex
			delivered := []string{}
			d.smtpExchange = func(_ context.Context, _ smtpConfig, i *item, _ []attachment) error {
				mu.Lock()
				delivered = append(delivered, i.Recipient)
				mu.Unlock()
				return nil
			}
			startTestTask(t, d, s, false)
			done := waitTask(t, d, s.ID, "completed")
			if done.Accepted != 5 || done.Total != 5 {
				t.Fatalf("unexpected completed task: %+v", done)
			}
			if len(delivered) != 5 || delivered[tc.wantPos-1] != "probe-check@example.org" {
				t.Fatalf("probe not delivered at position %d: %v", tc.wantPos, delivered)
			}

			// Verify taskDetail reflects accepted probeRecipient after send.
			rawDetail, err = d.taskDetail(taskRequest{ID: s.ID, Page: 1})
			if err != nil {
				t.Fatal(err)
			}
			probeRec = rawDetail.(map[string]any)["probeRecipient"].(map[string]any)
			if probeRec["state"] != "accepted" || probeRec["sender"] != "task-sender-0@example.org" {
				t.Fatalf("unexpected probeRecipient after send: %#v", probeRec)
			}
		})
	}
}

func TestTaskProbeEmailDistributionWithRealCryptoRand(t *testing.T) {
	emails := []string{"a@example.org", "b@example.org", "c@example.org", "d@example.org", "e@example.org"}
	seenPos := map[int]int{}
	for range 200 {
		merged, pos, err := insertTaskProbeEmail(emails, "probe@example.org")
		if err != nil {
			t.Fatal(err)
		}
		if len(merged) != len(emails)+1 || pos < 1 || pos > len(merged) || merged[pos-1] != "probe@example.org" {
			t.Fatalf("invalid placement pos=%d merged=%v", pos, merged)
		}
		seenPos[pos]++
	}
	if len(seenPos) < 4 {
		t.Fatalf("probe placement did not spread randomly across positions: %v", seenPos)
	}
}

func TestTaskProbeEmailDeduplicatesWhenAlreadyInAudience(t *testing.T) {
	orig := taskProbeRandom
	taskProbeRandom = bytes.NewReader([]byte{2})
	t.Cleanup(func() { taskProbeRandom = orig })

	d, q := taskFixture(t, 1, 3)
	q.Goal = 3
	q.ProbeEmail = "TASK-RECIPIENT-0@EXAMPLE.ORG"

	s := createTestTask(t, d, q)
	if s.Total != 3 || s.Goal != 3 || s.ProbePosition != 3 {
		t.Fatalf("existing audience email should deduplicate without failing: %+v", s)
	}
	rawDetail, err := d.taskDetail(taskRequest{ID: s.ID, Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	items := rawDetail.(map[string]any)["items"].([]map[string]any)
	if len(items) != 3 || items[2]["email"] != "TASK-RECIPIENT-0@EXAMPLE.ORG" || items[2]["isProbe"] != true {
		t.Fatalf("deduplicated probe not moved to random slot: %#v", items)
	}
}

func TestTaskProbeEmailWithAutomaticRecipientParameters(t *testing.T) {
	orig := taskProbeRandom
	taskProbeRandom = bytes.NewReader([]byte{1})
	t.Cleanup(func() { taskProbeRandom = orig })

	d, q := automaticTaskFixture(t, 2)
	q.ProbeEmail = "probe-auto@example.org"

	s := createTestTask(t, d, q)
	if s.Total != 3 || !s.AutomaticParameters || s.ProbePosition != 2 {
		t.Fatalf("unexpected automatic probe task: %+v", s)
	}
	params := automaticParameterRows(t, d, s.ID)
	if len(params) != 3 || params[1].email != "probe-auto@example.org" || params[1].values["用户名"] != "probe-auto@example.org" || !emailCode6.MatchString(params[1].values["6位验证码"]) {
		t.Fatalf("probe missing independent auto recipient parameters: %+v", params)
	}
	var probeMail *item
	d.smtpExchange = func(_ context.Context, _ smtpConfig, i *item, _ []attachment) error {
		if i.Recipient == "probe-auto@example.org" {
			copyItem := *i
			probeMail = &copyItem
		}
		return nil
	}
	startTestTask(t, d, s, false)
	waitTask(t, d, s.ID, "completed")
	if probeMail == nil || !strings.Contains(probeMail.Subject, "probe-auto@example.org") || !strings.Contains(probeMail.Body, params[1].values["6位验证码"]) || strings.Contains(probeMail.Body, "{{") {
		t.Fatalf("probe email did not receive substituted auto parameters: %+v", probeMail)
	}
}

func TestTaskProbeEmailValidationLimitsAndRNGFailure(t *testing.T) {
	for _, bad := range []string{
		"not-an-email",
		"a@example.org,b@example.org",
		"probe@example.org\ncc:x@example.org",
		"{{name}}@example.org",
		"user----pass@example.org",
	} {
		if _, err := validateProbeEmail(bad); err == nil {
			t.Fatalf("expected invalid probe email error for %q", bad)
		}
	}
	d, q := taskFixture(t, 1, 2)
	q.ProbeEmail = "invalid-email"
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("createTask accepted invalid probe email")
	}

	// Inserting a new probe email on top of maxTaskRecipients customers must fail cleanly.
	full := make([]string, maxTaskRecipients)
	for i := range full {
		full[i] = fmt.Sprintf("u%d@example.org", i)
	}
	if _, _, err := insertTaskProbeEmail(full, "probe@example.org"); err == nil {
		t.Fatal("expected error when probe exceeds maxTaskRecipients")
	}

	// RNG failure fails cleanly without panic or fallback.
	orig := taskProbeRandom
	taskProbeRandom = errReader{}
	t.Cleanup(func() { taskProbeRandom = orig })
	if _, _, err := insertTaskProbeEmail([]string{"a@example.org"}, "probe@example.org"); err == nil {
		t.Fatal("expected error on rng failure")
	}
}
