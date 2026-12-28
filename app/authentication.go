package main

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

// The authority host is fixed. A directory can be a well-known selector or
// a tenant UUID, never a URL supplied by the UI.
func directory(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "":
		return "common", nil
	case "common", "consumers", "organizations":
		return v, nil
	}
	if clientID.MatchString(v) {
		return v, nil
	}
	return "", errors.New("请填写正确的目录（租户）ID，或选择对应的帐户类型")
}

func readDirectory(r storeReader) (string, error) {
	var v string
	err := r.QueryRow("SELECT tenant FROM login_options WHERE id=1").Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "common", nil
	}
	if err != nil {
		return "", err
	}
	return directory(v)
}

func appIdentity(id, tenant string) string {
	if tenant == "common" {
		return id
	}
	return id + ":" + tenant
}

func setRegistration(db *sql.DB, app, tenant string) (any, error) {
	if app != "" && !clientID.MatchString(app) {
		return nil, errors.New("请填写正确的应用程序客户端 ID（UUID）")
	}
	if app == "" {
		tenant = "common"
	}
	tenant, err := directory(tenant)
	if err != nil {
		return nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT OR REPLACE INTO settings(id,client) VALUES(1,?)", app); err != nil {
		return nil, err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO login_options(id,tenant) VALUES(1,?)", tenant); err != nil {
		return nil, err
	}
	return map[string]string{"client": app, "tenant": tenant}, tx.Commit()
}

// Show only fixed diagnostics for known errors. Never return the body, codes,
// account data or URLs from an MSAL exception to the browser or a local log.
var aadError = regexp.MustCompile("(?i)AADSTS[0-9]+")

func signInError(err error) error {
	if errors.Is(err, context.Canceled) {
		return errors.New("登录已取消，邮件未提交")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("微软登录超时。请关闭旧登录页，重新登录并在 3 分钟内完成验证")
	}
	switch strings.ToUpper(aadError.FindString(err.Error())) {
	case "AADSTS50011", "AADSTS500113":
		return errors.New("登录回调未配置或不匹配。请在 Entra 的「移动和桌面应用程序」添加 http://localhost")
	case "AADSTS50020", "AADSTS500207", "AADSTS500208", "AADSTS50194":
		return errors.New("账号与应用支持的登录类型不符。请核对帐户类型；单个组织请填写对应的目录（租户）ID")
	case "AADSTS700016", "AADSTS90002":
		return errors.New("未找到应用或目录。请核对应用程序（客户端）ID 和目录（租户）ID")
	case "AADSTS7000218":
		return errors.New("应用未配置为桌面公共客户端。请检查「移动和桌面应用程序」平台设置，无需提供客户端密钥")
	case "AADSTS65001", "AADSTS70011", "AADSTS90094":
		return errors.New("缺少授权。请核对 Mail.Send 委托权限及组织管理员同意设置")
	case "AADSTS65004":
		return errors.New("微软授权已取消，邮件未提交")
	case "AADSTS53003":
		return errors.New("组织的条件访问策略阻止了登录，请按组织要求完成验证")
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "access_denied") {
		return errors.New("微软未授予访问权限。请检查是否取消了授权或需组织管理员同意")
	}
	if strings.Contains(msg, "declined scopes") {
		return errors.New("未获得 Mail.Send 委托权限，请检查应用授权")
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return errors.New("暂时连不上微软登录服务，请检查网络后重新登录")
	}
	return errors.New("登录未完成。请检查微软登录页提示、客户端 ID、帐户类型和 localhost 回调设置")
}

func mailScope(s string) bool {
	return strings.EqualFold(s, "Mail.Send") || strings.EqualFold(s, "https://graph.microsoft.com/Mail.Send")
}

func verifyIdentity(res public.AuthResult, sender string) error {
	if !strings.EqualFold(res.Account.PreferredUsername, sender) {
		return errors.New("微软登录名与发件邮箱不一致，请使用主登录地址。邮件未发送")
	}
	if res.AccessToken == "" || (!res.ExpiresOn.IsZero() && !res.ExpiresOn.After(time.Now())) {
		return errors.New("登录已失效，请重新选择发件账号。邮件未提交")
	}
	for _, scope := range res.DeclinedScopes {
		if mailScope(scope) {
			return errors.New("未获得 Mail.Send 委托权限，请核对微软授权设置")
		}
	}
	for _, scope := range res.GrantedScopes {
		if mailScope(scope) {
			return nil
		}
	}
	return errors.New("登录未包含 Mail.Send 委托权限，请核对微软授权设置")
}
