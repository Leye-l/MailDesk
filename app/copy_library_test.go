package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestCopyLibraryCRUDAndBatchImport(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	// Single save & auto default title.
	savedRaw, err := d.copyLibraryAPI(ctx, "copiesSave", copyLibraryRequest{
		Category: "拉新",
		Content:  "第一行核心卖点\n第二行详细优势",
	})
	if err != nil {
		t.Fatalf("copiesSave failed: %v", err)
	}
	saved := savedRaw.(marketingCopy)
	if saved.ID <= 0 || saved.Title == "" || saved.Category != "拉新" {
		t.Fatalf("unexpected saved copy: %+v", saved)
	}

	// Reject placeholder injection and invalid category.
	if _, err := d.copyLibraryAPI(ctx, "copiesSave", copyLibraryRequest{Content: "禁止 {{变量}}"}); err == nil {
		t.Fatal("expected placeholder injection in copy to fail")
	}
	if _, err := d.copyLibraryAPI(ctx, "copiesSave", copyLibraryRequest{Category: "非法 空格", Content: "合法文案"}); err == nil {
		t.Fatal("expected invalid category to fail")
	}

	// Batch import with blank-line separation and automatic dedup.
	impRaw, err := d.copyLibraryAPI(ctx, "copiesImport", copyLibraryRequest{
		Category:  "上新",
		Separator: "blank",
		RawText:   "文案甲第一行\n文案甲第二行\n\n文案乙单行内容\n\n文案乙单行内容\n",
	})
	if err != nil {
		t.Fatalf("copiesImport failed: %v", err)
	}
	imp := impRaw.(map[string]any)
	if imp["imported"] != 2 || imp["skipped"] != 1 {
		t.Fatalf("unexpected import counts: %+v", imp)
	}

	// Divider split import.
	divRaw, err := d.copyLibraryAPI(ctx, "copiesImport", copyLibraryRequest{
		Separator: "divider",
		RawText:   "分段一\n\n仍属分段一\n---\n分段二",
	})
	if err != nil {
		t.Fatalf("divider copiesImport failed: %v", err)
	}
	if divRaw.(map[string]any)["imported"] != 2 {
		t.Fatalf("expected 2 divider blocks, got %+v", divRaw)
	}

	// List with category filter and search.
	listRaw, err := d.copyLibraryAPI(ctx, "copiesList", copyLibraryRequest{Category: "上新", Query: "文案甲"})
	if err != nil {
		t.Fatalf("copiesList failed: %v", err)
	}
	list := listRaw.(map[string]any)
	items := list["items"].([]marketingCopy)
	if len(items) != 1 || list["totalAll"] != 5 {
		t.Fatalf("unexpected filtered list: len=%d totalAll=%v", len(items), list["totalAll"])
	}

	// Update existing copy and delete.
	updRaw, err := d.copyLibraryAPI(ctx, "copiesSave", copyLibraryRequest{
		ID:       saved.ID,
		Title:    "更新标题",
		Category: "促活",
		Content:  "更新后的营销文案",
	})
	if err != nil {
		t.Fatalf("update copy failed: %v", err)
	}
	if updRaw.(marketingCopy).Title != "更新标题" || updRaw.(marketingCopy).Category != "促活" {
		t.Fatalf("unexpected updated copy: %+v", updRaw)
	}
	delRaw, err := d.copyLibraryAPI(ctx, "copiesDelete", copyLibraryRequest{IDs: []int64{saved.ID}})
	if err != nil {
		t.Fatalf("delete copy failed: %v", err)
	}
	if delRaw.(map[string]any)["deleted"] != int64(1) || delRaw.(map[string]any)["total"] != 4 {
		t.Fatalf("unexpected delete receipt: %+v", delRaw)
	}
}

