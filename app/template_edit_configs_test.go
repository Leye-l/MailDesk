package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func templateConfigFixture(t *testing.T, product string) (item, *templateEditConfig) {
	t.Helper()
	i := emailResetFixture(t)
	i.Subject = "{{产品名称}} · 重置密码"
	config := &templateEditConfig{Subject: i.Subject, Body: i.Body, Values: map[string]string{
		"产品名称": product, "重置密码链接": "https://example.org/reset?value=synthetic&kind=template",
	}}
	bound, err := renderStaticTaskTemplate(i, config.Values, true)
	if err != nil {
		t.Fatal(err)
	}
	return bound, config
}

func templateConfigSave(t *testing.T, d *desk, i item, config *templateEditConfig, key string) item {
	t.Helper()
	raw, err := d.api(t.Context(), "save", apiRequest{action: action{Item: i}, TemplateConfig: config, SaveKey: key})
	if err != nil {
		t.Fatal(err)
	}
	return raw.(item)
}

func templateConfigRead(t *testing.T, d *desk, i item) (*templateEditConfig, bool) {
	t.Helper()
	raw, err := d.api(t.Context(), "templateConfig", apiRequest{action: action{Item: item{ID: i.ID, Updated: i.Updated}}})
	if err != nil {
		t.Fatal(err)
	}
	result := raw.(map[string]any)
	return result["config"].(*templateEditConfig), result["recovered"].(bool)
}

func TestTemplateEditConfigRoundTripRevisionAndRestart(t *testing.T) {
	d := testDesk(t)
	bound, config := templateConfigFixture(t, "合成产品 & <新版>")
	saved := templateConfigSave(t, d, bound, config, "")
	if saved.Sender != "" || saved.Recipient != "" || strings.Contains(saved.Body, "{{产品名称}}") || !strings.Contains(saved.Body, "{{用户名}}") {
		t.Fatal("item did not retain rendered statics/automatic tokens")
	}
	got, recovered := templateConfigRead(t, d, saved)
	if recovered || !reflect.DeepEqual(got, config) {
		t.Fatal("canonical metadata roundtrip failed", recovered)
	}
	var revision string
	var protected []byte
	if err := d.db.QueryRow("SELECT revision,content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&revision, &protected); err != nil || revision != saved.Updated || bytes.Contains(protected, []byte(config.Body)) || bytes.Contains(protected, []byte(config.Values["产品名称"])) {
		t.Fatal("metadata not protected or revision-bound", err)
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
	got, recovered = templateConfigRead(t, d, saved)
	if recovered || !reflect.DeepEqual(got, config) {
		t.Fatal("reopen lost canonical metadata")
	}
	updatedBound, updatedConfig := templateConfigFixture(t, "再次修改")
	updatedBound.ID, updatedBound.Updated = saved.ID, saved.Updated
	updated := templateConfigSave(t, d, updatedBound, updatedConfig, "")
	if updated.ID != saved.ID || updated.Updated == saved.Updated {
		t.Fatal("same-template edit did not advance CAS revision")
	}
	if _, err = d.api(t.Context(), "templateConfig", apiRequest{action: action{Item: saved}}); err == nil {
		t.Fatal("stale templateConfig request accepted")
	}
	got, _ = templateConfigRead(t, d, updated)
	if !reflect.DeepEqual(got, updatedConfig) {
		t.Fatal("updated values/source lost")
	}
}

func TestTemplateEditConfigSaveKeyBindsCanonicalSourceAndReplaysWithoutRewrite(t *testing.T) {
	d := testDesk(t)
	bound, config := templateConfigFixture(t, "Synthetic")
	key := "12345678-3333-4333-8333-123456789abc"
	saved := templateConfigSave(t, d, bound, config, key)
	var before, after []byte
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&before)
	again := templateConfigSave(t, d, bound, config, key)
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", saved.ID).Scan(&after)
	if again.ID != saved.ID || again.Updated != saved.Updated || !bytes.Equal(before, after) {
		t.Fatal("same-key metadata replay rewrote canonical state")
	}
	// Identical rendered Item, but a different editable subject source: the
	// config must participate in the hash rather than being ignored on replay.
	changed := &templateEditConfig{Subject: bound.Subject, Body: config.Body, Values: config.Values}
	if _, err := d.api(t.Context(), "save", apiRequest{action: action{Item: bound}, TemplateConfig: changed, SaveKey: key}); err == nil {
		t.Fatal("same rendered content with changed canonical config replayed")
	}
	got, _ := templateConfigRead(t, d, saved)
	if !reflect.DeepEqual(got, config) {
		t.Fatal("rejected replay modified config")
	}
}

