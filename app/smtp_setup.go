package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// This allowlisted metadata never describes a remote service switch as enabled.
// Info reads local evidence only; only an explicit Check performs TLS/AUTH/NOOP.
type smtpSetupStatus struct {
	ID              int64    `json:"id"`
	Sender          string   `json:"sender"`
	AccountUpdated  string   `json:"accountUpdated"`
	Provider        string   `json:"provider"`
	ProviderLabel   string   `json:"providerLabel"`
	Status          string   `json:"status"`
	Configured      bool     `json:"configured"`
	Persisted       bool     `json:"persisted"`
	Transport       string   `json:"transport"`
	Host            string   `json:"host"`
	Port            int      `json:"port"`
	Security        string   `json:"security"`
	LastChecked     string   `json:"lastChecked"`
	CheckedAt       string   `json:"checkedAt"`
	ActionRequired  bool     `json:"actionRequired"`
	ChannelVerified bool     `json:"channelVerified"`
	Message         string   `json:"message"`
	HelpURL         string   `json:"helpURL"`
	Steps           []string `json:"steps"`
}

func smtpSetupPreset(sender string) smtpSetupStatus {
	_, domain, _ := strings.Cut(strings.ToLower(sender), "@")
	r := smtpSetupStatus{Sender: sender, Provider: "custom", ProviderLabel: "其他 / 企业邮箱", Status: "not_configured",
		Transport: "smtp", Port: 465, Security: "tls", ActionRequired: true,
		Message: "尚未配置本机 SMTP。请先在邮箱服务商官方页面确认客户端服务和授权方式，再填写服务器与授权码。",
		Steps:   []string{"在邮箱服务商官方页面确认 SMTP 是否可用及其服务器、端口和连接安全。", "按服务商要求开启客户端服务并生成专用授权码，或使用服务商支持的官方授权方式。", "在本机填写 SMTP 设置并明确确认验证；验证仅检查连接，不发送邮件。"}}
	switch domain {
	case "qq.com", "foxmail.com":
		r.Provider, r.ProviderLabel, r.Host, r.HelpURL = "qq", "QQ / Foxmail 邮箱", "smtp.qq.com", "https://service.mail.qq.com/"
		r.Steps = []string{"打开 QQ 邮箱官方网页版，进入设置 → 账户 → POP3/IMAP/SMTP 等客户端服务。", "按官方页面要求完成验证并开启 SMTP，生成客户端授权码。", "将授权码填入本机 SMTP 设置；不是 QQ 登录密码。"}
	case "gmail.com", "googlemail.com":
		r.Provider, r.ProviderLabel, r.Host, r.HelpURL = "gmail", "Google Gmail 邮箱", "smtp.gmail.com", "https://support.google.com/accounts/answer/185833?hl=zh-Hans"
		r.Steps = []string{"在 Google 账号官方页面开启两步验证。", "如果账号支持应用专用密码，按官方说明生成密码；部分组织或高级保护账号不提供此选项。", "将应用专用密码填入本机 SMTP 设置；不是 Google 登录密码。组织策略需要账号或组织管理员处理。"}
	case "163.com", "126.com":
		r.Provider, r.ProviderLabel, r.Host, r.HelpURL = strings.TrimSuffix(domain, ".com"), "网易 "+strings.TrimSuffix(domain, ".com")+" 邮箱", "smtp."+domain, "https://help.mail.163.com/"
		r.Steps = []string{"打开对应网易邮箱官方网页版，进入设置中的 POP3/SMTP/IMAP 客户端服务。", "按官方要求开启 SMTP 并生成客户端授权码。", "将该邮箱授权码填入本机 SMTP 设置；不是网页登录密码。"}
	case "outlook.com", "hotmail.com", "live.com", "msn.com":
		r.ProviderLabel, r.HelpURL = "Microsoft Outlook 邮箱", "https://support.microsoft.com/en-us/office/pop-imap-and-smtp-settings-for-outlook-com-d088b986-291d-42b8-9564-9c414e2aa040"
		r.Message = "此微软邮箱尚无本机可用授权。优先连接已有的 Microsoft Graph / Outlook 发信通道，不需要开启 SMTP。"
		r.Steps = []string{"使用应用内微软官方登录，或更新该邮箱已获授权的 Refresh Token。", "现有 Graph / Outlook 发信通道不依赖 SMTP；请勿把普通账号密码填入自定义 SMTP。", "若组织确实要求 SMTP OAuth，应由管理员按微软文档配置相应 SMTP.Send 授权；本应用不会修改租户安全策略。"}
	default:
		for _, p := range []struct{ domain, label string }{{"yeah.net", "网易 Yeah 邮箱"}, {"icloud.com", "Apple iCloud 邮箱"}, {"me.com", "Apple iCloud 邮箱"}, {"mac.com", "Apple iCloud 邮箱"}, {"yahoo.com", "Yahoo 邮箱"}, {"sina.com", "新浪邮箱"}, {"sina.cn", "新浪邮箱"}, {"sohu.com", "搜狐邮箱"}, {"aliyun.com", "阿里云邮箱"}, {"139.com", "139 邮箱"}, {"189.cn", "189 邮箱"}} {
			if domain == p.domain {
				r.ProviderLabel = p.label
				break
			}
		}
	}
	return r
}

