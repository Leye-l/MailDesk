package main

// Single-account delegated OAuth compatibility. Tokens are opaque: only Microsoft
// validates them. This module never accepts a custom service URL.
//
// Two delegated permission schemes exist for the same mailbox:
//   - Microsoft Graph (User.Read + Mail.Send), used by browser sign-in and by
//     refresh tokens issued to Graph-enabled applications.
//   - Outlook REST (https://outlook.office.com/Mail.Send), used by refresh
//     tokens issued to mail clients such as Thunderbird. Sending then goes
//     through outlook.office.com/api/v2.0/me/sendmail.
//
// Imported records only carry a refresh token; the transport is discovered by
// trying Graph first and then the Outlook REST scope.
import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	graphScopes   = "https://graph.microsoft.com/User.Read https://graph.microsoft.com/Mail.Send offline_access"
	outlookScopes = "https://outlook.office.com/Mail.Send offline_access"
)

type credentialInput struct {
	Mode, Sender, Client, Tenant, AccessToken, RefreshToken, Password string
	LifetimeSeconds                                                   int
	Transport                                                         string
}
type externalSession struct {
	Token, Refresh, Client, Tenant, Sender, Mode string
	Transport                                    string
	Expires                                      time.Time
}

func validSecret(s string) bool {
	return len(s) > 0 && len(s) <= 16384 && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.ContainsAny(s, " \t\r\n")
}
func authHTTP(ctx context.Context, transport http.RoundTripper, req *http.Request, dest any) error {
	c := http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req.WithContext(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("连接微软服务失败，请检查网络后手动重试")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 128*1024+1))
	if err != nil || len(raw) > 128*1024 {
		return errors.New("微软服务响应不完整或过大")
	}
	defer clear(raw)
	if res.StatusCode != http.StatusOK {
		var body struct {
			Error            json.RawMessage
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(raw, &body)
		switch res.StatusCode {
		case 429:
			delay := time.Duration(0)
			if seconds, e := strconv.Atoi(res.Header.Get("Retry-After")); e == nil && seconds > 0 {
				delay = time.Duration(min(seconds, 3600)) * time.Second
			} else if at, e := http.ParseTime(res.Header.Get("Retry-After")); e == nil {
				delay = min(time.Until(at), time.Hour)
			}
			return &authorizationError{message: "微软服务暂时限流，授权保留，稍后重试", retryAfter: delay}
		case 401, 403:
			return &authorizationError{message: "微软拒绝授权，请检查令牌、User.Read 权限、应用和账号", permanent: true}
		}
		if res.StatusCode >= 500 {
			return &authorizationError{message: "微软服务暂时不可用，授权保留，稍后重试"}
		}
		desc := strings.ToLower(body.ErrorDescription + " " + string(body.Error))
		if strings.Contains(desc, "interaction_required") || strings.Contains(desc, "50076") || strings.Contains(desc, "50079") {
			return &authorizationError{message: "微软要求交互验证或多重身份验证，请改用官方网页登录", permanent: true}
		}
		if strings.Contains(desc, "invalid_grant") {
			return &authorizationError{message: "授权已过期、已撤销或不属于此应用，请重新授权", permanent: true}
		}
		if strings.Contains(desc, "invalid_client") || strings.Contains(desc, "700016") {
			return &authorizationError{message: "应用客户端 ID 或桌面公共客户端配置不正确", permanent: true}
		}
		return errors.New("微软未接受本次授权，请核对账号、授权范围和租户配置")
	}
	if json.Unmarshal(raw, dest) != nil {
		return errors.New("微软服务响应格式异常")
	}
	return nil
}

type tokenResponse struct {
	Access  string      `json:"access_token"`
	Refresh string      `json:"refresh_token"`
	Expiry  json.Number `json:"expires_in"`
	Type    string      `json:"token_type"`
	Scope   string      `json:"scope"`
}