func TestTemplateEditConfigValidationAndAtomicSQLFailure(t *testing.T) {
	d := testDesk(t)
	bound, config := templateConfigFixture(t, "Original")
	saved := templateConfigSave(t, d, bound, config, "")
	for name, mutate := range map[string]func(*templateEditConfig){
		"partial":         func(c *templateEditConfig) { delete(c.Values, "重置密码链接") },
		"bad URL":         func(c *templateEditConfig) { c.Values["重置密码链接"] = "http://example.org/" },
		"auto override":   func(c *templateEditConfig) { c.Values["用户名"] = "" },
		"unknown":         func(c *templateEditConfig) { c.Values["unknown"] = "" },
		"source mismatch": func(c *templateEditConfig) { c.Body += "<p>New source only</p>" },
	} {
		t.Run(name, func(t *testing.T) {
			copy := &templateEditConfig{Subject: config.Subject, Body: config.Body, Values: map[string]string{}}
			for k, v := range config.Values {
				copy.Values[k] = v
			}
			mutate(copy)
			if _, err := saveRequestWithTemplateConfig(d.db, saved, nil, "", copy); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
	if _, err := d.db.Exec(`CREATE TRIGGER reject_config_update BEFORE UPDATE ON template_edit_configs BEGIN SELECT RAISE(ABORT,'synthetic config write failure'); END`); err != nil {
		t.Fatal(err)
	}
	changedBound, changedConfig := templateConfigFixture(t, "Changed")
	changedBound.ID, changedBound.Updated = saved.ID, saved.Updated
	if _, err := saveRequestWithTemplateConfig(d.db, changedBound, nil, "", changedConfig); err == nil {
		t.Fatal("metadata failure did not fail whole save")
	}
	got, _ := templateConfigRead(t, d, saved)
	if !reflect.DeepEqual(got, config) {
		t.Fatal("partial item or config committed")
	}
	var updated string
	_ = d.db.QueryRow("SELECT updated FROM items WHERE id=?", saved.ID).Scan(&updated)
	if updated != saved.Updated {
		t.Fatal("failed config write advanced item revision")
	}
}

func TestTemplateEditConfigEmptyRawAndLegacyRevisionDoNotReturnStaleValues(t *testing.T) {
	d := testDesk(t)
	source := emailResetFixture(t)
	empty := &templateEditConfig{Subject: source.Subject, Body: source.Body, Values: map[string]string{"产品名称": "   ", "重置密码链接": "\t "}}
	saved := templateConfigSave(t, d, source, empty, "")
	got, recovered := templateConfigRead(t, d, saved)
	if recovered || !reflect.DeepEqual(got, empty) || !strings.Contains(saved.Body, "{{产品名称}}") {
		t.Fatal("all-empty editable raw template lost")
	}
	mixed := &templateEditConfig{Subject: source.Subject, Body: source.Body, Values: map[string]string{"产品名称": "One nonempty value", "重置密码链接": " "}}
	if _, err := saveRequestWithTemplateConfig(d.db, source, nil, "", mixed); err == nil {
		t.Fatal("partially blank static values accepted after one field was filled")
	}
	legacy := saved
	legacy.Subject, legacy.Body = "手工主题", `<div style="padding:8px;">独立自定义正文</div>`
	raw, err := saveRequest(d.db, legacy, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	changed := raw.(item)
	got, recovered = templateConfigRead(t, d, changed)
	if recovered || got.Subject != changed.Subject || got.Body != changed.Body || got.Values == nil || len(got.Values) != 0 {
		t.Fatal("stale canonical metadata resurrected after legacy save")
	}
	if _, err := d.db.Exec("DELETE FROM items WHERE id=?", changed.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM template_edit_configs").Scan(&count)
	if count != 0 {
		t.Fatal("config did not cascade with deleted item")
	}
}

func TestTemplateEditConfigExactLegacyRecoveryIsReadOnlyAndConservative(t *testing.T) {
	d := testDesk(t)
	bound, expected := templateConfigFixture(t, `产品 & "Quoted"`)
	bound.Body = emailLF(bound.Body)
	raw, err := save(d.db, bound)
	if err != nil {
		t.Fatal(err)
	}
	saved := raw.(item)
	got, recovered := templateConfigRead(t, d, saved)
	if !recovered || !reflect.DeepEqual(got.Values, expected.Values) || got.Subject != "{{产品名称}} · 重置密码" || emailLF(got.Body) != emailLF(expected.Body) {
		t.Fatal("exact legacy skeleton was not recovered")
	}
	var count int
	_ = d.db.QueryRow("SELECT count(*) FROM template_edit_configs").Scan(&count)
	if count != 0 {
		t.Fatal("read-only legacy recovery wrote metadata")
	}
	custom := saved
	custom.ID, custom.Updated, custom.Subject = 0, "", "自定义主题不可推测"
	raw, err = save(d.db, custom)
	if err != nil {
		t.Fatal(err)
	}
	got, recovered = templateConfigRead(t, d, raw.(item))
	if !recovered || got.Subject != custom.Subject {
		t.Fatal("custom subject was incorrectly replaced")
	}
	mismatch := bound
	mismatch.ID, mismatch.Updated = 0, ""
	mismatch.Body = strings.Replace(mismatch.Body, "All rights reserved.", "Edited footer.", 1)
	raw, err = save(d.db, mismatch)
	if err != nil {
		t.Fatal(err)
	}
	got, recovered = templateConfigRead(t, d, raw.(item))
	if recovered || got.Body != mismatch.Body || len(got.Values) != 0 {
		t.Fatal("nonmatching legacy template was replaced by builtin source")
	}
	inconsistent := bound
	inconsistent.ID, inconsistent.Updated = 0, ""
	inconsistent.Body = strings.Replace(inconsistent.Body, "产品 &amp; &#34;Quoted&#34;", "Different brand", 1)
	if _, ok := recoverPasswordResetConfig(inconsistent); ok {
		t.Fatal("inconsistent repeated static values recovered")
	}
}

func TestTemplateEditConfigTaskUsesRenderedItemNotMutableCanonicalMetadata(t *testing.T) {
	d, q := taskFixture(t, 1, 2)
	bound, config := templateConfigFixture(t, "Frozen version")
	saved := templateConfigSave(t, d, bound, config, "")
	q.TemplateID, q.TemplateUpdated, q.AutoRecipientParameters = saved.ID, saved.Updated, true
	q.TemplateValues = nil
	first := createTestTask(t, d, q)
	detail, err := d.taskDetail(taskRequest{ID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(detail)
	changedBound, changedConfig := templateConfigFixture(t, "Future version")
	changedBound.ID, changedBound.Updated = saved.ID, saved.Updated
	changed := templateConfigSave(t, d, changedBound, changedConfig, "")
	detail, err = d.taskDetail(taskRequest{ID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(detail)
	if !bytes.Equal(before, after) {
		t.Fatal("editing canonical template mutated frozen task")
	}
	q.TemplateUpdated = changed.Updated
	second := createTestTask(t, d, q)
	detail, err = d.taskDetail(taskRequest{ID: second.ID})
	if err != nil || !strings.Contains(detail.(map[string]any)["body"].(string), "Future version") {
		t.Fatal("new task did not use rendered current item", err)
	}
	var logs int
	_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='log'").Scan(&logs)
	if logs != 0 {
		t.Fatal("template config operation sent email")
	}
}

func TestTemplateEditConfigRejectsWrongRevisionBoundBlob(t *testing.T) {
	d := testDesk(t)
	bound, config := templateConfigFixture(t, "Synthetic")
	a := templateConfigSave(t, d, bound, config, "")
	b := templateConfigSave(t, d, bound, config, "")
	var blob []byte
	_ = d.db.QueryRow("SELECT content FROM template_edit_configs WHERE item_id=?", a.ID).Scan(&blob)
	if _, err := d.db.Exec("UPDATE template_edit_configs SET content=? WHERE item_id=?", blob, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := readTemplateEditConfig(d.db, b); err == nil {
		t.Fatal("metadata copied from different item was accepted")
	}
	if _, err := readTemplateEditConfig(d.db, item{ID: a.ID}); err == nil {
		t.Fatal("revisionless config request accepted")
	}
	var row sql.NullString
	_ = d.db.QueryRow("SELECT revision FROM template_edit_configs WHERE item_id=?", a.ID).Scan(&row)
	if row.String != a.Updated {
		t.Fatal("rejected read changed metadata")
	}
}
