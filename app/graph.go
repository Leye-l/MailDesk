package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const sendURL = "https://graph.microsoft.com/v1.0/me/sendMail"

// Accepted log labels. Both transports use HTTP 202 and are treated as
// "accepted" for history and recipient suggestions.
const (
	acceptedLabel        = "Graph 已接受"
	acceptedOutlookLabel = "Outlook 已接受"
	acceptedSMTPLabel    = "SMTP 已接受"
)

type deliveryError struct{ state, message string }

func (e *deliveryError) Error() string { return e.message }

type httpDeliveryError struct {
	base       *deliveryError
	httpStatus int
	code       string
}

func (e *httpDeliveryError) Error() string { return e.base.Error() }
func (e *httpDeliveryError) Unwrap() error { return e.base }

func deliveryState(err error) string {
	if err == nil {
		return "accepted"
	}
	var e *deliveryError
	if errors.As(err, &e) {
		return e.state
	}
	return "unsent"
}

// shouldMarkReauth reports whether a delivery failure means the stored
// credential itself is invalid (e.g. HTTP 401 or SMTP auth failure) rather
// than a temporary/policy HTTP 403 send restriction.
func shouldMarkReauth(err error) bool {
	if deliveryState(err) != "unauthorized" {
		return false
	}
	var he *httpDeliveryError
	if errors.As(err, &he) && he.httpStatus == http.StatusForbidden {
		return false
	}
	return true
}

// shortDeliveryReason returns a concise allowlisted diagnostic tag suitable
// for task recipient messages without echoing untrusted provider payloads.
func shortDeliveryReason(err error) string {
	var he *httpDeliveryError
	if errors.As(err, &he) && he.httpStatus > 0 {
		if he.code != "" {
			return fmt.Sprintf("HTTP %d · %s", he.httpStatus, he.code)
		}
		return fmt.Sprintf("HTTP %d", he.httpStatus)
	}
	switch deliveryState(err) {
	case "unauthorized":
		return "认证未通过"
	case "throttled":
		return "服务商限流"
	default:
		return ""
	}
}

func knownForbiddenThrottleCode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "errorexceededmessagelimit":
		return "ErrorExceededMessageLimit"
	case "errorsubmissionquotaexceeded":
		return "ErrorSubmissionQuotaExceeded"
	case "errorquotaexceeded":
		return "ErrorQuotaExceeded"
	case "errormessagesubmissionblocked":
		return "ErrorMessageSubmissionBlocked"
	case "erroraccountsuspend":
		return "ErrorAccountSuspend"
	case "erroroutboundspam":
		return "ErrorOutboundSpam"
	case "errorthrottled":
		return "ErrorThrottled"
	case "applicationthrottled":
		return "ApplicationThrottled"
	case "mailboxconcurrency":
		return "MailboxConcurrency"
	default:
		return ""
	}
}

func waitSeconds(raw string, now time.Time) int64 {
	raw = strings.TrimSpace(raw)
	if n, err := strconv.ParseUint(raw, 10, 31); err == nil {
		return int64(n)
	}
	until, err := http.ParseTime(raw)
	if err != nil || !until.After(now) {
		return 0
	}
	remaining := until.Sub(now)
	return int64((remaining-1)/time.Second) + 1
}

// Inspect only a known Graph/Outlook machine code, never echo a server response body.
func graphFailure(res *http.Response) error { return restFailure(res, "Graph") }

