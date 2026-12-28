package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestParseSMTPCredentialRecord(t *testing.T) {
	validCases := []struct {
		raw      string
		sender   string
		provider string
		host     string
		authCode string
	}{
		{"demo01@163.com—WebPass123!—AuthCodeXYZ163", "demo01@163.com", "163", "smtp.163.com", "AuthCodeXYZ163"},
		{"demo02@163.com——WebPass——AuthCodeDoubleDash", "demo02@163.com", "163", "smtp.163.com", "AuthCodeDoubleDash"},
		{"demo03@126.com----WebPass----AuthCode126", "demo03@126.com", "126", "smtp.126.com", "AuthCode126"},
		{"10001@qq.com|ignored|AuthCodeQQ", "10001@qq.com", "qq", "smtp.qq.com", "AuthCodeQQ"},
		{"user@foxmail.com|AuthCodeFox", "user@foxmail.com", "qq", "smtp.qq.com", "AuthCodeFox"},
		{"user@gmail.com\tAppPasswordGmail", "user@gmail.com", "gmail", "smtp.gmail.com", "AppPasswordGmail"},
	}
	for _, tc := range validCases {
		q, err := parseSMTPCredentialRecord(tc.raw)
		if err != nil {
			t.Fatalf("parseSMTPCredentialRecord(%q) failed: %v", tc.raw, err)
		}
		if q.Sender != tc.sender || q.Provider != tc.provider || q.Host != tc.host || q.Port != 465 || q.Security != "tls" || q.Password != tc.authCode {
			t.Fatalf("unexpected parsed config for %q: %+v", tc.raw, q)
		}
	}

	invalidCases := []string{
		"user@hotmail.com—pw—authcode",
		"user@163.com",
		"user@163.com—pw—code—extra",
		"bad-email—pw—code",
		"user@163.com—pw—",
	}
	for _, raw := range invalidCases {
		if _, err := parseSMTPCredentialRecord(raw); err == nil {
			t.Fatalf("expected error for %q", raw)
		}
	}
}

func TestBatchImportSMTPAndOAuthMixed(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	var smtpChecked []string
	d.smtpExchange = func(ctx context.Context, q smtpConfig, i *item, files []attachment) error {
		smtpChecked = append(smtpChecked, q.Sender+":"+q.Provider+":"+q.Password)
		if q.Password == "BadCode" {
			return &deliveryError{state: "unauthorized", message: "SMTP 身份验证未通过"}
		}
		return nil
	}

	const client = "9e5f94bc-e8a4-4e73-b8be-63364c29d753"
	d.identityTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "login.microsoftonline.com") {
			return jsonHTTPResp(200, map[string]any{
				"access_token": "tok-ms",
				"expires_in":   3600,
				"token_type":   "Bearer",
				"scope":        graphScopes,
			}), nil
		}
		return jsonHTTPResp(200, map[string]any{
			"id":                "id-1",
			"mail":              "msuser@outlook.com",
			"userPrincipalName": "msuser@outlook.com",
		}), nil
	})

	payload := strings.Join([]string{
		"acct1@163.com—WebSecret1—GoodCode163",
		"acct2@126.com|GoodCode126",
		"acct3@163.com—WebSecret3—BadCode",
		"msuser@outlook.com|IgnoredPw|refresh-tok-ms|" + client,
	}, "\n")

	resRaw, err := d.importCredentialsWith(ctx, payload, "common", &credentialImportOptions{
		Remember:       true,
		Group:          "批量测试组",
		UpdateExisting: true,
	})
	if err != nil {
		t.Fatalf("importCredentialsWith failed: %v", err)
	}
	rep := resRaw.(credentialReport)
	if rep.Imported != 3 || rep.Updated != 0 || len(rep.Failed) != 1 || rep.Failed[0].Line != 3 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Verify 163 account was saved as SMTP with auth code (NOT web password).
	cfg, _, err := d.smtpLogin("acct1@163.com")
	if err != nil || cfg == nil || cfg.Provider != "163" || cfg.Password != "GoodCode163" || cfg.Host != "smtp.163.com" {
		t.Fatalf("unexpected stored 163 smtp config: %+v err=%v", cfg, err)
	}
	var label string
	if err := d.db.QueryRow("SELECT label FROM items WHERE kind='account' AND sender='acct1@163.com'").Scan(&label); err != nil || label != "批量测试组" {
		t.Fatalf("expected group 批量测试组, got %q err=%v", label, err)
	}
}

func TestBatchImportSMTPFallbackToIMAP(t *testing.T) {
	d := testDesk(t)
	ctx := context.Background()

	// SMTP fails with 535, but IMAP TLS login succeeds -> account still imports cleanly!
	d.smtpExchange = func(ctx context.Context, q smtpConfig, i *item, files []attachment) error {
		return errors.New("SMTP disabled")
	}
	_, port, roots := startMockTLSIMAPServer(t, "imaponly@163.com", "ImapOnlyCode", "")
	d.imapHostOverride = "127.0.0.1"
	d.imapPortOverride = port
	d.imapRoots = roots

	resRaw, err := d.importCredentialsWith(ctx, "imaponly@163.com—WebPass—ImapOnlyCode", "common", &credentialImportOptions{
		Remember:       true,
		UpdateExisting: true,
	})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	rep := resRaw.(credentialReport)
	if rep.Imported != 1 || len(rep.Failed) != 0 {
		t.Fatalf("expected IMAP fallback import success, got %+v", rep)
	}
}
