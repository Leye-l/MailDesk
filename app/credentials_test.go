package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Fixtures for the four-column account format. No network is used: every
// token, profile and send request goes through the injected transport.

func jsonHTTP(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestParseCredentialRecord(t *testing.T) {
	const client = "9e5f94bc-e8a4-4e73-b8be-63364c29d753"
	const token = "M.C513_SN1.0.U.MsaArtifacts-abc$def"
	for _, raw := range []string{
		" User@Hotmail.com | pw | " + token + " | " + client + " ",
		"User@Hotmail.com----pw----" + client + "----" + token,
	} {
		q, err := parseCredentialRecord(raw, "common")
		if err != nil || q.Mode != "refresh" || q.Sender != "User@Hotmail.com" || q.Client != client ||
			q.RefreshToken != token || q.Tenant != "common" {
			t.Fatalf("unexpected parse %q: %+v %v", raw, q, err)
		}
	}
	for _, raw := range []string{
		"User@Hotmail.com|pw|" + token,
		"bad|pw|" + token + "|" + client,
		"User@Hotmail.com|pw|x y|" + client,
		"User@Hotmail.com|pw|" + token + "|not-a-uuid",
		"User@Hotmail.com|pw|" + token + "|" + client + "|extra",
	} {
		if _, err := parseCredentialRecord(raw, "common"); err == nil {
			t.Fatalf("accepted invalid record %q", raw)
		}
	}
}

func TestRefreshTokenFallsBackToOutlook(t *testing.T) {
	graph, outlook, profile := 0, 0, 0
	transport := roundTrip(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "login.microsoftonline.com":
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			scope := req.Form.Get("scope")
			if strings.Contains(scope, "graph.microsoft.com") {
				graph++
				return jsonHTTP(400, `{"error":"invalid_grant","error_description":"AADSTS70000: unauthorized scopes requested"}`), nil
			}
			if !strings.Contains(scope, "outlook.office.com/Mail.Send") {
				return nil, errors.New("unexpected scope: " + scope)
			}
			outlook++
			return jsonHTTP(200, `{"access_token":"outlook-access","refresh_token":"rotated","expires_in":3600,"token_type":"Bearer","scope":"https://outlook.office.com/Mail.Send"}`), nil
		case req.URL.Host == "outlook.office.com":
			profile++
			if req.Header.Get("Authorization") != "Bearer outlook-access" || req.URL.Query().Get("$select") != "EmailAddress" {
				return nil, errors.New("wrong identity request")
			}
			return jsonHTTP(200, `{"EmailAddress":"User@hotmail.com"}`), nil
		}
		return nil, errors.New("unexpected request: " + req.URL.String())
	})
	s, err := externalIdentity(context.Background(), transport, credentialInput{
		Mode: "refresh", Sender: "user@hotmail.com", Client: "9e5f94bc-e8a4-4e73-b8be-63364c29d753",
		Tenant: "common", RefreshToken: "original",
	})
	if err != nil {
		t.Fatal(err)
	}
	if graph != 1 || outlook != 1 || profile != 1 || s.Transport != "outlook" || s.Token != "outlook-access" || s.Refresh != "rotated" {
		t.Fatalf("graph=%d outlook=%d profile=%d session=%+v", graph, outlook, profile, s)
	}

	// A stored Outlook transport skips the Graph exchange on later refreshes.
	graph, outlook, profile = 0, 0, 0
	s, err = externalIdentity(context.Background(), transport, credentialInput{
		Mode: "refresh", Sender: "user@hotmail.com", Client: "9e5f94bc-e8a4-4e73-b8be-63364c29d753",
		Tenant: "common", RefreshToken: "original", Transport: "outlook",
	})
	if err != nil || graph != 0 || outlook != 1 || profile != 1 || s.Transport != "outlook" {
		t.Fatalf("cached transport retried Graph: graph=%d outlook=%d err=%v", graph, outlook, err)
	}
}

func TestOutlookSendPayload(t *testing.T) {
	msg := item{Recipient: "to@example.org", Subject: "测试主题", Format: "HTML", Body: "<p>你好</p>"}
	files := []attachment{{Name: "a.txt", Content: []byte("hello")}}
	calls := 0
	transport := roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != outlookSendURL || req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer token" {
			t.Fatal("wrong outlook request")
		}
		var payload struct {
			Message struct {
				Subject      string
				Body         struct{ ContentType, Content string }
				ToRecipients []struct{ EmailAddress struct{ Address string } }
				Attachments  []struct {
					ODataType    string `json:"@odata.type"`
					Name         string
					ContentType  string
					ContentBytes string
				}
			}
			SaveToSentItems bool
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		m := payload.Message
		if !payload.SaveToSentItems || m.Subject != msg.Subject || m.Body.ContentType != "HTML" || m.Body.Content != msg.Body ||
			len(m.ToRecipients) != 1 || m.ToRecipients[0].EmailAddress.Address != msg.Recipient || len(m.Attachments) != 1 ||
			m.Attachments[0].Name != "a.txt" || m.Attachments[0].ContentType != "text/plain" ||
			m.Attachments[0].ODataType != "#Microsoft.OutlookServices.FileAttachment" ||
			m.Attachments[0].ContentBytes != base64.StdEncoding.EncodeToString([]byte("hello")) {
			t.Fatal("wrong outlook payload")
		}
		return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody}, nil
	})
	if err := submitOutlookMail(t.Context(), transport, "token", msg, files); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("unexpected request count", calls)
	}
	denied := roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
	})
	if err := submitOutlookMail(t.Context(), denied, "token", msg, files); deliveryState(err) != "unauthorized" {
		t.Fatalf("403 state = %s", deliveryState(err))
	}
}

