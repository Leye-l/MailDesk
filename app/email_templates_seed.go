package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed email_templates/new-group-notice.html
var canonicalNewGroupNoticeHTML string

//go:embed email_templates/new-group-clean.html
var canonicalNewGroupCleanHTML string

//go:embed email_templates/verification-code.html
var canonicalVerificationCodeHTML string

//go:embed email_templates/welcome-onboarding.html
var canonicalWelcomeOnboardingHTML string

//go:embed email_templates/activity-benefit.html
var canonicalActivityBenefitHTML string

//go:embed email_templates/product-update.html
var canonicalProductUpdateHTML string

//go:embed email_templates/account-security.html
var canonicalAccountSecurityHTML string

//go:embed email_templates/customer-revisit.html
var canonicalCustomerRevisitHTML string

//go:embed email_templates/resource-digest.html
var canonicalResourceDigestHTML string

const (
	defaultTemplateAccessLink = ""
	defaultLinkSeedKey        = "default-link-init-v1"

	newGroupNoticeSeedKey    = "new-group-notice-v1"
	newGroupNoticeUpgradeKey = "new-group-notice-v2-random-unsub"
	newGroupNoticeLabel      = "新上分组 · 动效通知"
	newGroupNoticeOldSubject = "🎉 {{产品名称}} 上新通知：全新分组「{{分组名称}}」已上线"
	newGroupNoticeSubject    = "{{产品名称}} {{随机主题词}}：新增「{{分组名称}}」分组"

	newGroupCleanSeedKey = "new-group-clean-v1"
	newGroupCleanLabel   = "新上分组 · 简洁高进箱"
	newGroupCleanSubject = "{{产品名称}} {{随机主题词}}：{{分组名称}}"

	verificationCodeSeedKey    = "verification-code-v1"
	verificationCodeUpgradeKey = "verification-code-v2-access-link"
	verificationCodeLabel      = "验证码 · 参数模板"
	verificationCodeSubject    = "{{产品名称}} · {{验证场景}}验证码：{{6位验证码}}"

	welcomeOnboardingSeedKey = "welcome-onboarding-v1"
	welcomeOnboardingLabel   = "新用户欢迎 · 引导通知"
	welcomeOnboardingSubject = "{{产品名称}} · 欢迎加入，为您准备了快速上手指南"

	activityBenefitSeedKey = "activity-benefit-v1"
	activityBenefitLabel   = "限时活动 · 权益发放"
	activityBenefitSubject = "{{产品名称}} {{随机主题词}}：{{活动名称}}"

	productUpdateSeedKey = "product-update-v1"
	productUpdateLabel   = "版本更新 · 功能上新"
	productUpdateSubject = "{{产品名称}} {{随机主题词}}：{{更新标题}}"

	accountSecuritySeedKey    = "account-security-v1"
	accountSecurityUpgradeKey = "account-security-v2-access-link"
	accountSecurityLabel      = "安全提醒 · 账号异常核验"
	accountSecuritySubject    = "{{产品名称}} · 账号安全提醒（{{6位验证码}}）"

	customerRevisitSeedKey = "customer-revisit-v1"
	customerRevisitLabel   = "老客户回访 · 专属关怀"
	customerRevisitSubject = "{{产品名称}} {{随机主题词}}：近期使用回访"

	resourceDigestSeedKey = "resource-digest-v1"
	resourceDigestLabel   = "精选资源 · 定期速递"
	resourceDigestSubject = "{{产品名称}} {{随机主题词}}：{{期数主题}}"
)

