package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func productStyleFixture() *emailProductStyle {
	return &emailProductStyle{Mode: "gradient", StartColor: "#000000", EndColor: "#ffffff", Direction: "horizontal", FontSize: 24, Bold: true, Align: "center"}
}

func productStyleSource() item {
	return item{Kind: "template", Format: emailHTMLFormat, Label: "渐变合成模板", Subject: "{{产品名称}} · 通知",
		Body: `<!doctype html><html><head><title>{{产品名称}}</title></head><body><h1>{{产品名称}}</h1><p>{{用户名}} {{6位验证码}}</p><p>{{产品名称}}</p></body></html>`}
}

func styledProductFixture(t *testing.T, product string, style *emailProductStyle) (item, *templateEditConfig) {
	t.Helper()
	source := productStyleSource()
	config := &templateEditConfig{Subject: source.Subject, Body: source.Body, Values: map[string]string{"产品名称": product}, ProductStyle: style}
	bound, err := renderStyledStaticTemplate(source, config.Values, style, false)
	if err != nil {
		t.Fatal(err)
	}
	return bound, config
}

func TestEmailProductStyleContextsDirectionsAndEscaping(t *testing.T) {
	source := productStyleSource()
	values := map[string]string{"产品名称": "A&B\n<C>"}
	style := productStyleFixture()
	got, err := renderStyledStaticTemplate(source, values, style, false)
	if err != nil {
		t.Fatal(err)
	}
	prefix := `<h1><span style="display:block;color:#000000;font-size:24px;font-weight:700;text-align:center;line-height:1.5">`
	if !strings.Contains(got.Body, prefix+`<span style="color:#000000">A</span><span style="color:#808080">&amp;</span><span style="color:#ffffff">B</span><br><span style="color:#000000">&lt;</span><span style="color:#808080">C</span><span style="color:#ffffff">&gt;</span></span></h1>`) {
		t.Fatal("gradient output differs from exact compatible span contract", got.Body)
	}
	if got.Subject != "A&B <C> · 通知" || !strings.Contains(got.Body, `<title>A&amp;B &lt;C&gt;</title>`) || !strings.Contains(got.Body, `<p>A&amp;B<br>&lt;C&gt;</p>`) || strings.Count(got.Body, "display:block") != 1 {
		t.Fatal("style leaked to subject/title/footer or lost multiline escaping", got)
	}
	if !strings.Contains(got.Body, "{{用户名}} {{6位验证码}}") || source.Body != productStyleSource().Body || values["产品名称"] != "A&B\n<C>" {
		t.Fatal("styling consumed automatic parameters or mutated source/values")
	}
	for _, check := range []struct{ direction, expected string }{
		{"vertical", `<span style="color:#000000">A</span><span style="color:#000000">B</span><br><span style="color:#ffffff">C</span><span style="color:#ffffff">D</span>`},
		{"diagonal", `<span style="color:#000000">A</span><span style="color:#808080">B</span><br><span style="color:#808080">C</span><span style="color:#ffffff">D</span>`},
	} {
		style.Direction = check.direction
		got, err = renderStyledStaticTemplate(source, map[string]string{"产品名称": "AB\nCD"}, style, false)
		if err != nil || !strings.Contains(got.Body, check.expected) {
			t.Fatal("wrong direction interpolation", check.direction, err, got.Body)
		}
	}
	style.Direction, style.Mode, style.Bold, style.Align = "horizontal", "solid", false, "right"
	got, err = renderStyledStaticTemplate(source, values, style, false)
	if err != nil || !strings.Contains(got.Body, `font-weight:400;text-align:right;line-height:1.5">A&amp;B<br>&lt;C&gt;</span>`) || strings.Contains(got.Body, `<span style="color:`) {
		t.Fatal("solid text should use one visible-color wrapper", err, got.Body)
	}
}

func TestEmailProductStyleUnicodeClustersAndInterpolation(t *testing.T) {
	text := "👨‍👩‍👧‍👦é🇨🇳👍🏽"
	want := []string{"👨‍👩‍👧‍👦", "é", "🇨🇳", "👍🏽"}
	if got := emailProductClusters(text); !reflect.DeepEqual(got, want) {
		t.Fatal("combining, ZWJ, skin or flag sequence split", got)
	}
	got := emailProductStyledText(text, productStyleFixture(), false)
	if strings.Count(got, `<span style="color:`) != len(want) {
		t.Fatal("a rendered span split a Unicode sequence", got)
	}
	for _, cluster := range want {
		if !strings.Contains(got, ">"+cluster+"</span>") {
			t.Fatal("cluster not preserved as one span", cluster)
		}
	}
	for _, check := range []struct {
		a, b string
		t    float64
		want string
	}{
		{"#000000", "#ffffff", 0, "#000000"}, {"#000000", "#ffffff", .5, "#808080"},
		{"#ffffff", "#000000", .5, "#808080"}, {"#001020", "#804080", 1, "#804080"},
	} {
		if got := emailProductInterpolatedColor(check.a, check.b, check.t); got != check.want {
			t.Fatal("RGB round-half-up differs from browser contract", check, got)
		}
	}
	style := productStyleFixture()
	style.Direction = "diagonal"
	if a, b := emailProductStyledText("ABC", style, false), emailProductStyledText("ABC", productStyleFixture(), false); a != b {
		t.Fatal("single-line diagonal should be horizontal")
	}
}

