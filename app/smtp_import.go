package main

import (
	"context"
	"errors"
	"strings"
)

func smtpPresetProviderForEmail(sender string) (string, bool) {
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(sender)), "@")
	if !ok || domain == "" {
		return "", false
	}
	switch domain {
	case "163.com":
		return "163", true
	case "126.com":
		return "126", true
	case "qq.com", "foxmail.com":
		return "qq", true
	case "gmail.com", "googlemail.com":
		return "gmail", true
	default:
		return "", false
	}
}

func splitSMTPImportFields(raw string) ([]string, bool) {
	for _, sep := range []string{"----", "——", "—", "|", "\t"} {
		if strings.Contains(raw, sep) {
			parts := strings.Split(raw, sep)
			for i := range parts {
				parts[i] = strings.TrimSpace(parts[i])
			}
			return parts, true
		}
	}
	return nil, false
}

// parseSMTPCredentialRecord parses 2-column ("email<sep>auth_code") or 3-column
// ("email<sep>web_password<sep>auth_code") records for preset SMTP/IMAP
// providers (163, 126, QQ, Foxmail, Gmail). The middle web password column is
// intentionally discarded and never stored or transmitted.
func parseSMTPCredentialRecord(raw string) (smtpConfig, error) {
	fail := errors.New("格式不符：163/126/QQ/Gmail 账号请使用 邮箱—密码—授权码、邮箱----密码----授权码 或 邮箱|授权码")
	if len(raw) > 4096 || strings.ContainsAny(raw, "\r\n\x00") {
		return smtpConfig{}, fail
	}
	fields, ok := splitSMTPImportFields(raw)
	if !ok || (len(fields) != 2 && len(fields) != 3) {
		return smtpConfig{}, fail
	}
	sender := fields[0]
	authCode := fields[len(fields)-1]
	provider, supported := smtpPresetProviderForEmail(sender)
	if !supported {
		return smtpConfig{}, errors.New("仅支持自动识别 163、126、QQ/Foxmail、Gmail 的授权码批量导入")
	}
	return validateSMTP(smtpConfig{
		Provider: provider,
		Sender:   sender,
		Username: sender,
		Password: authCode,
	})
}

func managedSMTP(q smtpConfig) sessionRow {
	cfg := q
	return sessionRow{
		Client:  smtpRegistration,
		Tenant:  smtpRegistration,
		Sender:  cfg.Sender,
		Mode:    "smtp",
		State:   "remembered",
		Content: savedLogin{SMTP: &cfg},
	}
}

// verifySMTPOrIMAP verifies an imported preset SMTP/IMAP account. It checks
// SMTP TLS authentication first (so sending works immediately), and falls back
// to IMAP TLS login if SMTP is unavailable so IMAP-only accounts can still be
// imported for inbox reading.
func (d *desk) verifySMTPOrIMAP(ctx context.Context, q smtpConfig) error {
	smtpErr := d.checkSMTP(ctx, q)
	if smtpErr == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// When an explicit smtpExchange test stub is installed without an IMAP test
	// override, respect the SMTP stub result directly.
	if d.smtpExchange != nil && d.imapHostOverride == "" && d.imapDial == nil {
		return smtpErr
	}
	host, port, sendID, ok := imapServerForSMTP(q)
	if !ok {
		return smtpErr
	}
	cfg := d.buildIMAPConfig(host, port, q.Username, q.Password, "", sendID)
	if imapErr := checkIMAP(ctx, cfg); imapErr == nil {
		return nil
	}
	return smtpErr
}
