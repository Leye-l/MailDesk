package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestEmailMultilineRenderContextsAndEscaping(t *testing.T) {
	source := item{Kind: "template", Format: emailHTMLFormat,
		Subject: "{{产品名称}} · {{说明}}",
		Body:    `<!DOCTYPE html><html><head><title>{{产品名称}}|{{说明}}</title></head><body><p>{{产品名称}}|{{说明}}</p><a href="{{重置密码链接}}">{{重置密码链接}}</a></body></html>`}
	values := map[string]string{
		"产品名称": " First\r\n\r\nSecond & <tag> ", "说明": "一\r二\n三", "重置密码链接": "https://example.org/reset?a=1&b=2",
	}
	got, err := renderEmailTemplate(source, values)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != " First Second & <tag>  · 一 二 三" {
		t.Fatal("subject did not fold consecutive LF without trimming original spaces", got.Subject)
	}
	wantBody := `<!DOCTYPE html><html><head><title> First Second &amp; &lt;tag&gt; |一 二 三</title></head><body><p> First<br><br>Second &amp; &lt;tag&gt; |一<br>二<br>三</p><a href="https://example.org/reset?a=1&amp;b=2">https://example.org/reset?a=1&amp;b=2</a></body></html>`
	if got.Body != wantBody {
		t.Fatal("raw source/context-aware line rendering mismatch", got.Body)
	}
	if values["说明"] != "一\r二\n三" || strings.Contains(got.Subject, "\r") || strings.Contains(got.Subject, "\n") {
		t.Fatal("renderer mutated caller input or created a multiline header")
	}
	// The original line ending and attribute quoting of the template itself are
	// intentionally not normalized or reserialized.
	source.Subject = "固定主题"
	source.Body = "<p title='原属性'>\r\n{{说明}}\r\n</p>"
	got, err = renderEmailTemplate(source, map[string]string{"说明": "A\nB"})
	if err != nil || got.Body != "<p title='原属性'>\r\nA<br>B\r\n</p>" {
		t.Fatal("source layout was changed by multiline rendering", err, got.Body)
	}
}

func TestEmailMultilineRejectsInvalidContextsAndHeaderControls(t *testing.T) {
	for name, body := range map[string]string{
		"title attribute": `<p title="{{产品名称}}">text</p>`,
		"style attribute": `<p style="color:{{产品名称}}">text</p>`,
		"URL fragment":    `<a href="https://example.org/{{产品名称}}">text</a>`,
		"comment":         `<!--{{产品名称}}--><p>text</p>`,
		"script":          `<script>{{产品名称}}</script>`,
		"style":           `<style>{{产品名称}}</style>`,
		"textarea":        `<textarea>{{产品名称}}</textarea>`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := renderEmailTemplate(item{Kind: "template", Format: emailHTMLFormat, Subject: "fixed", Body: body}, map[string]string{"产品名称": "A\nB"})
			if err == nil {
				t.Fatal("unsupported parameter context accepted")
			}
		})
	}
	for name, value := range map[string]string{"用户名": "name\nBcc:reader@example.org", "6位验证码": "123\n456", "重置密码链接": "https://example.org/\nreset"} {
		t.Run(name, func(t *testing.T) {
			_, err := renderEmailTemplate(item{Kind: "template", Format: emailHTMLFormat, Subject: "fixed", Body: "<p>{{" + name + "}}</p>"}, map[string]string{name: value})
			if err == nil {
				t.Fatal("single-line parameter accepted newline")
			}
		})
	}
	for _, value := range []string{"A\x00B", "A\tB", "A\x7fB", "A\u0085B", "\r\n", "A{{nested}}B"} {
		if _, err := renderEmailTemplate(item{Kind: "template", Format: emailHTMLFormat, Subject: "fixed", Body: "<p>{{说明}}</p>"}, map[string]string{"说明": value}); err == nil {
			t.Fatal("invalid multiline value accepted", value)
		}
	}
	for _, subject := range []string{"fixed\r\nBcc:reader@example.org", "fixed\n{{说明}}", "fixed\x00"} {
		if _, err := renderEmailTemplate(item{Kind: "template", Format: emailHTMLFormat, Subject: subject, Body: "<p>{{说明}}</p>"}, map[string]string{"说明": "valid\ntext"}); err == nil {
			t.Fatal("source subject header control accepted")
		}
	}
	got, err := renderEmailTemplate(item{Kind: "template", Format: emailHTMLFormat, Subject: "{{说明}}", Body: "<p>{{说明}}</p>"}, map[string]string{"说明": "A\r\nBcc:reader@example.org"})
	if err != nil || got.Subject != "A Bcc:reader@example.org" || !singleLine(got.Subject, 512) {
		t.Fatal("parameter text introduced a second header", err)
	}
}