func TestEmailProductStyleRejectsInvalidSchemaAndMissingTarget(t *testing.T) {
	for _, mutate := range []func(*emailProductStyle){
		func(s *emailProductStyle) { s.Mode = "original" }, func(s *emailProductStyle) { s.Mode = "css" },
		func(s *emailProductStyle) { s.StartColor = "red" }, func(s *emailProductStyle) { s.EndColor = "#fff;display:none" },
		func(s *emailProductStyle) { s.Direction = "left;float:right" }, func(s *emailProductStyle) { s.FontSize = 11 },
		func(s *emailProductStyle) { s.FontSize = 49 }, func(s *emailProductStyle) { s.Align = "justify" },
	} {
		style := productStyleFixture()
		mutate(style)
		if _, err := normalizeEmailProductStyle(style); err == nil {
			t.Fatal("invalid style accepted", style)
		}
	}
	style := productStyleFixture()
	style.StartColor, style.EndColor = "#AB12CD", "#00AAFF"
	normalized, err := normalizeEmailProductStyle(style)
	if err != nil || normalized.StartColor != "#ab12cd" || normalized.EndColor != "#00aaff" || style.StartColor != "#AB12CD" {
		t.Fatal("color normalization mutated caller or lost CSS canonical form", err)
	}
	for _, body := range []string{`<html><head><title>{{产品名称}}</title></head><body><p>No product</p></body></html>`, `<p>plain</p>`} {
		source := productStyleSource()
		source.Body = body
		if _, err := renderStyledStaticTemplate(source, map[string]string{"产品名称": "name"}, style, false); err == nil {
			t.Fatal("style silently saved without a visible target", body)
		}
	}
	source := productStyleSource()
	source.Body = `<p title='quoted'>{{产品名称}}</p><p>{{产品名称}}</p>`
	got, err := renderStyledStaticTemplate(source, map[string]string{"产品名称": "fragment"}, style, false)
	if err != nil || strings.Count(got.Body, "display:block") != 1 || !strings.Contains(got.Body, `<p title='quoted'><span`) || !strings.HasSuffix(got.Body, `<p>fragment</p>`) {
		t.Fatal("valid fragment styling failed or original attributes changed", err, got.Body)
	}
	large := productStyleSource()
	large.Subject = "fixed"
	large.Body = "<p>" + strings.Repeat("x", 64000) + "{{产品名称}}</p>"
	if _, err := renderStyledStaticTemplate(large, map[string]string{"产品名称": strings.Repeat("a", 500)}, style, false); err == nil {
		t.Fatal("styled expansion bypassed64KiB body limit")
	}
}

func TestTemplateEditConfigProductStyleRoundTripReplayAndCAS(t *testing.T) {
	d := testDesk(t)
	bound, config := styledProductFixture(t, "第一行\r\n👨‍👩‍👧‍👦 é 🇨🇳", productStyleFixture())
	key := "12345678-5555-4555-8555-123456789abc"
	saved := templateConfigSave(t, d, bound, config, key)
	got, recovered := templateConfigRead(t, d, saved)
	if recovered || got.ProductStyle == nil || !reflect.DeepEqual(got.ProductStyle, config.ProductStyle) || got.Values["产品名称"] != "第一行\n👨‍👩‍👧‍👦 é 🇨🇳" || got.Body != config.Body {
		t.Fatal("canonical configuration lost style/raw source/LF", got)
	}
	var before, after []byte
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&before)
	again := templateConfigSave(t, d, bound, config, key)
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&after)
	if saved.ID != again.ID || saved.Updated != again.Updated || !bytes.Equal(before, after) {
		t.Fatal("exact styled save replay rewrote configuration")
	}
	// A different style yielding the same single-glyph result must still alter
	// save identity because canonical editable configuration is part of the key.
	changed := *config
	style := *config.ProductStyle
	style.Direction = "vertical"
	changed.ProductStyle = &style
	changedBound, err := renderStyledStaticTemplate(item{Kind: "template", Format: emailHTMLFormat, Label: bound.Label, Subject: config.Subject, Body: config.Body}, config.Values, &style, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = saveRequestWithTemplateConfig(d.db, changedBound, nil, key, &changed); err == nil {
		t.Fatal("SaveKey did not bind style changes")
	}
	var seq int
	var name, path string
	if err := d.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	_ = d.db.Close()
	db, err := completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	d.db = db
	t.Cleanup(func() { _ = db.Close() })
	got, _ = templateConfigRead(t, d, saved)
	if got.ProductStyle == nil || got.ProductStyle.Mode != "gradient" {
		t.Fatal("restart lost style")
	}
	changedBound.ID, changedBound.Updated = saved.ID, saved.Updated
	updated := templateConfigSave(t, d, changedBound, &changed, "")
	if updated.ID != saved.ID || updated.Updated == saved.Updated {
		t.Fatal("style edit failed CAS")
	}
	last, _ := templateConfigRead(t, d, updated)
	if last.ProductStyle.Direction != "vertical" {
		t.Fatal("style edit not retained")
	}
	if _, err = readTemplateEditConfig(d.db, saved); err == nil {
		t.Fatal("stale style GET accepted")
	}
	if _, err = saveRequestWithTemplateConfig(d.db, changedBound, nil, "", &changed); err == nil {
		t.Fatal("stale style save accepted")
	}
}