func TestImportCredentialsStoresOutlookSessions(t *testing.T) {
	d := testDesk(t)
	const client = "9e5f94bc-e8a4-4e73-b8be-63364c29d753"
	d.identityTransport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			if err := req.ParseForm(); err != nil {
				return nil, err
			}
			if strings.Contains(req.Form.Get("scope"), "graph.microsoft.com") {
				return jsonHTTP(400, `{"error":"invalid_grant","error_description":"AADSTS70000: unauthorized scopes requested"}`), nil
			}
			refresh := req.Form.Get("refresh_token")
			return jsonHTTP(200, `{"access_token":"access-`+refresh+`","refresh_token":"next-`+refresh+`","expires_in":3600,"token_type":"Bearer","scope":"https://outlook.office.com/Mail.Send"}`), nil
		}
		if req.URL.Host == "outlook.office.com" {
			token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer access-")
			sender := map[string]string{"rt-a": "a@hotmail.com", "rt-b": "b@hotmail.com"}[token]
			if sender == "" {
				return nil, errors.New("unknown access token")
			}
			return jsonHTTP(200, `{"EmailAddress":"`+sender+`"}`), nil
		}
		return nil, errors.New("unexpected request: " + req.URL.String())
	})
	text := "a@hotmail.com|pw-a|rt-a|" + client + "\r\n\r\n" +
		"b@hotmail.com----pw-b----" + client + "----rt-b\n" +
		"a@hotmail.com|pw-a|rt-a|" + client + "\n" +
		"broken line\n"
	got, err := d.importCredentials(context.Background(), text, "common")
	if err != nil {
		t.Fatal(err)
	}
	report := got.(credentialReport)
	if report.Imported != 2 || report.Duplicates != 1 || len(report.Failed) != 1 || report.Failed[0].Line != 5 {
		t.Fatalf("unexpected report: %+v", report)
	}
	for _, sender := range []string{"a@hotmail.com", "b@hotmail.com"} {
		var mode, state string
		err := d.db.QueryRow(`SELECT mode,state FROM auth_sessions WHERE account_id=(SELECT id FROM items WHERE kind='account' AND sender=?)`, sender).Scan(&mode, &state)
		if err != nil || mode != "refresh" || state != "remembered" {
			t.Fatalf("%s session: mode=%q state=%q err=%v", sender, mode, state, err)
		}
		id, err := accountKey(d.db, sender)
		if err != nil || d.transportFor(id, sender) != "outlook" {
			t.Fatalf("%s transport not persisted: %v", sender, err)
		}
	}
	var leaked int
	if err := d.db.QueryRow(`SELECT count(*) FROM items WHERE body LIKE '%rt-a%' OR body LIKE '%pw-a%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("raw credential material reached items: %d %v", leaked, err)
	}
}

func TestOutlookApprovalSendsThroughOutlook(t *testing.T) {
	d, msg := deliveryFixture(t)
	const client = "9e5f94bc-e8a4-4e73-b8be-63364c29d753"
	id, err := accountKey(d.db, msg.Sender)
	if err != nil {
		t.Fatal(err)
	}
	s := externalSession{Token: "outlook-token", Refresh: "rt", Client: client, Tenant: "common", Sender: msg.Sender, Mode: "refresh", Transport: "outlook", Expires: time.Now().Add(time.Hour)}
	if err := d.storeLogin(t.Context(), id, msg.Sender, s.Client, s.Tenant, s.Mode, savedLogin{External: &s, Expires: s.Expires}, true); err != nil {
		t.Fatal(err)
	}
	ticket := deliveryTicket(t, d, msg, nil)
	if d.pending == nil || d.pending.transport != "outlook" || d.pending.token != "outlook-token" {
		t.Fatalf("approval did not carry the Outlook transport: %+v", d.pending)
	}
	got := ""
	d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		got = req.URL.String()
		return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody}, nil
	})
	if _, err := d.finish(t.Context(), ticket, true); err != nil {
		t.Fatal(err)
	}
	if got != outlookSendURL {
		t.Fatalf("mail submitted to %q", got)
	}
	logs := listedV3(t, d.db, "log")
	if len(logs) != 1 || logs[0].Label != acceptedOutlookLabel {
		t.Fatalf("wrong log: %+v", logs)
	}
	if o, err := outcomeFor(d.db, logs[0].ID); err != nil || o.State != "accepted" {
		t.Fatalf("outcome %+v %v", o, err)
	}
}