// seedNewGroupNoticeTemplate ensures both the animated and clean high-deliverability
// new-group templates are seeded once per workspace without re-adding deleted ones
// or overwriting user-edited templates.
func seedNewGroupNoticeTemplate(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS seeded_templates(
 key TEXT PRIMARY KEY,
 seeded_at TEXT NOT NULL);`); err != nil {
		return err
	}
	if err := seedOneTemplate(db, newGroupNoticeSeedKey, newGroupNoticeLabel, newGroupNoticeSubject, canonicalNewGroupNoticeHTML); err != nil {
		return err
	}
	if err := upgradeUntouchedNewGroupNotice(db); err != nil {
		return err
	}
	if err := seedOneTemplate(db, newGroupCleanSeedKey, newGroupCleanLabel, newGroupCleanSubject, canonicalNewGroupCleanHTML); err != nil {
		return err
	}
	if err := seedOneTemplate(db, verificationCodeSeedKey, verificationCodeLabel, verificationCodeSubject, canonicalVerificationCodeHTML); err != nil {
		return err
	}
	extras := []struct{ key, label, subject, body string }{
		{welcomeOnboardingSeedKey, welcomeOnboardingLabel, welcomeOnboardingSubject, canonicalWelcomeOnboardingHTML},
		{activityBenefitSeedKey, activityBenefitLabel, activityBenefitSubject, canonicalActivityBenefitHTML},
		{productUpdateSeedKey, productUpdateLabel, productUpdateSubject, canonicalProductUpdateHTML},
		{accountSecuritySeedKey, accountSecurityLabel, accountSecuritySubject, canonicalAccountSecurityHTML},
		{customerRevisitSeedKey, customerRevisitLabel, customerRevisitSubject, canonicalCustomerRevisitHTML},
		{resourceDigestSeedKey, resourceDigestLabel, resourceDigestSubject, canonicalResourceDigestHTML},
	}
	for _, tpl := range extras {
		if err := seedOneTemplate(db, tpl.key, tpl.label, tpl.subject, tpl.body); err != nil {
			return err
		}
	}
	if err := seedDefaultTemplateLink(db); err != nil {
		return err
	}
	if err := upgradeTemplateAccessLink(db, verificationCodeUpgradeKey, verificationCodeLabel, canonicalVerificationCodeHTML); err != nil {
		return err
	}
	if err := upgradeTemplateAccessLink(db, accountSecurityUpgradeKey, accountSecurityLabel, canonicalAccountSecurityHTML); err != nil {
		return err
	}
	return nil
}

func seedDefaultTemplateLink(db *sql.DB) error {
	var done int
	if err := db.QueryRow("SELECT count(*) FROM seeded_templates WHERE key=?", defaultLinkSeedKey).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	var current string
	err := db.QueryRow("SELECT default_link FROM template_defaults WHERE id=1").Scan(&current)
	if err == nil && current == "" && defaultTemplateAccessLink != "" {
		if _, err = db.Exec("UPDATE template_defaults SET default_link=? WHERE id=1", defaultTemplateAccessLink); err != nil {
			return err
		}
	} else if err != nil && err != sql.ErrNoRows {
		return err
	}
	_, err = db.Exec("INSERT OR IGNORE INTO seeded_templates(key,seeded_at) VALUES(?,?)", defaultLinkSeedKey, timestamp())
	return err
}

func upgradeTemplateAccessLink(db *sql.DB, key, label, canonicalHTML string) error {
	var done int
	if err := db.QueryRow("SELECT count(*) FROM seeded_templates WHERE key=?", key).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	var defaultLink string
	_ = db.QueryRow("SELECT default_link FROM template_defaults WHERE id=1").Scan(&defaultLink)
	if defaultLink == "" || !emailHTTPS(defaultLink) {
		defaultLink = defaultTemplateAccessLink
	}
	var id int64
	var subject, updated string
	var blob []byte
	err := db.QueryRow("SELECT id,subject,body,updated FROM items WHERE kind='template' AND label=? AND format=?", label, emailHTMLFormat).
		Scan(&id, &subject, &blob, &updated)
	if err == nil {
		current := item{ID: id, Kind: "template", Label: label, Subject: subject, Format: emailHTMLFormat, Updated: updated}
		body, readErr := readBody(current, blob)
		if readErr == nil && !strings.Contains(body, "{{访问链接}}") && (defaultLink == "" || !strings.Contains(body, defaultLink)) {
			cfg := &templateEditConfig{Subject: subject, Body: canonicalHTML, Values: map[string]string{}}
			var rev string
			var cfgBlob []byte
			if cfgErr := db.QueryRow("SELECT revision,content FROM template_edit_configs WHERE item_id=?", id).Scan(&rev, &cfgBlob); cfgErr == nil && rev == updated {
				if plain, decErr := winProtect(cfgBlob, templateEditConfigContext(id, rev), true); decErr == nil {
					var saved templateEditConfig
					if json.Unmarshal(plain, &saved) == nil {
						cfg.Subject = saved.Subject
						cfg.ProductStyle = saved.ProductStyle
						cfg.CopyPools = saved.CopyPools
						if saved.Values != nil {
							cfg.Values = saved.Values
						}
					}
					clear(plain)
				}
			}
			filled := false
			for _, v := range cfg.Values {
				if strings.TrimSpace(v) != "" {
					filled = true
					break
				}
			}
			if filled && strings.TrimSpace(cfg.Values["访问链接"]) == "" && defaultLink != "" && emailHTTPS(defaultLink) {
				cfg.Values["访问链接"] = defaultLink
			}
			source := item{ID: id, Updated: updated, Kind: "template", Label: label, Subject: cfg.Subject, Body: cfg.Body, Format: emailHTMLFormat}
			effective := applyCopyPoolsToItem(source, cfg.CopyPools)
			if rendered, rErr := renderStyledStaticTemplate(effective, cfg.Values, cfg.ProductStyle, !filled); rErr == nil {
				rendered.ID, rendered.Updated, rendered.Kind, rendered.Label, rendered.Format = id, updated, "template", label, emailHTMLFormat
				_, _ = saveRequestWithTemplateConfig(db, rendered, nil, "", cfg)
			}
		}
	} else if err != nil && err != sql.ErrNoRows {
		return err
	}
	_, err = db.Exec("INSERT OR IGNORE INTO seeded_templates(key,seeded_at) VALUES(?,?)", key, timestamp())
	return err
}

func seedOneTemplate(db *sql.DB, key, label, subject, body string) error {
	var seeded int
	if err := db.QueryRow("SELECT count(*) FROM seeded_templates WHERE key=?", key).Scan(&seeded); err != nil {
		return err
	}
	if seeded > 0 {
		return nil
	}
	var existing int
	if err := db.QueryRow("SELECT count(*) FROM items WHERE kind='template' AND label=?", label).Scan(&existing); err != nil {
		return err
	}
	if existing == 0 {
		tpl := item{Kind: "template", Label: label, Subject: subject, Body: body, Format: emailHTMLFormat}
		cfg := &templateEditConfig{Subject: subject, Body: body, Values: map[string]string{}}
		if _, err := saveRequestWithTemplateConfig(db, tpl, nil, "", cfg); err != nil {
			return err
		}
	}
	_, err := db.Exec("INSERT OR IGNORE INTO seeded_templates(key,seeded_at) VALUES(?,?)", key, timestamp())
	return err
}

func upgradeUntouchedNewGroupNotice(db *sql.DB) error {
	var done int
	if err := db.QueryRow("SELECT count(*) FROM seeded_templates WHERE key=?", newGroupNoticeUpgradeKey).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	var id int64
	var subject, updated string
	err := db.QueryRow("SELECT id,subject,updated FROM items WHERE kind='template' AND label=? AND format=?", newGroupNoticeLabel, emailHTMLFormat).Scan(&id, &subject, &updated)
	if err == nil && subject == newGroupNoticeOldSubject {
		// Only upgrade if the user has not filled custom values yet.
		untouched := true
		var revision string
		var blob []byte
		if cfgErr := db.QueryRow("SELECT revision,content FROM template_edit_configs WHERE item_id=?", id).Scan(&revision, &blob); cfgErr == nil {
			if plain, decErr := winProtect(blob, templateEditConfigContext(id, revision), true); decErr == nil {
				var saved templateEditConfig
				if json.Unmarshal(plain, &saved) == nil && len(saved.Values) > 0 {
					untouched = false
				}
				clear(plain)
			}
		}
		if untouched {
			tpl := item{ID: id, Updated: updated, Kind: "template", Label: newGroupNoticeLabel, Subject: newGroupNoticeSubject, Body: canonicalNewGroupNoticeHTML, Format: emailHTMLFormat}
			cfg := &templateEditConfig{Subject: newGroupNoticeSubject, Body: canonicalNewGroupNoticeHTML, Values: map[string]string{}}
			if _, saveErr := saveRequestWithTemplateConfig(db, tpl, nil, "", cfg); saveErr != nil {
				return saveErr
			}
		}
	} else if err != nil && err != sql.ErrNoRows {
		return err
	}
	_, err = db.Exec("INSERT OR IGNORE INTO seeded_templates(key,seeded_at) VALUES(?,?)", newGroupNoticeUpgradeKey, timestamp())
	return err
}
