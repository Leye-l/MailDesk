package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"testing"
)

func emailResetFixture(t *testing.T) item {
	t.Helper()
	raw, err := os.ReadFile("email_templates/password-reset.html")
	if err != nil {
		t.Fatal(err)
	}
	return item{Kind: "template", Format: emailHTMLFormat, Label: "密码重置", Subject: "{{产品名称}}：重置密码", Body: string(raw)}
}

func emailResetValues() map[string]string {
	return map[string]string{"产品名称": "合成产品", "用户名": `合成 <用户> & "quoted"`, "6位验证码": "012345", "重置密码链接": "https://example.org/reset?token=synthetic&source=email"}
}

func TestEmailHTMLOriginalLayoutPreservedAndSeparateFromRichHTML(t *testing.T) {
	i := emailResetFixture(t)
	got, err := normalizeContent(i)
	if err != nil || got.Body != i.Body || got.Format != emailHTMLFormat {
		t.Fatal("email source or layout changed", err)
	}
	if !hasContent(got) {
		t.Fatal("original email not recognized as content")
	}
	old := i
	old.Format = "HTML"
	if _, err = normalizeContent(old); err == nil {
		t.Fatal("old rich HTML schema was broadened")
	}
	d := testDesk(t)
	saved, err := save(d.db, i)
	if err != nil {
		t.Fatal("template save failed", err)
	}
	stored := saved.(item)
	rows, err := visibleRows(d.db, action{Item: item{Kind: "template"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(rows)
	if !bytes.Contains(raw, []byte("EmailHTML")) || stored.Body != i.Body {
		t.Fatal("template read lost email format")
	}
}

func TestEmailHTMLRejectsActiveResourcesAndDangerousCSS(t *testing.T) {
	bad := []string{
		`<script>alert(1)</script>`, `<p onclick="alert(1)">x</p>`, `<img src="https://example.org/pixel">`,
		`<img src="data:image/png;base64,AA==">`, `<iframe src="https://example.org"></iframe>`, `<object>x</object>`,
		`<style>body{color:red}</style>`, `<link rel="stylesheet" href="https://example.org/style">`,
		`<svg><a href="https://example.org/">x</a></svg>`, `<meta http-equiv="refresh" content="0;url=https://example.org">`,
		`<base href="https://example.org">`, `<p style="background-image:url(https://example.org/x)">x</p>`,
		`<p style="width:expression(alert(1))">x</p>`, `<p style="behavior:url(x)">x</p>`,
		`<p style="color:r\65 d">x</p>`, `<p style="color:red/*x*/">x</p>`, `<p style="position:fixed">x</p>`,
		`<p style="--custom:red">x</p>`, `<p style="background-image:image-set('https://example.org')">x</p>`,
		`<a href="javascript:alert(1)">x</a>`, `<a href="http://example.org/">x</a>`,
		`<a href="https://user:pass@example.org/">x</a>`, `<a href="https://example.org/%0ax">x</a>`,
		`<a href="https://example.org/%5cx">x</a>`, `<a href="https://example.org/" href="https://other.example/">x</a>`,
		`<!--[if mso]><script>x</script><![endif]-->`, `<p><div>x</p></div>`, `<div style="color:{{产品名称}}">x</div>`,
		`<a href="https://example.org/{{重置密码链接}}">x</a>`, `<a href="{{用户名}}">x</a>`,
	}
	for _, body := range bad {
		if _, err := normalizeContent(item{Kind: "template", Format: emailHTMLFormat, Body: body}); err == nil {
			t.Errorf("unsafe email accepted: %s", body)
		}
	}
	for _, body := range []string{`<table><tr><td style="padding:12px; color:rgb(1,2,3);">Safe</td></tr></table>`, `<div><span style="font-weight:700">Safe</span></div>`} {
		if _, err := normalizeContent(item{Kind: "template", Format: emailHTMLFormat, Body: body}); err != nil {
			t.Error("safe email rejected", err)
		}
	}
}

func TestEmailHTMLVariablesRenderOnceEscapeAndRejectInvalidValues(t *testing.T) {
	i := emailResetFixture(t)
	values := emailResetValues()
	rendered, err := renderEmailTemplate(i, values)
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Subject != "合成产品：重置密码" || rendered.Kind != "draft" || emailHasUnfilledVariables(rendered) ||
		!strings.Contains(rendered.Body, `合成 &lt;用户&gt; &amp; &#34;quoted&#34;`) || !strings.Contains(rendered.Body, `?token=synthetic&amp;source=email`) ||
		!strings.Contains(rendered.Body, "012345") || !strings.Contains(rendered.Body, "linear-gradient") || !strings.Contains(rendered.Body, "<table") {
		t.Fatal("render escaped incorrectly or lost layout")
	}
	for name, mutate := range map[string]func(map[string]string){
		"missing":      func(v map[string]string) { delete(v, "用户名") },
		"extra":        func(v map[string]string) { v["未知字段"] = "x" },
		"empty":        func(v map[string]string) { v["用户名"] = " " },
		"nested":       func(v map[string]string) { v["用户名"] = "{{产品名称}}" },
		"text control": func(v map[string]string) { v["产品名称"] = "x\x00Injected" },
		"bad code":     func(v map[string]string) { v["6位验证码"] = "12345" },
		"unicode code": func(v map[string]string) { v["6位验证码"] = "１２３４５６" },
		"http":         func(v map[string]string) { v["重置密码链接"] = "http://example.org/reset" },
		"userinfo":     func(v map[string]string) { v["重置密码链接"] = "https://user@example.org/reset" },
		"backslash":    func(v map[string]string) { v["重置密码链接"] = `https://example.org\reset` },
		"control":      func(v map[string]string) { v["重置密码链接"] = "https://example.org/%0d%0aX" },
		"space":        func(v map[string]string) { v["重置密码链接"] = "https://example.org/a b" },
	} {
		t.Run(name, func(t *testing.T) {
			v := emailResetValues()
			mutate(v)
			if _, err := renderEmailTemplate(i, v); err == nil {
				t.Fatal("invalid variable accepted")
			}
		})
	}
	for _, text := range []string{"{{}}", "{{ 产品名称 }}", "{{{产品名称}}}", "{{产品名称", "产品名称}}"} {
		if _, err := emailTemplateFields(text, ""); err == nil {
			t.Fatal("invalid placeholder syntax accepted", text)
		}
	}
}

func TestEmailHTMLTaskFreezesRenderedBodyAndValuesFingerprint(t *testing.T) {
	d, q := taskFixture(t, 1, 2)
	i := emailResetFixture(t)
	saved, err := save(d.db, i)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := saved.(item)
	q.TemplateID, q.TemplateUpdated = tmpl.ID, tmpl.Updated
	q.TemplateValues = emailResetValues()
	q.CreateKey = "12345678-1111-4111-8111-123456789abc"
	s := createTestTask(t, d, q)
	if s.State != "draft" {
		t.Fatal("task started instead of saving draft")
	}
	detail, err := d.taskDetail(taskRequest{ID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	fields := detail.(map[string]any)
	body := fields["body"].(string)
	if fields["format"] != emailHTMLFormat || strings.Contains(body, "{{") || !strings.Contains(body, "012345") || !strings.Contains(body, "<table") || s.Subject != "合成产品：重置密码" {
		t.Fatal("task did not freeze server-rendered email")
	}
	q.TemplateValues["6位验证码"] = "987654"
	if _, err = d.createTask(t.Context(), q); err == nil {
		t.Fatal("changed template values replay accepted")
	}
	q.CreateKey, q.TemplateValues = "", nil
	if _, err = d.createTask(t.Context(), q); err == nil {
		t.Fatal("unfilled template created sendable task")
	}
	var logs int
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if logs != 0 {
		t.Fatal("create generated submission records")
	}
}

func TestEmailHTMLWireHTMLAndUnfilledNeverSent(t *testing.T) {
	i, err := renderEmailTemplate(emailResetFixture(t), emailResetValues())
	if err != nil {
		t.Fatal(err)
	}
	i.Sender, i.Recipient = "sender@example.org", "reader@example.org"
	for _, channel := range []string{"graph", "outlook"} {
		t.Run(channel, func(t *testing.T) {
			called := 0
			transport := roundTrip(func(req *http.Request) (*http.Response, error) {
				called++
				var payload map[string]any
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				msgKey, bodyKey, typeKey, contentKey := "message", "body", "contentType", "content"
				if channel == "outlook" {
					msgKey, bodyKey, typeKey, contentKey = "Message", "Body", "ContentType", "Content"
				}
				body := payload[msgKey].(map[string]any)[bodyKey].(map[string]any)
				if body[typeKey] != "HTML" || body[contentKey] != i.Body {
					t.Fatal("wire format/body mismatch", body[typeKey])
				}
				return &http.Response{StatusCode: 202, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
			})
			var submit func(item) error
			if channel == "graph" {
				submit = func(m item) error { return submitMail(context.Background(), transport, "synthetic-only", m, nil) }
			} else {
				submit = func(m item) error {
					return submitOutlookMail(context.Background(), transport, "synthetic-only", m, nil)
				}
			}
			if err := submit(i); err != nil || called != 1 {
				t.Fatal("mock HTML submission failed", called, err)
			}
			unfilled := emailResetFixture(t)
			unfilled.Kind, unfilled.Sender, unfilled.Recipient = "draft", i.Sender, i.Recipient
			if err := submit(unfilled); err == nil || called != 1 {
				t.Fatal("unfilled email reached network")
			}
		})
	}
	raw, err := smtpMessage(i, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || media != "text/html" {
		t.Fatal("SMTP did not use HTML", media, err)
	}
	decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, m.Body))
	if err != nil || !bytes.Contains(decoded, []byte("linear-gradient")) {
		t.Fatal("SMTP lost layout", err)
	}
	unfilled := emailResetFixture(t)
	unfilled.Kind, unfilled.Sender, unfilled.Recipient = "draft", i.Sender, i.Recipient
	if _, err = smtpMessage(unfilled, nil); err == nil {
		t.Fatal("SMTP accepted unfilled template")
	}
	d, _ := taskFixture(t, 1, 1)
	d.auth = nil
	d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error {
		t.Fatal("preview attempted SMTP")
		return errors.New("offline")
	}
	if _, err = previewMessageForUser(d.db, unfilled, nil); err == nil {
		t.Fatal("preview accepted unfilled template")
	}
}

func TestEmailHTMLAnimatedNewGroupTemplateAndSafeStyleSheet(t *testing.T) {
	for _, tc := range []struct {
		file    string
		label   string
		subject string
		wantCSS bool
	}{
		{"email_templates/new-group-notice.html", newGroupNoticeLabel, newGroupNoticeSubject, true},
		{"email_templates/new-group-clean.html", newGroupCleanLabel, newGroupCleanSubject, false},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			tmpl := item{Kind: "template", Format: emailHTMLFormat, Label: tc.label, Subject: tc.subject, Body: string(raw)}
			normalized, err := normalizeContent(tmpl)
			if err != nil {
				t.Fatalf("%s failed normalizeContent: %v", tc.file, err)
			}
			if normalized.Body != tmpl.Body || !hasContent(normalized) {
				t.Fatal("template body changed or not recognized as content")
			}
			vals := map[string]string{
				"产品名称":  "星云助手",
				"用户名":   "member@example.org",
				"随机主题词": "更新同步",
				"随机问候":  "您好，本次为您带来最新的分组上线说明，欢迎按需查阅。",
				"随机结语":  "如有任何建议或问题，欢迎直接回复本邮件与我们交流。",
				"分组名称":  "华东高活跃精选组",
				"分组简介":  "汇聚最新整理的高质量成员分组，分类更清晰。",
				"亮点列表":  "1. 全新结构化分类\n2. 实时同步更新\n3. 点击按钮即刻进入",
				"访问链接":  "https://example.org/groups/east-vip?ref=mail",
			}
			rendered, err := renderEmailTemplate(tmpl, vals)
			if err != nil {
				t.Fatalf("%s failed renderEmailTemplate: %v", tc.file, err)
			}
			if emailHasUnfilledVariables(rendered) || (tc.wantCSS && !strings.Contains(rendered.Body, "@keyframes ribbonFlow")) ||
				!strings.Contains(rendered.Body, "华东高活跃精选组") || !strings.Contains(rendered.Body, "1. 全新结构化分类<br>2. 实时同步更新") ||
				!strings.Contains(rendered.Body, `href="https://example.org/groups/east-vip?ref=mail"`) ||
				!strings.Contains(rendered.Body, "退订") {
				t.Fatalf("rendered template missing expected content or polite unsubscribe")
			}
		})
	}

	// Verify unsafe stylesheets inside <head><style> remain strictly rejected.
	unsafeStyles := []string{
		`<!DOCTYPE html><html><head><style>body{color:red}</style></head><body><p>x</p></body></html>`,
		`<!DOCTYPE html><html><head><style>@import url(https://example.org/a.css);</style></head><body><p>x</p></body></html>`,
		`<!DOCTYPE html><html><head><style>.a{background-image:url(https://example.org/x.png)}</style></head><body><p class="a">x</p></body></html>`,
		`<!DOCTYPE html><html><head><style>.a{position:fixed}</style></head><body><p class="a">x</p></body></html>`,
		`<!DOCTYPE html><html><head><style>.a{color:{{产品名称}}}</style></head><body><p class="a">x</p></body></html>`,
		`<!DOCTYPE html><html><head></head><body><style>.a{opacity:1}</style><p class="a">x</p></body></html>`,
		`<!DOCTYPE html><html><head><style type="text/css">.a{opacity:1}</style></head><body><p class="a">x</p></body></html>`,
	}
	for _, body := range unsafeStyles {
		if _, err := normalizeContent(item{Kind: "template", Format: emailHTMLFormat, Body: body}); err == nil {
			t.Errorf("unsafe stylesheet accepted: %s", body)
		}
	}
}

func TestSeedNewGroupNoticeTemplateOnce(t *testing.T) {
	d := testDesk(t)
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template' AND label=?", newGroupNoticeLabel).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected 1 seeded template, err=%v count=%d", err, count)
	}
	// Running again is a no-op.
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatal(err)
	}
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template' AND label=?", newGroupNoticeLabel).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate template seeded: err=%v count=%d", err, count)
	}
	// Deleting the template does not get re-seeded on next startup.
	if _, err := d.db.Exec("DELETE FROM items WHERE kind='template' AND label=?", newGroupNoticeLabel); err != nil {
		t.Fatal(err)
	}
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatal(err)
	}
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template' AND label=?", newGroupNoticeLabel).Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted template was re-seeded: err=%v count=%d", err, count)
	}
}