func (d *desk) smtpSetupInfo(i item) (smtpSetupStatus, error) {
	current, err := d.managedAccount(i)
	if err != nil {
		return smtpSetupStatus{}, err
	}
	r := smtpSetupPreset(current.Sender)
	r.ID, r.AccountUpdated = current.ID, current.Updated
	info, err := d.sessionInfo(current)
	if err != nil {
		return r, err
	}
	r.Persisted = info.Persisted
	if info.Mode != "" && info.Mode != "smtp" {
		row, _, e := d.accountLogin(current)
		if e != nil {
			return r, e
		}
		if row != nil {
			r.Status, r.Transport, r.ActionRequired = "not_required", "graph", false
			r.ChannelVerified = row.Mode == "msal" && len(row.Content.SDK) > 0
			if row.Content.External != nil && (row.Mode == "refresh" || row.Mode == "password") && row.Content.External.Refresh != "" {
				r.ChannelVerified = true
			}
			if row.Content.External != nil && row.Content.External.Transport == "outlook" {
				r.Transport = "outlook"
			}
			r.Message = "此账号已有 " + r.Transport + " 邮件发送通道，不依赖 SMTP，无需开启 SMTP 服务。发信权限及最终提交仍由微软校验。"
			if !r.ChannelVerified {
				r.Message += "当前未保留可续期授权，未在此处验证 Mail.Send 或续期能力。"
			}
			if info.State == "reauth" || info.State == "expired" {
				r.ActionRequired = true
				r.Message += "现有授权需要更新，请在授权管理中处理；开启 SMTP 不会修复此授权。"
			}
			r.Host, r.Port, r.Security, r.Steps = "", 0, "", []string{"保持现有微软发信通道；无需为本程序开启 SMTP 或降低组织安全策略。", "若微软要求交互同意或重新授权，请在授权管理完成官方授权。"}
			return r, nil
		}
	}
	q, _, err := d.smtpLogin(current.Sender)
	if err != nil {
		return r, err
	}
	if q == nil {
		return r, nil
	}
	r.Configured, r.Provider, r.Host, r.Port, r.Security = true, q.Provider, q.Host, q.Port, q.Security
	r.Status, r.ActionRequired = "configured", false
	r.Message = "本机已有 SMTP 配置；尚未进行本次连接检测。历史核对时间不表示持续在线或服务商开关状态。"
	err = d.db.QueryRow("SELECT last_check FROM account_details WHERE account_id=? AND client='smtp:smtp'", current.ID).Scan(&r.LastChecked)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if info.State == "reauth" {
		r.Status, r.ActionRequired = "provider_action_required", true
		r.Message = "上次 SMTP 身份认证未通过。请在官方页面确认客户端服务、授权码及账号策略，再更新本机配置。"
	}
	return r, err
}

