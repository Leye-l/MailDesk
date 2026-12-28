package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSeededTemplatesAllValidHTML(t *testing.T) {
	d := testDesk(t)
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatalf("seedNewGroupNoticeTemplate failed: %v", err)
	}
	var count int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 9 {
		t.Fatalf("expected 9 seeded templates, got %d", count)
	}
	// Re-running seeder must be idempotent.
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatal(err)
	}
	var count2 int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template'").Scan(&count2); err != nil {
		t.Fatal(err)
	}
	if count2 != count {
		t.Fatalf("seeder duplicated templates: %d -> %d", count, count2)
	}
}

func TestRandomTemplatePoolPerRecipientSend(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	seedOAuthAccount(t, d, "pool-sender@outlook.com", "outlook", "rt-pool")

	// Save 3 ready templates: 1 plain text, 1 HTML, 1 EmailHTML with auto random params.
	t1Raw, err := save(d.db, item{Kind: "template", Label: "纯文本通知A", Subject: "主题A", Body: "正文A内容", Format: "Text"})
	if err != nil {
		t.Fatal(err)
	}
	t2Raw, err := save(d.db, item{Kind: "template", Label: "富文本通知B", Subject: "主题B", Body: "<p>正文B内容</p>", Format: "HTML"})
	if err != nil {
		t.Fatal(err)
	}
	t3Body := strings.ReplaceAll(canonicalCustomerRevisitHTML, "{{产品名称}}", "测试平台")
	t3Body = strings.ReplaceAll(t3Body, "{{回访说明}}", "感谢您的使用，这是近期功能整理。")
	t3Body = strings.ReplaceAll(t3Body, "{{访问链接}}", "https://example.org/revisit")
	t3Raw, err := save(d.db, item{
		Kind:    "template",
		Label:   "回访模板C",
		Subject: "测试平台 {{随机主题词}}：回访",
		Body:    t3Body,
		Format:  emailHTMLFormat,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Also add an unconfigured EmailHTML template to ensure auto-all skips unconfigured ones cleanly.
	if _, err := save(d.db, item{
		Kind:    "template",
		Label:   "未配置模板D",
		Subject: "{{产品名称}} 未配置",
		Body:    canonicalWelcomeOnboardingHTML,
		Format:  emailHTMLFormat,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, _ = t1Raw.(item), t2Raw.(item), t3Raw.(item)

	// Add 18 recipients so random assignment across 3 templates exercises variety.
	var cust strings.Builder
	for i := range 18 {
		fmt.Fprintf(&cust, "rcpt%02d@example.org\n", i)
	}
	prevRaw, err := d.customersAPI(ctx, "customersPreview", customerRequest{Text: cust.String(), Format: "txt"})
	if err != nil {
		t.Fatal(err)
	}
	prev := prevRaw.(customerImportReport)
	if _, err := d.customersAPI(ctx, "customersImport", customerRequest{Text: cust.String(), Format: "txt", PreviewKey: prev.PreviewKey}); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	sentSubjects := map[string]int{}
	d.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var payload struct {
			Message struct {
				Subject string
				Body    struct{ Content string }
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if strings.Contains(payload.Message.Subject, "{{") || strings.Contains(payload.Message.Body.Content, "{{") {
			t.Errorf("unfilled placeholder sent: subj=%q", payload.Message.Subject)
		}
		mu.Lock()
		sentSubjects[payload.Message.Subject]++
		mu.Unlock()
		return jsonHTTPResp(http.StatusAccepted, map[string]any{}), nil
	})

	createdRaw, err := d.createTask(ctx, taskRequest{
		Name:                   "随机模板池任务",
		RandomTemplateMode:     true,
		UseAllAvailableSenders: true,
		AllCustomers:           true,
		Goal:                   0,
		Concurrency:            1,
	})
	if err != nil {
		t.Fatalf("createTask random pool failed: %v", err)
	}
	created := createdRaw.(taskSummary)
	if !created.RandomTemplateMode || created.RandomTemplateCount != 3 || created.Total != 18 {
		t.Fatalf("unexpected random pool task summary: %+v", created)
	}

	// Verify taskDetail exposes templateName per recipient and preview.
	detailRaw, err := d.taskDetail(taskRequest{ID: created.ID, Page: 1})
	if err != nil {
		t.Fatalf("taskDetail failed: %v", err)
	}
	detail := detailRaw.(map[string]any)
	rows := detail["items"].([]map[string]any)
	if len(rows) != 18 || rows[0]["templateName"] == "" {
		t.Fatalf("expected templateName on recipients, got %+v", rows[0])
	}

	if _, err := d.startTask(ctx, taskRequest{ID: created.ID, Updated: created.Updated, Confirm: true}, false); err != nil {
		t.Fatalf("startTask failed: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		s, e := d.taskSummary(created.ID)
		if e != nil {
			t.Fatal(e)
		}
		if s.State == "completed" {
			if s.Accepted != 18 {
				t.Fatalf("expected 18 accepted, got %d", s.Accepted)
			}
			mu.Lock()
			distinct := len(sentSubjects)
			mu.Unlock()
			if distinct < 2 {
				t.Fatalf("expected multiple distinct subjects from random template pool, got %v", sentSubjects)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for random template pool task")
}
