package main

import (
	"context"
	"testing"
)

func TestQQFetchedGroupsTrackingRollbackAndLegacyRecognition(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	inputGroups := []qqRosterGroup{
		{GroupID: "100001", Name: "老群A", MemberCount: 50},
		{GroupID: "100002", Name: "新群B", MemberCount: 30},
		{GroupID: "100003", Name: "历史群C", MemberCount: 20},
	}

	// Initially none are fetched.
	initial := annotateFetchedQQGroups(d.db, inputGroups)
	for _, g := range initial {
		if g.Fetched || g.SavedCount != 0 || g.FetchedAt != "" {
			t.Fatalf("expected fresh group unfetched: %+v", g)
		}
	}

	// Rolled-back save must NOT mark group as fetched.
	snap := &qqRosterSnapshot{
		Key:          "snap-rollback",
		JobID:        "job-1",
		ConnectionID: "conn-1",
		Groups:       []qqRosterGroup{{GroupID: "100001", Name: "老群A", MemberCount: 50}},
		People: []qqRosterPerson{
			{
				QQ:              "20001",
				Name:            "成员一",
				Nickname:        "成员一",
				SourceGroupID:   "100001",
				SourceGroupName: "老群A",
				Groups:          []qqRosterMemberSource{{ID: "100001", Name: "老群A", Role: "member"}},
			},
		},
		Options: qqRosterOptions{AutoSaveCustomers: true, CustomerGroup: "QQ群成员"},
	}
	tx, err := prepareQQRosterCustomerSave(ctx, d.db, snap)
	if err != nil {
		t.Fatalf("prepareQQRosterCustomerSave failed: %v", err)
	}
	_ = tx.Rollback()
	afterRollback := annotateFetchedQQGroups(d.db, inputGroups)
	if afterRollback[0].Fetched {
		t.Fatalf("rolled-back save must not mark group fetched: %+v", afterRollback[0])
	}

	// Committed save marks 100001 fetched with count and timestamp, leaving 100002 unfetched.
	tx2, err := prepareQQRosterCustomerSave(ctx, d.db, snap)
	if err != nil {
		t.Fatalf("prepareQQRosterCustomerSave failed: %v", err)
	}
	if _, err = tx2.Commit(); err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Simulate a legacy already-imported group (100003) present only in qq_customer_profiles.
	now := timestamp()
	res, err := d.db.Exec("INSERT INTO customers(email,name,group_name,updated) VALUES(?,?,?,?)", "20003@qq.com", "历史成员", "QQ群成员", now)
	if err != nil {
		t.Fatal(err)
	}
	cid, _ := res.LastInsertId()
	if _, err = d.db.Exec(`INSERT INTO qq_customer_profiles(customer_id,qq,nickname,card,source_groups,first_seen,last_seen)
 VALUES(?,?,?,?,?,?,?)`, cid, "20003", "历史成员", "", `[{"id":"100003","name":"历史群C","role":"member"}]`, now, now); err != nil {
		t.Fatal(err)
	}

	annotated := annotateFetchedQQGroups(d.db, inputGroups)
	if !annotated[0].Fetched || annotated[0].SavedCount != 1 || annotated[0].FetchedAt == "" {
		t.Fatalf("expected 100001 fetched with count=1 and timestamp, got %+v", annotated[0])
	}
	if annotated[1].Fetched || annotated[1].SavedCount != 0 {
		t.Fatalf("expected 100002 unfetched, got %+v", annotated[1])
	}
	if !annotated[2].Fetched || annotated[2].SavedCount != 1 {
		t.Fatalf("expected legacy 100003 recognized as fetched from qq_customer_profiles, got %+v", annotated[2])
	}
}