func TestPreferencesDefaultLinkPersistenceAndValidation(t *testing.T) {
	d := testDesk(t)
	if err := initPreferences(d.db); err != nil {
		t.Fatal(err)
	}
	p, err := readPreferences(d.db)
	if err != nil || p.DefaultLink != "" {
		t.Fatalf("unexpected initial default link: err=%v p=%+v", err, p)
	}
	saved, err := writePreferences(d.db, preferences{Theme: "light", Motion: 75, Autosave: true, DefaultLink: "  https://api.example.org/  "})
	if err != nil || saved.DefaultLink != "https://api.example.org/" {
		t.Fatalf("failed to save default link: err=%v saved=%+v", err, saved)
	}
	reloaded, err := readPreferences(d.db)
	if err != nil || reloaded.DefaultLink != "https://api.example.org/" {
		t.Fatalf("failed to reload default link: err=%v reloaded=%+v", err, reloaded)
	}
	for _, bad := range []string{"http://api.example.org/", "https://user:pass@example.org/", "javascript:alert(1)", "not-a-url"} {
		if _, err := writePreferences(d.db, preferences{Theme: "light", Motion: 75, Autosave: true, DefaultLink: bad}); err == nil {
			t.Fatalf("invalid default link accepted: %q", bad)
		}
	}
	cleared, err := writePreferences(d.db, preferences{Theme: "light", Motion: 75, Autosave: true, DefaultLink: ""})
	if err != nil || cleared.DefaultLink != "" {
		t.Fatalf("failed to clear default link: err=%v cleared=%+v", err, cleared)
	}
}

