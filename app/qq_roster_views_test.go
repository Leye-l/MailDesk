package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestQQRosterLocalRefilterNoNetworkAndPreviewRevoked(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	q.Confirm = true
	s := d.qqRoster.snapshot
	level15, level16, level17 := 15, 16, 17
	s.CanRefilterLevels = true
	s.Options.MinimumQQLevel = 16
	s.LevelTotal, s.LevelChecked = 4, 4
	s.EvaluatedPeople = []qqRosterPerson{{QQ: "10001", QQLevel: &level15, LevelSource: "fresh", LevelCheckedAt: timestamp()},
		{QQ: "10003", QQLevel: &level16, LevelSource: "cache", LevelCheckedAt: timestamp()},
		{QQ: "10005", QQLevel: &level17, LevelSource: "fresh", LevelCheckedAt: timestamp()},
		{QQ: "10007", LevelState: "unknown"}}
	s.People = cloneQQRosterPeople(s.EvaluatedPeople[1:3])
	s.Warnings = []string{"群人数有缓存差异", "1 个账号的 QQ 账号等级未知，已排除"}
	d.qqRoster.job.options = s.Options
	expiry := s.Expires
	preview, err := d.qqRosterExtras(context.Background(), "qqRosterCustomerPreview", q)
	if err != nil {
		t.Fatal(err)
	}
	oldKey := q.SnapshotKey
	q.MinimumQQLevel = 17
	// This connection deliberately has no client: refilter must never contact OneBot.
	raw, err := d.qqRosterExtras(context.Background(), "qqRosterRefilter", q)
	if err != nil {
		t.Fatal(err)
	}
	status := raw.(qqRosterStatus)
	if status.SnapshotKey == oldKey || status.Total != 1 || status.ExcludedLowLevel != 2 || status.UnknownLevel != 1 || !status.CanRefilterLevels {
		t.Fatalf("bad derived view: %+v", status)
	}
	if d.qqRoster.snapshot.Expires != expiry {
		t.Fatal("local re-filter must not extend underlying data lifetime")
	}
	if len(d.qqRoster.snapshot.Warnings) != 2 || d.qqRoster.snapshot.Warnings[0] != "群人数有缓存差异" {
		t.Fatal("preserve unrelated source warnings")
	}
	q.PreviewKey = preview.(customerImportReport).PreviewKey
	if _, err = d.qqRosterExtras(context.Background(), "qqRosterCustomerImport", q); err == nil {
		t.Fatal("old snapshot preview must be revoked")
	}
	q.SnapshotKey = status.SnapshotKey
	q.MinimumQQLevel = 0
	raw, err = d.qqRosterExtras(context.Background(), "qqRosterRefilter", q)
	if err != nil {
		t.Fatal(err)
	}
	status = raw.(qqRosterStatus)
	if status.Total != 4 || status.UnknownLevel != 0 || status.ExcludedLowLevel != 0 || !status.CanRefilterLevels {
		t.Fatal("explicitly disabling should restore candidate roster while preserving evaluated facts")
	}
	if len(d.qqRoster.snapshot.Warnings) != 1 {
		t.Fatal("closed grade filter must not claim unknown people were excluded")
	}
	q.SnapshotKey = status.SnapshotKey
	q.MinimumQQLevel = 16
	raw, err = d.qqRosterExtras(context.Background(), "qqRosterRefilter", q)
	if err != nil || raw.(qqRosterStatus).Total != 2 {
		t.Fatal("re-enable over same evaluated facts without network", err)
	}
	q.SnapshotKey = raw.(qqRosterStatus).SnapshotKey
	q.Format = "json"
	exported, err := d.qqRosterExtras(context.Background(), "qqRosterExport", q)
	if err != nil {
		t.Fatal(err)
	}
	text := qqRosterExtrasJSON(t, exported)["content"].(string)
	if strings.Contains(text, "evaluatedPeople") || strings.Contains(text, `"qq": "10001"`) || strings.Contains(text, `"qq": "10007"`) {
		t.Fatal("filtered export must not expose excluded candidate IDs")
	}
}

func TestQQRosterRefilterUnqueriedDeniedAndPreviewCannotExport(t *testing.T) {
	d, q := qqRosterExtrasTestDesk(t)
	q.Confirm = true
	q.MinimumQQLevel = 16
	if _, err := d.qqRosterExtras(context.Background(), "qqRosterRefilter", q); err == nil {
		t.Fatal("never-checked source cannot magically gain levels")
	}
	d.qqRoster.job.state = "running"
	d.qqRoster.preview = &qqRosterPreviewSnapshot{ConnectionID: q.ConnectionID, JobID: q.JobID,
		People: []qqRosterPerson{{QQ: "10003", LevelState: "pending"}}, PendingLevel: 1, LevelTotal: 1, Options: qqRosterOptions{MinimumQQLevel: 16}, Created: timestamp()}
	raw, err := d.qqRosterExtras(context.Background(), "qqRosterPreview", q)
	if err != nil {
		t.Fatal(err)
	}
	data := qqRosterExtrasJSON(t, raw)
	if data["complete"] != false || data["total"] != float64(1) || data["summary"].(map[string]any)["pendingLevel"] != float64(1) {
		t.Fatal("pending preview must be explicitly incomplete")
	}
	for _, op := range []string{"qqRosterExport", "qqRosterCustomerPreview", "qqRosterCustomerImport", "qqRosterRefilter"} {
		if _, err = d.qqRosterExtras(context.Background(), op, q); err == nil {
			t.Fatal("running preview leaked final result capability", op)
		}
	}
	q.JobID = "stale"
	if _, err = d.qqRosterExtras(context.Background(), "qqRosterPreview", q); err == nil {
		t.Fatal("preview needs matching job identity")
	}
	q.JobID = d.qqRoster.job.id
	d.qqRoster.job.state = "completed"
	d.qqRoster.snapshot.Expires = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	q.MinimumQQLevel = 0
	if _, err = d.qqRosterExtras(context.Background(), "qqRosterRefilter", q); err == nil {
		t.Fatal("expired snapshot must stay expired")
	}
}