func TestTemplateEditConfigCopyPoolRoundTripAndTaskRandomDraw(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	seedOAuthAccount(t, d, "copy-sender@outlook.com", "outlook", "rt-copy")

	// Prepare resource-digest template with 精选内容 bound to copy library ("精选" category).
	source := item{
		Kind:    "template",
		Label:   "精选速递·内容库版",
		Subject: resourceDigestSubject,
		Body:    canonicalResourceDigestHTML,
		Format:  emailHTMLFormat,
	}
	cfg := &templateEditConfig{
		Subject: source.Subject,
		Body:    source.Body,
		Values: map[string]string{
			"产品名称": "MailDesk",
			"期数主题": "本周AI工具整理",
			"访问链接": "https://api.example.org/",
		},
		CopyPools: map[string]string{
			"精选内容": "精选",
		},
	}
	effective := applyCopyPoolsToItem(source, cfg.CopyPools)
	rendered, err := renderStyledStaticTemplate(effective, cfg.Values, nil, false)
	if err != nil {
		t.Fatalf("renderStyledStaticTemplate failed: %v", err)
	}
	if !strings.Contains(rendered.Body, "{{内容库_精选}}") || strings.Contains(rendered.Body, "{{精选内容}}") {
		t.Fatalf("expected rendered body to substitute 精选内容 -> 内容库_精选")
	}

	savedRaw, err := saveRequestWithTemplateConfig(d.db, rendered, nil, "11111111-1111-4111-8111-111111111111", cfg)
	if err != nil {
		t.Fatalf("saveRequestWithTemplateConfig failed: %v", err)
	}
	saved := savedRaw.(item)

	// Reopen templateConfig must restore original 精选内容 placeholder and CopyPools binding.
	reopenRaw, err := readTemplateEditConfig(d.db, saved)
	if err != nil {
		t.Fatalf("readTemplateEditConfig failed: %v", err)
	}
	reopen := reopenRaw.(map[string]any)["config"].(*templateEditConfig)
	if reopen.CopyPools["精选内容"] != "精选" || !strings.Contains(reopen.Body, "{{精选内容}}") {
		t.Fatalf("reopened template config lost CopyPools: %+v", reopen)
	}

	// Add 20 customers.
	var cust strings.Builder
	for i := range 20 {
		fmt.Fprintf(&cust, "copyrcpt%02d@example.org\n", i)
	}
	prevRaw, err := d.customersAPI(ctx, "customersPreview", customerRequest{Text: cust.String(), Format: "txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.customersAPI(ctx, "customersImport", customerRequest{
		Text:       cust.String(),
		Format:     "txt",
		PreviewKey: prevRaw.(customerImportReport).PreviewKey,
	}); err != nil {
		t.Fatal(err)
	}

	// Before adding copies to "精选" category, creating a task must fail cleanly.
	if _, err := d.createTask(ctx, taskRequest{
		Name:                    "空内容库应失败",
		TemplateID:              saved.ID,
		TemplateUpdated:         saved.Updated,
		AutoRecipientParameters: true,
		UseAllAvailableSenders:  true,
		AllCustomers:            true,
		Concurrency:             1,
	}); err == nil || !strings.Contains(err.Error(), "精选") {
		t.Fatalf("expected empty category error, got: %v", err)
	}

	// Add 3 distinct multiline marketing copies under "精选" category (including HTML special chars).
	if _, err := d.copyLibraryAPI(ctx, "copiesImport", copyLibraryRequest{
		Category:  "精选",
		Separator: "divider",
		RawText: "版本A：低延迟接口 <稳定>\n第二行：支持并发调用\n---\n" +
			"版本B：新增多模型聚合\n第二行：按量透明计费\n---\n" +
			"版本C：7x24 技术支持\n第二行：开箱即用 SDK",
	}); err != nil {
		t.Fatalf("copiesImport failed: %v", err)
	}

	// Creating task now succeeds and assigns a frozen random copy to each recipient.
	createdRaw, err := d.createTask(ctx, taskRequest{
		Name:                    "内容库随机文案任务",
		TemplateID:              saved.ID,
		TemplateUpdated:         saved.Updated,
		AutoRecipientParameters: true,
		UseAllAvailableSenders:  true,
		AllCustomers:            true,
		Concurrency:             1,
	})
	if err != nil {
		t.Fatalf("createTask with copy library failed: %v", err)
	}
	task := createdRaw.(taskSummary)
	if task.Total != 20 || !task.AutomaticParameters {
		t.Fatalf("unexpected task summary: %+v", task)
	}

	// Verify rendered mail per recipient has escaped HTML, <br> newlines, zero unfilled tokens, and variety.
	rows, err := d.db.Query("SELECT id, email FROM task_recipients WHERE task_id=?", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	type rcpt struct {
		id    int64
		email string
	}
	var rcpts []rcpt
	for rows.Next() {
		var r rcpt
		if err = rows.Scan(&r.id, &r.email); err != nil {
			t.Fatal(err)
		}
		rcpts = append(rcpts, r)
	}
	rows.Close()

	seenVariants := map[string]int{}
	for _, r := range rcpts {
		mail, err := taskRecipientMail(d.db, task.ID, r.id, r.email, saved, true)
		if err != nil {
			t.Fatalf("taskRecipientMail failed for %s: %v", r.email, err)
		}
		if strings.Contains(mail.Body, "{{") || strings.Contains(mail.Subject, "{{") {
			t.Fatalf("unfilled placeholder remained for %s", r.email)
		}
		if !strings.Contains(mail.Body, "<br>") {
			t.Fatalf("expected multiline copy to render <br> for %s", r.email)
		}
		switch {
		case strings.Contains(mail.Body, "版本A：低延迟接口 &lt;稳定&gt;"):
			seenVariants["A"]++
		case strings.Contains(mail.Body, "版本B：新增多模型聚合"):
			seenVariants["B"]++
		case strings.Contains(mail.Body, "版本C：7x24 技术支持"):
			seenVariants["C"]++
		default:
			t.Fatalf("rendered body did not contain any expected copy variant for %s", r.email)
		}
	}
	if len(seenVariants) < 2 {
		t.Fatalf("expected random draw across variants for 20 recipients, got %+v", seenVariants)
	}

	// Also verify random template pool mode works with the copy-library-bound template.
	poolRaw, err := d.createTask(ctx, taskRequest{
		Name:                   "随机模板池+内容库",
		RandomTemplateMode:     true,
		TemplateIDs:            []int64{saved.ID},
		UseAllAvailableSenders: true,
		AllCustomers:           true,
		Concurrency:            1,
	})
	if err != nil {
		t.Fatalf("random template pool task with copy library failed: %v", err)
	}
	if poolRaw.(taskSummary).Total != 20 {
		t.Fatalf("unexpected random pool total: %+v", poolRaw)
	}
}