func TestTaskRandomVariationsFreezeAndDeliverPerRecipient(t *testing.T) {
	d, q := taskFixture(t, 1, 8)
	saved, err := save(d.db, item{
		Kind:    "template",
		Format:  emailHTMLFormat,
		Label:   newGroupCleanLabel,
		Subject: newGroupCleanSubject,
		Body:    canonicalNewGroupCleanHTML,
	})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := saved.(item)
	q.TemplateID, q.TemplateUpdated = tmpl.ID, tmpl.Updated
	q.AutoRecipientParameters = true
	q.TemplateValues = map[string]string{
		"产品名称": "MailDesk",
		"分组名称": "高频精选组",
		"分组简介": "按使用场景整理的新分组。",
		"亮点列表": "分类清晰\n持续维护",
		"访问链接": "https://api.example.org/",
	}
	s := createTestTask(t, d, q)
	if s.Total != 8 || !s.AutomaticParameters {
		t.Fatalf("unexpected task summary: %+v", s)
	}
	subjects := map[string]bool{}
	bodies := map[string]bool{}
	d.smtpExchange = func(_ context.Context, _ smtpConfig, i *item, _ []attachment) error {
		if strings.Contains(i.Subject+i.Body, "{{") || !strings.Contains(i.Body, "退订") || !strings.Contains(i.Body, i.Recipient) {
			t.Errorf("unfilled or missing unsubscribe/recipient for %s", i.Recipient)
		}
		subjects[i.Subject] = true
		bodies[i.Body] = true
		return nil
	}
	startTestTask(t, d, s, false)
	done := waitTask(t, d, s.ID, "completed")
	if done.Accepted != 8 || len(subjects) < 2 || len(bodies) != 8 {
		t.Fatalf("expected varied subjects and distinct bodies: accepted=%d subjects=%d bodies=%d", done.Accepted, len(subjects), len(bodies))
	}
}

