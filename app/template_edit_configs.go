package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"regexp"
	"strings"
)

//go:embed email_templates/password-reset.html
var canonicalPasswordResetHTML string

// Canonical edit state is independent of the ready-to-use rendered item. Keep
// maps here, not on item: legacy item equality and save fingerprints stay intact.
type templateEditConfig struct {
	Subject      string
	Body         string
	Values       map[string]string
	ProductStyle *emailProductStyle `json:",omitempty"`
	CopyPools    map[string]string  `json:",omitempty"`
}

func initTemplateEditConfigs(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS template_edit_configs(
 item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
 revision TEXT NOT NULL,content BLOB NOT NULL);`)
	return err
}

func templateEditConfigContext(id int64, revision string) string {
	return fmt.Sprintf("MailDesk/template-edit-config/v1/%d/%s", id, revision)
}

func validateTemplateEditConfig(rendered item, config *templateEditConfig) (*templateEditConfig, error) {
	if config == nil || rendered.Kind != "template" || rendered.Format != emailHTMLFormat {
		return nil, errors.New("模板配置仅适用于完整 HTML 邮件模板")
	}
	copy := &templateEditConfig{Subject: config.Subject, Body: config.Body, Values: map[string]string{}}
	var err error
	copy.ProductStyle, err = normalizeEmailProductStyle(config.ProductStyle)
	if err != nil {
		return nil, err
	}
	source := item{Kind: "template", Format: emailHTMLFormat, Label: rendered.Label, Subject: copy.Subject, Body: copy.Body}
	if err := validate(source, false); err != nil {
		return nil, err
	}
	if _, err := normalizeContent(source); err != nil {
		return nil, err
	}
	fields, err := emailTemplateFields(copy.Subject, copy.Body)
	if err != nil {
		return nil, err
	}
	static := map[string]bool{}
	for _, name := range fields {
		if !autoEmailField(name) {
			static[name] = true
		}
	}
	if len(config.CopyPools) > 0 {
		copy.CopyPools = make(map[string]string, len(config.CopyPools))
		for name, rawCat := range config.CopyPools {
			if !static[name] || isEmailURLField(name) {
				return nil, errors.New("内容库绑定仅适用于模板中的静态文本字段，未保存")
			}
			cat := strings.TrimSpace(rawCat)
			if !validCopyCategory(cat) {
				return nil, errors.New("内容库分类名称格式不正确，未保存")
			}
			copy.CopyPools[name] = cat
		}
	}
	filled := false
	for name, value := range config.Values {
		if !static[name] {
			return nil, errors.New("模板配置含未声明字段或自动参数，未保存")
		}
		if _, boundToPool := copy.CopyPools[name]; boundToPool {
			if strings.TrimSpace(value) != "" {
				return nil, errors.New("已绑定内容库的字段不能同时填写手动文本，未保存")
			}
			continue
		}
		copy.Values[name] = emailParameterValue(name, value)
		if strings.TrimSpace(value) != "" {
			filled = true
		}
	}
	effective := applyCopyPoolsToItem(source, copy.CopyPools)
	bound, err := renderStyledStaticTemplate(effective, copy.Values, copy.ProductStyle, !filled)
	if err != nil {
		return nil, err
	}
	if bound.Subject != rendered.Subject || bound.Body != rendered.Body {
		return nil, errors.New("模板源码、参数与保存内容不一致，请重新预览后保存")
	}
	return copy, nil
}

func templateEditConfigWriter(config *templateEditConfig) func(*sql.Tx, item) error {
	return func(tx *sql.Tx, saved item) error {
		plain, err := json.Marshal(config)
		if err != nil {
			return err
		}
		defer clear(plain)
		if len(plain) > 128<<10 {
			return errors.New("模板编辑配置过大，未保存")
		}
		content, err := winProtect(plain, templateEditConfigContext(saved.ID, saved.Updated), false)
		if err != nil {
			return errors.New("模板编辑配置保存失败，原模板保持不变")
		}
		_, err = tx.Exec(`INSERT INTO template_edit_configs(item_id,revision,content) VALUES(?,?,?)
 ON CONFLICT(item_id) DO UPDATE SET revision=excluded.revision,content=excluded.content`, saved.ID, saved.Updated, content)
		return err
	}
}

func readTemplateEditConfig(db *sql.DB, requested item) (any, error) {
	if requested.ID < 1 || requested.Updated == "" {
		return nil, errSaveConflict
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current := item{ID: requested.ID}
	var body []byte
	err = tx.QueryRow(`SELECT kind,subject,body,label,updated,format FROM items WHERE id=? AND kind='template'`, requested.ID).
		Scan(&current.Kind, &current.Subject, &body, &current.Label, &current.Updated, &current.Format)
	if errors.Is(err, sql.ErrNoRows) || err == nil && current.Updated != requested.Updated {
		return nil, errSaveConflict
	}
	if err != nil {
		return nil, err
	}
	current.Body, err = readBody(current, body)
	if err != nil {
		return nil, err
	}
	var revision string
	var protected []byte
	err = tx.QueryRow("SELECT revision,content FROM template_edit_configs WHERE item_id=?", current.ID).Scan(&revision, &protected)
	if err == nil && revision == current.Updated {
		if len(protected) == 0 || len(protected) > 160<<10 {
			return nil, errors.New("模板编辑配置格式异常，未返回旧配置")
		}
		plain, e := winProtect(protected, templateEditConfigContext(current.ID, revision), true)
		if e != nil {
			return nil, errors.New("模板编辑配置读取失败，请使用原Windows用户打开")
		}
		defer clear(plain)
		var config templateEditConfig
		if json.Unmarshal(plain, &config) != nil {
			return nil, errors.New("模板编辑配置格式异常")
		}
		validated, e := validateTemplateEditConfig(current, &config)
		if e != nil {
			return nil, errors.New("模板编辑配置与当前内容不一致，请核对模板")
		}
		return map[string]any{"config": validated, "recovered": false}, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	// An older metadata revision is deliberately ignored. Legacy saves are
	// still supported, but must never resurrect stale canonical source/values.
	config, recovered := recoverPasswordResetConfig(current)
	return map[string]any{"config": config, "recovered": recovered}, nil
}

func emailLF(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// Recover only the exact pinned built-in skeleton. Every repeated static
// variable must decode to one value, then rerender to the entire current body.
// This function never writes metadata; only an explicit subsequent save does.
func recoverPasswordResetConfig(current item) (*templateEditConfig, bool) {
	fallback := &templateEditConfig{Subject: current.Subject, Body: current.Body, Values: map[string]string{}}
	if current.Kind != "template" || current.Format != emailHTMLFormat {
		return fallback, false
	}
	skeleton := emailLF(canonicalPasswordResetHTML)
	body := emailLF(current.Body)
	var pattern strings.Builder
	pattern.WriteString("(?s)^")
	names := []string{}
	last := 0
	for _, pos := range emailTemplateToken.FindAllStringSubmatchIndex(skeleton, -1) {
		name := skeleton[pos[2]:pos[3]]
		if autoEmailField(name) {
			continue
		}
		pattern.WriteString(regexp.QuoteMeta(skeleton[last:pos[0]]))
		pattern.WriteString("(.*?)")
		names = append(names, name)
		last = pos[1]
	}
	pattern.WriteString(regexp.QuoteMeta(skeleton[last:]))
	pattern.WriteString("$")
	match := regexp.MustCompile(pattern.String()).FindStringSubmatch(body)
	if len(match) != len(names)+1 || len(names) == 0 {
		return fallback, false
	}
	values := map[string]string{}
	for n, name := range names {
		capture := match[n+1]
		if emailMultilineField(name) {
			// Only our exact rendered line-break form is reversible. Replace it
			// before entity decoding so a user's literal "<br>" stays text.
			capture = strings.ReplaceAll(capture, "<br>", "\n")
		}
		value := stdhtml.UnescapeString(capture)
		if previous, exists := values[name]; exists && previous != value {
			return fallback, false
		}
		values[name] = value
	}
	subject := current.Subject
	if subject == emailPlainParameter(values["产品名称"])+" · 重置密码" {
		subject = "{{产品名称}} · 重置密码"
	}
	config := &templateEditConfig{Subject: subject, Body: canonicalPasswordResetHTML, Values: values}
	source := current
	source.Subject, source.Body = config.Subject, config.Body
	rendered, err := renderStaticTaskTemplate(source, values, true)
	if err != nil || emailLF(rendered.Body) != body || rendered.Subject != current.Subject {
		return fallback, false
	}
	return config, true
}
