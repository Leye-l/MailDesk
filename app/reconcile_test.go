//go:build windows

package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestReportIsNotADeliveryReceipt(t *testing.T) {
	d, msg := deliveryFixture(t)
	ctx := t.Context()
	draft := saveMessage(t, d.db, msg, nil)
	calls := 0
	d.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("mock network interrupted")
	})
	if _, err := d.finish(ctx, deliveryTicket(t, d, draft, nil), true); deliveryState(err) != "unknown" {
		t.Fatal(err)
	}
	log := listedV3(t, d.db, "log")[0]
	check := func(want string) outcome {
		t.Helper()
		result, err := outcomeFor(d.db, log.ID)
		if err != nil || result.State != want || result.DraftID != draft.ID || result.Revised {
			t.Fatalf("outcome %+v, %v", result, err)
		}
		for _, state := range []string{"unknown", "accepted", "reported"} {
			raw, e := visibleRows(d.db, action{Item: item{Kind: "log"}, Status: state})
			if e != nil {
				t.Fatal(e)
			}
			rows := raw.(map[string]any)
			if (rows["total"].(int) == 1) != (state == want) || (len(rows["items"].([]item)) == 1) != (state == want) {
				t.Fatalf("%s filter mismatch", state)
			}
		}
		if got := listedV3(t, d.db, "log")[0]; got != log {
			t.Error("original time or result changed")
		}
		if got := listedV3(t, d.db, "draft")[0]; got != draft {
			t.Error("manual report altered the draft")
		}
		var state string
		if err := d.db.QueryRow("SELECT state FROM delivery_results WHERE log_id=?", log.ID).Scan(&state); err != nil || state != "unknown" {
			t.Fatal("manual note replaced receipt")
		}
		if calls != 1 {
			t.Fatal("manual report changed submission count")
		}
		return result
	}
	check("unknown")
	for _, bad := range []item{draft, {ID: log.ID, Updated: "stale"}} {
		if _, e := d.handle(ctx, "reportSent", action{Item: bad}); e == nil {
			t.Fatal("invalid log was updated")
		}
	}
	if _, e := d.handle(ctx, "reportSent", action{Item: log}); e != nil {
		t.Fatal(e)
	}
	marked := check("reported")
	if marked.ReportedAt == "" {
		t.Fatal("no timestamp")
	}
	if _, err := d.handle(ctx, "reportSent", action{Item: log}); err == nil {
		t.Fatal("duplicate report")
	}
	if _, err := d.handle(ctx, "undoReport", action{Item: log, ReportedAt: "older"}); err == nil {
		t.Fatal("stale undo")
	}
	if err := initHistory(d.db); err != nil {
		t.Fatal(err)
	}
	if got := check("reported"); got.ReportedAt != marked.ReportedAt {
		t.Fatal("reinitialization dropped report")
	}
	review, err := unresolved(d.db, draft.ID)
	if err != nil || review == nil || review.ID != log.ID || review.ReportedAt != marked.ReportedAt {
		t.Fatalf("review %+v %v", review, err)
	}
	login := action{Item: draft, Reviewed: log.ID}
	if _, err := d.handle(ctx, "login", login); err == nil || d.pending != nil {
		t.Fatal("stale pre-report approval")
	}
	login.ReportedAt = marked.ReportedAt
	r, err := d.handle(ctx, "login", login)
	if err != nil {
		t.Fatal(err)
	}
	undo := action{Item: log, ReportedAt: marked.ReportedAt}
	if _, err := d.handle(ctx, "undoReport", undo); err == nil {
		t.Fatal("changed report while confirmation open")
	}
	if _, err = d.finish(ctx, r.(map[string]string)["ticket"], false); err != nil {
		t.Fatal(err)
	}
	if _, err = d.handle(ctx, "undoReport", undo); err != nil {
		t.Fatal(err)
	}
	check("unknown")
	if _, err = d.handle(ctx, "login", login); err == nil || d.pending != nil {
		t.Fatal("stale post-undo approval")
	}
	if _, err = d.handle(ctx, "reportSent", action{Item: log}); err != nil {
		t.Fatal(err)
	}
	if _, err = d.handle(ctx, "delete", action{Item: log}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err = d.db.QueryRow("SELECT count(*) FROM delivery_reports").Scan(&left); err != nil || left != 0 {
		t.Fatal("orphaned report")
	}
	if _, err = d.handle(ctx, "login", login); err == nil || d.pending != nil {
		t.Fatal("stale post-delete approval")
	}
}

func TestReportOnlyOnUnknownOutcomes(t *testing.T) {
	d, msg := deliveryFixture(t)
	for _, state := range []string{"rejected", "throttled", "accepted", "unauthorized"} {
		id, err := reserveAttempt(t.Context(), d.db, &approval{mail: msg, accountID: listedV3(t, d.db, "account")[0].ID})
		if err != nil {
			t.Fatal(err)
		}
		if err = recordResult(d.db, id, "offline fixture", msg, state); err != nil {
			t.Fatal(err)
		}
		log := listedV3(t, d.db, "log")[0]
		if _, err = d.reportSent(log, "", false); err == nil {
			t.Errorf("%s result was overridden", state)
		}
	}
}

func TestSignatureInfoAndStaleEditor(t *testing.T) {
	d, msg := deliveryFixture(t)
	ctx := t.Context()
	read := func() signatureSnapshot {
		t.Helper()
		r, err := d.handle(ctx, "signatureInfo", action{Item: item{Sender: strings.ToUpper(msg.Sender)}})
		if err != nil {
			t.Fatal(err)
		}
		return r.(signatureSnapshot)
	}
	before := read()
	if before.Item.Kind != "account" || before.Item.ID <= 0 || before.Item.Updated == "" || before.Item.Sender != msg.Sender || before.Text != "" {
		t.Fatal("missing initial mailbox snapshot")
	}
	if _, err := d.handle(ctx, "setSignature", action{Item: before.Item, Text: "签名\n测试"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(ctx, "setSignature", action{Item: before.Item, Text: "delayed editor"}); err == nil {
		t.Fatal("stale write accepted")
	}
	after := read()
	if after.Item.Updated == before.Item.Updated || after.Text != "签名\n测试" {
		t.Fatal("wrong signature or revision")
	}
	if _, err := d.handle(ctx, "delete", action{Item: after.Item}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(ctx, "signatureInfo", action{Item: after.Item}); err == nil {
		t.Fatal("found removed mailbox")
	}
}