func TestVerificationCodeTemplateRenderSeedAndTaskDelivery(t *testing.T) {
	tmpl := item{
		Kind:    "template",
		Format:  emailHTMLFormat,
		Label:   verificationCodeLabel,
		Subject: verificationCodeSubject,
		Body:    canonicalVerificationCodeHTML,
	}
	normalized, err := normalizeContent(tmpl)
	if err != nil || normalized.Body != tmpl.Body || !hasContent(normalized) {
		t.Fatalf("verification-code.html failed normalizeContent: %v", err)
	}
	rendered, err := renderEmailTemplate(tmpl, map[string]string{
		"产品名称":  "MailDesk",
		"验证场景":  "登录安全验证",
		"有效期":   "10 分钟",
		"访问链接":  "https://api.example.org/",
		"用户名":   "user@example.org",
		"6位验证码": "048291",
	})
	if err != nil {
		t.Fatal(err)
	}
	if emailHasUnfilledVariables(rendered) || rendered.Subject != "MailDesk · 登录安全验证验证码：048291" ||
		!strings.Contains(rendered.Body, "048291") || !strings.Contains(rendered.Body, "10 分钟") ||
		!strings.Contains(rendered.Body, "https://api.example.org/") {
		t.Fatalf("unexpected verification code render: subject=%q", rendered.Subject)
	}

	d, q := taskFixture(t, 1, 2)
	if err := seedNewGroupNoticeTemplate(d.db); err != nil {
		t.Fatal(err)
	}
	var seeded int
	if err := d.db.QueryRow("SELECT count(*) FROM items WHERE kind='template' AND label=?", verificationCodeLabel).Scan(&seeded); err != nil || seeded != 1 {
		t.Fatalf("verification code template not seeded: err=%v count=%d", err, seeded)
	}
	saved, err := save(d.db, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	stored := saved.(item)
	q.TemplateID, q.TemplateUpdated = stored.ID, stored.Updated
	q.AutoRecipientParameters = true
	q.TemplateValues = map[string]string{
		"产品名称": "MailDesk",
		"验证场景": "邮箱绑定验证",
		"有效期":  "15 分钟",
		"访问链接": "https://api.example.org/",
	}
	s := createTestTask(t, d, q)
	codes := map[string]bool{}
	d.smtpExchange = func(_ context.Context, _ smtpConfig, i *item, _ []attachment) error {
		if strings.Contains(i.Subject+i.Body, "{{") || !strings.Contains(i.Body, i.Recipient) {
			t.Errorf("unfilled verification email for %s", i.Recipient)
		}
		codes[i.Subject] = true
		return nil
	}
	startTestTask(t, d, s, false)
	done := waitTask(t, d, s.ID, "completed")
	if done.Accepted != 2 || len(codes) != 2 {
		t.Fatalf("expected 2 distinct verification code deliveries: accepted=%d subjects=%d", done.Accepted, len(codes))
	}
}