func TestEmailMultilineCapacityAndRenderedLimits(t *testing.T) {
	for _, test := range []struct {
		name  string
		max   int
		value string
	}{
		{"产品名称", 500, "😀"}, {"说明", 2000, "😀"},
	} {
		source := item{Kind: "template", Format: emailHTMLFormat, Subject: "fixed", Body: "<p>{{" + test.name + "}}</p>"}
		if _, err := renderEmailTemplate(source, map[string]string{test.name: strings.Repeat(test.value, test.max)}); err != nil {
			t.Fatal("maximum multiline field rejected", test.name, err)
		}
		if _, err := renderEmailTemplate(source, map[string]string{test.name: strings.Repeat(test.value, test.max+1)}); err == nil {
			t.Fatal("overlong multiline field accepted", test.name)
		}
	}
	source := item{Kind: "template", Format: emailHTMLFormat, Subject: "{{说明}}", Body: "<p>{{说明}}</p>"}
	if _, err := renderEmailTemplate(source, map[string]string{"说明": strings.Repeat("a", 512)}); err != nil {
		t.Fatal("512-byte rendered subject rejected", err)
	}
	if _, err := renderEmailTemplate(source, map[string]string{"说明": strings.Repeat("a", 513)}); err == nil {
		t.Fatal("513-byte rendered subject accepted")
	}
	source.Subject = "fixed"
	source.Body = "<p>" + strings.Repeat("{{说明}}", 20) + "</p>"
	if _, err := renderEmailTemplate(source, map[string]string{"说明": strings.Repeat("&", 2000)}); err == nil {
		t.Fatal("escaped and repeated rendered body over64KiB accepted")
	}
}

func TestTemplateEditConfigMultilineRoundTripReplayAndReopen(t *testing.T) {
	d := testDesk(t)
	bound, config := templateConfigFixture(t, "第一行\r\n\r\n第二行 & <新版>\r第三行")
	key := "12345678-4444-4444-8444-123456789abc"
	saved := templateConfigSave(t, d, bound, config, key)
	if !strings.Contains(saved.Body, "第一行<br><br>第二行 &amp; &lt;新版&gt;<br>第三行") || saved.Subject != "第一行 第二行 & <新版> 第三行 · 重置密码" || !strings.Contains(saved.Body, "{{用户名}}") || !strings.Contains(saved.Body, "{{6位验证码}}") {
		t.Fatal("multiline configured item did not preserve layout and automatic fields")
	}
	got, recovered := templateConfigRead(t, d, saved)
	if recovered || got.Values["产品名称"] != "第一行\n\n第二行 & <新版>\n第三行" || got.Body != config.Body || got.Subject != config.Subject {
		t.Fatal("canonical multiline configuration was not normalized once")
	}
	var before, after []byte
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&before)
	again := templateConfigSave(t, d, bound, config, key)
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&after)
	if again.ID != saved.ID || again.Updated != saved.Updated || !bytes.Equal(before, after) {
		t.Fatal("multiline exact-key replay changed metadata")
	}
	var seq int
	var name, path string
	if err := d.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	if err := d.db.Close(); err != nil {
		t.Fatal(err)
	}
	newDB, err := completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	d.db = newDB
	t.Cleanup(func() { _ = newDB.Close() })
	got, _ = templateConfigRead(t, d, saved)
	if got.Values["产品名称"] != "第一行\n\n第二行 & <新版>\n第三行" {
		t.Fatal("restarting lost editable multiline values")
	}
	got.Values["产品名称"] = "修改后\n第四行"
	updatedBound, err := renderStaticTaskTemplate(item{ID: saved.ID, Updated: saved.Updated, Kind: "template", Format: emailHTMLFormat, Label: saved.Label, Subject: got.Subject, Body: got.Body}, got.Values, true)
	if err != nil {
		t.Fatal(err)
	}
	updated := templateConfigSave(t, d, updatedBound, got, "")
	if updated.ID != saved.ID || updated.Updated == saved.Updated {
		t.Fatal("multiline edit did not preserve ID/advance CAS")
	}
	last, _ := templateConfigRead(t, d, updated)
	if last.Values["产品名称"] != "修改后\n第四行" {
		t.Fatal("second reopen lost multiline edit")
	}
	if _, err := readTemplateEditConfig(d.db, saved); err == nil {
		t.Fatal("stale multiline revision accepted")
	}
	var tasks, logs int
	_ = d.db.QueryRow("SELECT count(*) FROM mail_tasks").Scan(&tasks)
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if tasks != 0 || logs != 0 {
		t.Fatal("template-only multiline edits created task/mail")
	}
}