func TestTemplateEditConfigProductStyleRawAndNilCompatibility(t *testing.T) {
	d := testDesk(t)
	source := productStyleSource()
	style := productStyleFixture()
	raw, err := renderStyledStaticTemplate(source, map[string]string{"产品名称": " "}, style, true)
	if err != nil || !strings.Contains(raw.Body, `line-height:1.5">{{产品名称}}</span>`) || strings.Count(raw.Body, "{{产品名称}}") != 3 || strings.Contains(raw.Body, `<span style="color:`) {
		t.Fatal("raw style split or consumed unconfigured token", err, raw.Body)
	}
	config := &templateEditConfig{Subject: source.Subject, Body: source.Body, Values: map[string]string{"产品名称": " "}, ProductStyle: style}
	saved := templateConfigSave(t, d, raw, config, "")
	got, _ := templateConfigRead(t, d, saved)
	if got.ProductStyle == nil || got.Values["产品名称"] != " " || got.Body != source.Body {
		t.Fatal("raw style lost edit state")
	}
	legacy, legacyConfig := templateConfigFixture(t, "legacy")
	jsonConfig, err := json.Marshal(legacyConfig)
	if err != nil || strings.Contains(string(jsonConfig), "ProductStyle") {
		t.Fatal("nil style changed legacy JSON/fingerprint shape", err)
	}
	plain, err := renderStyledStaticTemplate(item{Kind: "template", Format: emailHTMLFormat, Label: legacy.Label, Subject: legacyConfig.Subject, Body: legacyConfig.Body}, legacyConfig.Values, nil, false)
	if err != nil || plain != legacy {
		t.Fatal("nil style changed original rendered item", err)
	}
	legacySaved := templateConfigSave(t, d, legacy, legacyConfig, "")
	read, _ := templateConfigRead(t, d, legacySaved)
	if read.ProductStyle != nil {
		t.Fatal("old template acquired implicit style")
	}
}

func TestTemplateEditConfigProductStyleTaskSnapshotFrozen(t *testing.T) {
	d, request := taskFixture(t, 1, 1)
	bound, config := styledProductFixture(t, "品牌\n第二行", productStyleFixture())
	saved := templateConfigSave(t, d, bound, config, "")
	request.TemplateID, request.TemplateUpdated, request.AutoRecipientParameters = saved.ID, saved.Updated, true
	request.TemplateValues = nil
	snapshot := createTestTask(t, d, request)
	detail, err := d.taskDetail(taskRequest{ID: snapshot.ID})
	if err != nil || !strings.Contains(detail.(map[string]any)["body"].(string), "display:block;color:#000000") {
		t.Fatal("task lost styled rendered body", err)
	}
	style := productStyleFixture()
	style.StartColor = "#123456"
	changedBound, changedConfig := styledProductFixture(t, "后续修改", style)
	changedBound.ID, changedBound.Updated = saved.ID, saved.Updated
	_ = templateConfigSave(t, d, changedBound, changedConfig, "")
	detail, err = d.taskDetail(taskRequest{ID: snapshot.ID})
	body := detail.(map[string]any)["body"].(string)
	if err != nil || !strings.Contains(body, "display:block;color:#000000") || strings.Contains(body, "#123456") || snapshot.State != "draft" {
		t.Fatal("later style edit changed/started frozen task", err)
	}
	var logs int
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if logs != 0 {
		t.Fatal("style test submitted mail")
	}
}