func restFailure(res *http.Response, label string) error {
	status := res.StatusCode
	if status == http.StatusTooManyRequests {
		wait := "请稍后再试"
		if seconds := waitSeconds(res.Header.Get("Retry-After"), time.Now()); seconds > 0 {
			wait = fmt.Sprintf("微软建议至少等待 %d 秒后再试", seconds)
		}
		return &httpDeliveryError{base: &deliveryError{"throttled", label + " 限流（429）。" + wait + "，不会自动重试。"}, httpStatus: status}
	}
	if status == http.StatusUnauthorized {
		return &httpDeliveryError{base: &deliveryError{"unauthorized", label + " HTTP 401：登录状态已失效，请重新选择发件账号。"}, httpStatus: status}
	}
	if status == http.StatusForbidden {
		var details struct{ Error struct{ Code string } }
		if res.Body != nil {
			_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&details)
		}
		if code := knownForbiddenThrottleCode(details.Error.Code); code != "" {
			return &httpDeliveryError{
				base:       &deliveryError{"throttled", fmt.Sprintf("%s HTTP 403（%s）：触发发信限额或临时风控，本轮跳过，授权保持有效。", label, code)},
				httpStatus: status,
				code:       code,
			}
		}
		return &httpDeliveryError{base: &deliveryError{"unauthorized", label + " HTTP 403：请检查 Mail.Send 委托权限、邮箱许可和组织策略。"}, httpStatus: status}
	}
	if status >= 400 && status < 500 && status != http.StatusRequestTimeout {
		hint := "请检查收件地址、主题和附件后再试。"
		var details struct{ Error struct{ Code string } }
		if res.Body != nil {
			_ = json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&details)
		}
		switch strings.ToLower(details.Error.Code) {
		case "errormailboxnotenabledforrestapi", "mailboxnotenabledforrestapi", "errornonexistentmailbox":
			hint = "该账号没有可用的在线邮箱。请检查 Outlook 邮箱或 Exchange Online 许可。"
		case "errorinvalidrecipients", "errorrecipientnotfound":
			hint = "请确认收件地址拼写正确且邮箱可用。"
		case "errorquotaexceeded", "errormailboxstoreunavailable":
			hint = "请检查发件邮箱容量和服务可用性。"
		case "errormessagesizeexceeded", "errormessagesizelimitexceeded":
			hint = "请减少附件或正文大小。"
		}
		if status == http.StatusRequestEntityTooLarge {
			hint = "邮件过大，请减少附件或正文大小。"
		}
		return &deliveryError{"rejected", fmt.Sprintf("%s HTTP %d：微软未接受邮件。%s", label, status, hint)}
	}
	return &deliveryError{"unknown", fmt.Sprintf("%s HTTP %d：提交结果不明。请先核对微软邮箱的「已发送」，避免重复提交。", label, status)}
}

func submit(ctx context.Context, transport http.RoundTripper, token, to, subject, body string) error {
	return submitMail(ctx, transport, token, item{Recipient: to, Subject: subject, Body: body, Format: "Text"}, nil)
}

func submitMail(ctx context.Context, transport http.RoundTripper, token string, i item, files []attachment) error {
	if token == "" || !address(i.Recipient) || strings.TrimSpace(i.Subject) == "" || !singleLine(i.Subject, 512) || !hasContent(i) || emailHasUnfilledVariables(i) {
		return errors.New("邮件参数不完整")
	}
	if err := checkFiles(files); err != nil {
		return err
	}
	i, err := normalizeContent(i)
	if err != nil {
		return err
	}
	message := map[string]any{
		"subject":      i.Subject,
		"body":         map[string]string{"contentType": mailWireFormat(i.Format), "content": i.Body},
		"toRecipients": []any{map[string]any{"emailAddress": map[string]string{"address": i.Recipient}}},
	}
	if len(files) != 0 {
		parts := make([]map[string]any, 0, len(files))
		for _, file := range files {
			parts = append(parts, map[string]any{
				"@odata.type": "#microsoft.graph.fileAttachment",
				"name":        file.Name, "contentType": fileTypes[extension(file.Name)], "contentBytes": file.Content,
			})
		}
		message["attachments"] = parts
	}
	payload, err := json.Marshal(map[string]any{
		"message":         message,
		"saveToSentItems": true,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	c := http.Client{Transport: transport, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		return &deliveryError{"unknown", "网络异常，提交状态未知。请先核对微软邮箱的「已发送」，避免重复发送。"}
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusAccepted {
		return nil
	}
	return graphFailure(res)
}