// tokenRequest performs one token endpoint exchange and validates the common
// response fields. Errors never embed the server description or the token.
func tokenRequest(ctx context.Context, transport http.RoundTripper, tenant string, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", "https://login.microsoftonline.com/"+tenant+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, errors.New("创建授权请求失败")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var response tokenResponse
	if err = authHTTP(ctx, transport, req, &response); err != nil {
		return tokenResponse{}, err
	}
	seconds, err := strconv.ParseInt(string(response.Expiry), 10, 64)
	if err != nil || seconds < 60 || seconds > 86400 || !validSecret(response.Access) || !strings.EqualFold(response.Type, "Bearer") {
		return tokenResponse{}, errors.New("微软返回的令牌类型或有效时间异常")
	}
	if response.Refresh != "" && !validSecret(response.Refresh) {
		return tokenResponse{}, errors.New("微软返回的续期凭据异常")
	}
	return response, nil
}

func scopeListed(scope, want string) bool {
	for _, v := range strings.Fields(scope) {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func graphScopesGranted(scope string) bool {
	if scope == "" {
		return true
	}
	return (scopeListed(scope, "Mail.Send") || scopeListed(scope, "https://graph.microsoft.com/Mail.Send")) &&
		(scopeListed(scope, "User.Read") || scopeListed(scope, "https://graph.microsoft.com/User.Read"))
}
func outlookScopesGranted(scope string) bool {
	return scope == "" || scopeListed(scope, "https://outlook.office.com/Mail.Send")
}

// Read-only identity checks. They never read inbox content.
func checkGraphIdentity(ctx context.Context, transport http.RoundTripper, token, sender string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://graph.microsoft.com/v1.0/me?$select=id,mail,userPrincipalName", nil)
	if err != nil {
		return errors.New("创建身份核对请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var profile struct{ ID, Mail, UserPrincipalName string }
	if err = authHTTP(ctx, transport, req, &profile); err != nil {
		return err
	}
	if profile.ID == "" || (!strings.EqualFold(profile.Mail, sender) && !strings.EqualFold(profile.UserPrincipalName, sender)) {
		return errors.New("微软返回的账号与发件邮箱不一致，未保存授权")
	}
	return nil
}

func checkOutlookIdentity(ctx context.Context, transport http.RoundTripper, token, sender string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://outlook.office.com/api/v2.0/me?$select=EmailAddress", nil)
	if err != nil {
		return errors.New("创建身份核对请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var profile struct{ EmailAddress string }
	if err = authHTTP(ctx, transport, req, &profile); err != nil {
		return err
	}
	if !strings.EqualFold(profile.EmailAddress, sender) {
		return errors.New("微软返回的账号与发件邮箱不一致，未保存授权")
	}
	return nil
}

func externalIdentity(ctx context.Context, transport http.RoundTripper, q credentialInput) (externalSession, error) {
	var s externalSession
	q.Sender = strings.TrimSpace(q.Sender)
	q.Client = strings.ToLower(strings.TrimSpace(q.Client))
	tenant, err := directory(q.Tenant)
	if err != nil {
		return s, err
	}
	if !address(q.Sender) || !clientID.MatchString(q.Client) {
		return s, errors.New("请填写有效的邮箱地址和应用客户端 ID")
	}
	s = externalSession{Client: q.Client, Tenant: tenant, Sender: q.Sender, Mode: q.Mode, Transport: "graph"}
	switch q.Mode {
	case "access":
		if !validSecret(q.AccessToken) || q.LifetimeSeconds < 60 || q.LifetimeSeconds > 86400 {
			return externalSession{}, errors.New("请填写 Access Token 和剩余有效秒数（60–86400）")
		}
		s.Token = q.AccessToken
		s.Expires = time.Now().Add(time.Duration(q.LifetimeSeconds) * time.Second)
	case "refresh", "password":
		form := url.Values{"client_id": {q.Client}}
		if q.Mode == "refresh" {
			if !validSecret(q.RefreshToken) {
				return externalSession{}, errors.New("请填写有效的 Refresh Token")
			}
			form.Set("grant_type", "refresh_token")
			form.Set("refresh_token", q.RefreshToken)
		} else {
			if tenant == "common" || tenant == "consumers" {
				return externalSession{}, errors.New("Hotmail、Outlook 等个人账号不支持密码直登；组织账号请选择组织租户，或改用官方网页登录")
			}
			if len(q.Password) < 1 || len(q.Password) > 4096 || strings.ContainsRune(q.Password, 0) {
				return externalSession{}, errors.New("请填写组织账号密码")
			}
			form.Set("grant_type", "password")
			form.Set("username", q.Sender)
			form.Set("password", q.Password)
		}
		response, channel := tokenResponse{}, "graph"
		useOutlook := q.Transport == "outlook"
		if useOutlook {
			channel = "outlook"
			form.Set("scope", outlookScopes)
			response, err = tokenRequest(ctx, transport, tenant, form)
			if err == nil && !outlookScopesGranted(response.Scope) {
				err = errors.New("授权缺少 Outlook Mail.Send，请通过官方页面重新同意权限")
			}
		} else {
			form.Set("scope", graphScopes)
			response, err = tokenRequest(ctx, transport, tenant, form)
			if err == nil && !graphScopesGranted(response.Scope) {
				err = errors.New("授权缺少 Mail.Send 或 User.Read，请通过官方页面重新同意权限")
			}
		}
		// Refresh tokens issued to mail clients usually grant Outlook REST
		// scopes instead of Graph. Try that scheme before giving up.
		if err != nil && q.Mode == "refresh" && !useOutlook && q.Transport == "" && ctx.Err() == nil {
			var failure *authorizationError
			if errors.As(err, &failure) && !failure.permanent {
				return externalSession{}, err
			}
			form.Set("scope", outlookScopes)
			alt, altErr := tokenRequest(ctx, transport, tenant, form)
			if altErr == nil && outlookScopesGranted(alt.Scope) {
				response, err, channel = alt, nil, "outlook"
			}
		}
		if err != nil {
			return externalSession{}, err
		}
		s.Transport = channel
		s.Token = response.Access
		s.Refresh = response.Refresh
		if s.Refresh == "" && q.Mode == "refresh" {
			s.Refresh = q.RefreshToken
		}
		seconds, _ := strconv.ParseInt(string(response.Expiry), 10, 64)
		s.Expires = time.Now().Add(time.Duration(seconds) * time.Second)
	default:
		return externalSession{}, errors.New("请选择网页登录、Access Token、Refresh Token 或组织账号密码")
	}
	if s.Transport == "outlook" {
		err = checkOutlookIdentity(ctx, transport, s.Token, q.Sender)
	} else {
		err = checkGraphIdentity(ctx, transport, s.Token, q.Sender)
	}
	if err != nil {
		return externalSession{}, err
	}
	if ctx.Err() != nil {
		return externalSession{}, ctx.Err()
	}
	return s, nil
}

func parseCredentialRecord(raw, tenant string) (credentialInput, error) {
	fail := errors.New("格式应为：邮箱|密码|Refresh Token|客户端 ID（也可使用 ---- 分隔）")
	if len(raw) > 40000 || strings.ContainsAny(raw, "\r\n\x00") {
		return credentialInput{}, fail
	}
	sep := "|"
	if !strings.Contains(raw, sep) {
		sep = "----"
	}
	fields := strings.Split(raw, sep)
	if len(fields) != 4 {
		return credentialInput{}, fail
	}
	sender := strings.TrimSpace(fields[0])
	third, fourth := strings.TrimSpace(fields[2]), strings.TrimSpace(fields[3])
	// The two common orders are identified by an exact UUID position.
	client, refresh := fourth, third
	if clientID.MatchString(third) {
		client, refresh = third, fourth
	}
	if !address(sender) || !clientID.MatchString(client) || !validSecret(refresh) {
		return credentialInput{}, fail
	}
	// The password column is deliberately ignored for a refresh-token connection.
	return credentialInput{Mode: "refresh", Sender: sender, Client: client, Tenant: tenant, RefreshToken: refresh}, nil
}