func (d *desk) smtpSetupCheck(ctx context.Context, i item) (smtpSetupStatus, error) {
	if err := d.beginAuth(); err != nil {
		return smtpSetupStatus{}, err
	}
	defer d.endAuth()
	if d.stopping != nil {
		child, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(d.stopping, cancel)
		defer stop()
		defer cancel()
		ctx = child
	}
	r, err := d.smtpSetupInfo(i)
	if err != nil || !r.Configured {
		return r, err
	}
	q, id, err := d.smtpLogin(r.Sender)
	if err != nil || q == nil {
		return r, err
	}
	err = d.checkStoredSMTP(ctx, *q, id, r.AccountUpdated)
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	if errors.Is(err, errManagedAccountChanged) {
		return r, err
	}
	if err != nil {
		var failure *deliveryError
		r.Status, r.ActionRequired, r.Message = "check_failed", false, "SMTP 连接检测未通过，未发送邮件。请核对网络、服务器、端口和连接安全后手动重试。"
		if errors.As(err, &failure) && failure.state == "unauthorized" {
			r.Status, r.ActionRequired = "provider_action_required", true
			r.Message = "SMTP 身份认证未通过，未发送邮件。请按官方步骤确认客户端服务并更新专用授权码；程序未修改服务商开关。"
		}
		// Remote errors may contain credentials; only fixed local text is public.
		return r, nil
	}
	r.Status, r.CheckedAt, r.LastChecked, r.ActionRequired = "ready", timestamp(), "", false
	r.LastChecked = r.CheckedAt
	r.Message = "本次 SMTP TLS、身份认证和 NOOP 检测通过，未发送邮件。这是当前连接结果，不代表邮件已送达或永久可用。"
	return r, nil
}

// The revision and the successful/failed-check state publish together. The
// connection result must not mark a concurrently edited/replaced login ready.
func (d *desk) finishSMTPSetupCheck(ctx context.Context, q smtpConfig, id int64, revision string, checkErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var match bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM items WHERE kind='account' AND id=? AND sender=? AND updated=?)", id, q.Sender, revision).Scan(&match); err != nil {
		return err
	}
	if !match {
		return errManagedAccountChanged
	}
	// Account revisions protect edits; credential identity also protects a
	// cleared/replaced session even if its account address was left untouched.
	if row, ok := d.volatile[id]; ok {
		if row.Mode != "smtp" || row.Content.SMTP == nil || *row.Content.SMTP != q {
			return errManagedAccountChanged
		}
	} else {
		var mode string
		var blob []byte
		if err = tx.QueryRowContext(ctx, "SELECT mode,payload FROM auth_sessions WHERE account_id=? AND client='smtp' AND tenant='smtp'", id).Scan(&mode, &blob); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errManagedAccountChanged
			}
			return err
		}
		plain, e := winProtect(blob, loginEntropy(id, smtpRegistration, smtpRegistration, q.Sender), true)
		if e != nil {
			return errManagedAccountChanged
		}
		defer clear(plain)
		var saved savedLogin
		if mode != "smtp" || json.Unmarshal(plain, &saved) != nil || saved.SMTP == nil || *saved.SMTP != q {
			return errManagedAccountChanged
		}
	}
	state := "remembered"
	if checkErr != nil {
		var failure *deliveryError
		if !errors.As(checkErr, &failure) || failure.state != "unauthorized" {
			return checkErr
		}
		state = "reauth"
	}
	if _, err = tx.ExecContext(ctx, "UPDATE auth_sessions SET state=? WHERE account_id=? AND mode='smtp'", state, id); err != nil {
		return err
	}
	if checkErr == nil {
		if _, err = tx.ExecContext(ctx, "INSERT INTO account_details(account_id,client,last_check) VALUES(?,'smtp:smtp',?) ON CONFLICT(account_id) DO UPDATE SET client=excluded.client,last_check=excluded.last_check", id, timestamp()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if row, ok := d.volatile[id]; ok && row.Mode == "smtp" && row.Content.SMTP != nil && sameSMTPServer(q, *row.Content.SMTP) && q.Password == row.Content.SMTP.Password {
		row.State = state
		d.volatile[id] = row
	}
	return checkErr
}
