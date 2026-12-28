package main

// Outlook REST scanning for accounts whose refresh token was issued to a mail
// client. The delegated scope https://outlook.office.com/Mail.Send allows the
// same sendMail request as Graph, using the v2.0 resource shape.
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const outlookSendURL = "https://outlook.office.com/api/v2.0/me/sendmail"

func submitOutlookMail(ctx context.Context, transport http.RoundTripper, token string, i item, files []attachment) error {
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
		"Subject":      i.Subject,
		"Body":         map[string]string{"ContentType": mailWireFormat(i.Format), "Content": i.Body},
		"ToRecipients": []any{map[string]any{"EmailAddress": map[string]string{"Address": i.Recipient}}},
	}
	if len(files) != 0 {
		parts := make([]map[string]any, 0, len(files))
		for _, file := range files {
			parts = append(parts, map[string]any{
				"@odata.type":  "#Microsoft.OutlookServices.FileAttachment",
				"Name":         file.Name,
				"ContentType":  fileTypes[extension(file.Name)],
				"ContentBytes": base64.StdEncoding.EncodeToString(file.Content),
			})
		}
		message["Attachments"] = parts
	}
	payload, err := json.Marshal(map[string]any{"Message": message, "SaveToSentItems": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, outlookSendURL, bytes.NewReader(payload))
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
	if res.StatusCode == http.StatusAccepted || res.StatusCode == http.StatusOK {
		return nil
	}
	return restFailure(res, "Outlook")
}