func TestTemplateEditConfigMultilineTaskSnapshotRemainsFrozen(t *testing.T) {
	d, q := taskFixture(t, 1, 1)
	bound, config := templateConfigFixture(t, "第一行\n第二行")
	saved := templateConfigSave(t, d, bound, config, "")
	q.TemplateID, q.TemplateUpdated, q.AutoRecipientParameters = saved.ID, saved.Updated, true
	q.TemplateValues = nil
	snapshot := createTestTask(t, d, q)
	detail, err := d.taskDetail(taskRequest{ID: snapshot.ID})
	if err != nil || !strings.Contains(detail.(map[string]any)["body"].(string), "第一行<br>第二行") {
		t.Fatal("task lost multiline rendered template", err)
	}
	changedBound, changedConfig := templateConfigFixture(t, "后续修改\n另一个版本")
	changedBound.ID, changedBound.Updated = saved.ID, saved.Updated
	_ = templateConfigSave(t, d, changedBound, changedConfig, "")
	frozen, err := d.taskDetail(taskRequest{ID: snapshot.ID})
	if err != nil || !strings.Contains(frozen.(map[string]any)["body"].(string), "第一行<br>第二行") || strings.Contains(frozen.(map[string]any)["body"].(string), "后续修改") {
		t.Fatal("future edits changed frozen multiline task", err)
	}
	if snapshot.State != "draft" {
		t.Fatal("synthetic task started sending")
	}
	var logs int
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if logs != 0 {
		t.Fatal("multiline snapshot test generated outgoing mail")
	}
}

func TestTemplateEditConfigMultilineLegacyExactRecoveryReadOnly(t *testing.T) {
	d := testDesk(t)
	bound, expected := templateConfigFixture(t, "第一行\n<br> & <literal>\n第三行")
	// Simulate an old content-only import: it has no editConfig metadata.
	raw, err := save(d.db, bound)
	if err != nil {
		t.Fatal(err)
	}
	saved := raw.(item)
	got, recovered := templateConfigRead(t, d, saved)
	if !recovered || got.Values["产品名称"] != expected.Values["产品名称"] || got.Subject != "{{产品名称}} · 重置密码" || got.Body != expected.Body {
		t.Fatal("exact multiline recovery lost LF, literal tag text or canonical subject")
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM template_edit_configs").Scan(&count)
	if count != 0 {
		t.Fatal("legacy recovery wrote metadata without explicit save")
	}
	for _, body := range []string{
		strings.Replace(bound.Body, "<br>", "<br/>", 1),
		strings.Replace(bound.Body, "第一行", "不一致", 1),
		strings.Replace(bound.Body, "All rights reserved.", "Custom footer", 1),
	} {
		candidate := bound
		candidate.Body = body
		fallback, ok := recoverPasswordResetConfig(candidate)
		if ok || fallback.Body != body || len(fallback.Values) != 0 {
			t.Fatal("noncanonical or inconsistent multiline source was guessed")
		}
	}
}
