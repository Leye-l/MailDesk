//go:build windows

package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestWholeGroupOperations(t *testing.T) {
	d := testDesk(t)
	ctx := t.Context()
	var input strings.Builder
	for i := 0; i < 24; i++ {
		fmt.Fprintf(&input, "user%d@example.com\n", i)
	}
	if _, err := addAddresses(d.db, action{Item: item{Label: "原分组"}, Text: input.String()}); err != nil {
		t.Fatal(err)
	}
	if _, err := addAddresses(d.db, action{Item: item{Label: "目标"}, Text: "other@example.com"}); err != nil {
		t.Fatal(err)
	}
	results := func(label string) map[string]any {
		t.Helper()
		v, err := listing(d.db, action{Item: item{Kind: "account"}, Group: label, Ungrouped: label == ""})
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	first := results("原分组")["items"].([]item)[0]
	if _, err := maintainAccounts(d.db, "default", []item{first}, action{}); err != nil {
		t.Fatal(err)
	}
	check := func(from, to string, members, dest int) action {
		t.Helper()
		a := action{Group: from, Item: item{Label: to}}
		raw, err := d.handle(ctx, "groupPreview", a)
		if err != nil {
			t.Fatal(err)
		}
		p := raw.(map[string]any)
		if p["count"] != members || p["existing"] != dest {
			t.Fatalf("wrong plan: %+v", p)
		}
		a.Item.Updated = p["revision"].(string)
		return a
	}
	plan := check("原分组", "目标", 24, 1)
	if _, err := signature(d.db, action{Item: first, Text: "签名内容"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.handle(ctx, "changeGroup", plan); err == nil {
		t.Fatal("stale group preview accepted")
	}
	if results("原分组")["total"] != 24 || results("目标")["total"] != 1 {
		t.Fatal("partial regroup")
	}
	for _, bad := range []action{{Group: "", Item: item{Label: "target"}}, {Group: "原分组", Item: item{Label: "原分组"}}, {Group: "原分组", Item: item{Label: "new\nname"}}} {
		if _, err := changeGroup(d.db, bad, false); err == nil {
			t.Fatal("bad group name")
		}
	}
	for _, p := range []struct {
		from, to string
		n, m     int
	}{{"原分组", "新版", 24, 0}, {"新版", "目标", 24, 1}, {"目标", "", 25, 0}} {
		current := check(p.from, p.to, p.n, p.m)
		if _, err := d.handle(ctx, "changeGroup", current); err != nil {
			t.Fatal(err)
		}
		if results(p.from)["total"] != 0 || results(p.to)["total"] != p.n+p.m {
			t.Fatal("wrong total")
		}
		if _, err := d.handle(ctx, "changeGroup", current); err == nil {
			t.Fatal("replayed group plan")
		}
		if sender, err := defaultSender(d.db); err != nil || sender != first.Sender {
			t.Fatal("lost default")
		}
		if sign, err := signature(d.db, action{Item: first}, false); err != nil || sign != "签名内容" {
			t.Fatal("lost signature")
		}
	}
}

func TestVerifiedSenderFilter(t *testing.T) {
	d, msg := deliveryFixture(t)
	if _, err := addAddresses(d.db, action{Text: "second@example.com"}); err != nil {
		t.Fatal(err)
	}
	first := listedV3(t, d.db, "account")[1]
	if first.Sender != msg.Sender {
		t.Fatal("wrong test account")
	}
	if _, err := d.verify(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	for _, filter := range []struct {
		status, q string
		count     int
	}{
		{"verified", "", 1}, {"unchecked", "", 1}, {"unchecked", msg.Sender, 0}, {"verified", "author", 1},
	} {
		got, err := visibleRows(d.db, action{Item: item{Kind: "account"}, Status: filter.status, Query: filter.q})
		if err != nil {
			t.Fatal(err)
		}
		if got.(map[string]any)["total"] != filter.count {
			t.Fatal("wrong check filter count", filter)
		}
	}
	if _, err := setRegistration(d.db, "", ""); err != nil {
		t.Fatal(err)
	}
	list, err := visibleRows(d.db, action{Item: item{Kind: "account"}, Status: "unchecked"})
	if err != nil || list.(map[string]any)["total"] != 2 {
		t.Fatal("other registration verification should not be shown")
	}
	for _, s := range []string{"a\u202eb@example.com", "name@ex\u200bample.com", "a@ex\u00a0ample.com"} {
		if address(s) {
			t.Fatal("invisible characters accepted in address")
		}
	}
}
