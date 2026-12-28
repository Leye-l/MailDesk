//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

// All delivery tests inject both the sign-in result and the HTTP transport.
// A missing test-specific transport must fail closed, never use the network.
func deliveryFixture(t *testing.T) (*desk, item) {
	t.Helper()
	d := testDesk(t)
	msg := item{Kind: "draft", Sender: "author@example.com", Recipient: "reader@example.org", Subject: "校对通知", Format: "HTML", Body: "<p>本地测试 <strong>private-mail-marker</strong></p>"}
	if _, err := addAddresses(d.db, action{Text: msg.Sender}); err != nil {
		t.Fatal(err)
	}
	d.auth = func(context.Context, string, string) (public.AuthResult, error) {
		var result public.AuthResult
		result.Account.PreferredUsername = msg.Sender
		result.AccessToken = "local-fixture-only"
		result.GrantedScopes = []string{"https://graph.microsoft.com/Mail.Send"}
		return result, nil
	}
	d.transport = roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected mail submission")
		return nil, errors.New("offline fixture")
	})
	t.Cleanup(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.pending != nil && d.pending.timer != nil {
			d.pending.timer.Stop()
		}
	})
	return d, msg
}

func TestDeliveryHTMLNormalization(t *testing.T) {
	raw := item{Format: "HTML", Body: `<p class="note" style="color:red">A &amp; B <strong>你好</strong><a href="https://example.org/report?x=1&amp;y=2" target="_self" title="ignored">报告</a></p>`}
	cleaned, err := normalizeContent(raw)
	if err != nil {
		t.Fatal(err)
	}
	const want = `<p>A &amp; B <strong>你好</strong><a href="https://example.org/report?x=1&amp;y=2" rel="noopener noreferrer">报告</a></p>`
	if cleaned.Body != want {
		t.Fatalf("normalized output: %q", cleaned.Body)
	}
	if twice, e := normalizeContent(cleaned); e != nil || twice != cleaned {
		t.Fatal("normalization must be idempotent", e)
	}
	if plain, e := normalizeContent(item{Body: raw.Body}); e != nil || plain.Format != "Text" || plain.Body != raw.Body {
		t.Fatal("plain text altered", e)
	}
	if hasContent(item{Format: "HTML", Body: "<p>&nbsp;&#8203;<br></p>"}) {
		t.Fatal("empty editor counted as content")
	}
	for name, bad := range map[string]item{
		"unsupported format": {Format: "Markdown", Body: "text"},
		"unknown element":    {Format: "HTML", Body: "<section>note</section>"},
		"remote image":       {Format: "HTML", Body: `<img src="https://example.org/image.png">`},
		"non-HTTPS link":     {Format: "HTML", Body: `<a href="http://example.org/">note</a>`},
		"deep nesting":       {Format: "HTML", Body: strings.Repeat("<strong>", 42) + "text" + strings.Repeat("</strong>", 42)},
		"expanded html":      {Format: "HTML", Body: strings.Repeat("&", 16000)},
		"invalid utf8":       {Format: "Text", Body: string([]byte{0xff})},
	} {
		t.Run(name, func(t *testing.T) {
			if _, e := normalizeContent(bad); e == nil {
				t.Fatal("invalid editor content accepted")
			}
		})
	}
}

func TestDeliveryAttachmentValidation(t *testing.T) {
	office := func(main string) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		for _, name := range []string{"[Content_Types].xml", main} {
			w, e := z.Create(name)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = w.Write([]byte("<fixture/>")); e != nil {
				t.Fatal(e)
			}
		}
		if e := z.Close(); e != nil {
			t.Fatal(e)
		}
		return buf.Bytes()
	}
	text := attachment{"Note.txt", []byte("hello")}
	doc := office("word/document.xml")
	exact := bytes.Repeat([]byte("x"), maxFileBytes)
	if err := checkFiles([]attachment{{"limit.txt", exact}}); err != nil {
		t.Fatal(err)
	}
	valid := []attachment{text, {"报表.CSV", []byte("a,b\n1,2")}, {"doc.docx", doc}, {"sheet.xlsx", office("xl/workbook.xml")}, {"slide.pptx", office("ppt/presentation.xml")}}
	if err := checkFiles(valid); err != nil {
		t.Fatal(err)
	}
	for name, files := range map[string][]attachment{
		"combined limit":             {{"limit.txt", exact}, text},
		"single limit":               {{"limit.txt", append(exact, 'x')}},
		"file count":                 append(valid, attachment{"sixth.txt", []byte("sixth")}),
		"case-insensitive duplicate": {text, {"note.TXT", []byte("other")}},
		"empty file":                 {{"empty.txt", nil}},
		"unsupported extension":      {{"readme.md", []byte("title")}},
		"directory separator":        {{"folder/file.txt", []byte("note")}},
		"binary text":                {{"file.csv", []byte{'a', 0, 'b'}}},
		"non-UTF8":                   {{"file.txt", []byte{0xff}}},
		"wrong PDF":                  {{"file.pdf", []byte("text")}},
		"wrong PNG":                  {{"file.png", []byte("text")}},
		"wrong JPEG":                 {{"file.jpg", []byte("text")}},
		"wrong office subtype":       {{"file.xlsx", doc}},
		"incomplete office":          {{"file.docx", office("docProps/core.xml")}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := checkFiles(files); err == nil {
				t.Fatal("invalid attachments accepted")
			}
		})
	}
}

func saveMessage(t *testing.T, db *sql.DB, msg item, files []attachment) item {
	t.Helper()
	value, err := storeDraft(db, msg, files)
	if err != nil {
		t.Fatal(err)
	}
	return value.(item)
}

func TestDeliveryAttachmentPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "attachments.sqlite")
	db, err := completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files := []attachment{{"draft-only-private-name.txt", []byte("private-attachment-marker")}, {"二.csv", []byte("行,值\n1,2")}}
	i := saveMessage(t, db, item{Kind: "draft", Format: "HTML", Body: "<p>private-body-marker</p>"}, files)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range [][]byte{[]byte(files[0].Name), files[0].Content, []byte(i.Body)} {
		if bytes.Contains(raw, part) {
			t.Fatal("plaintext in protected store")
		}
	}
	db, err = completeStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, e := draftFiles(db, i); e != nil || !reflect.DeepEqual(got, files) {
		t.Fatal("reopen failed", e)
	}
	if _, e := storeDraft(db, i, []attachment{{"empty.txt", nil}}); e == nil {
		t.Fatal("empty attachment update accepted")
	}
	if got, e := draftFiles(db, i); e != nil || !reflect.DeepEqual(got, files) {
		t.Fatal("failed save changed files", e)
	}
	newer := saveMessage(t, db, i, files[1:])
	if _, e := draftFiles(db, i); e == nil {
		t.Fatal("read accepted stale revision")
	}
	if got, e := draftFiles(db, newer); e != nil || !reflect.DeepEqual(got, files[1:]) {
		t.Fatal("attachment replacement", e)
	}
	empty := saveMessage(t, db, newer, nil)
	if got, e := draftFiles(db, empty); e != nil || len(got) != 0 {
		t.Fatal("attachment removal", e)
	}
}

func TestDeliveryRejectDamagedAttachments(t *testing.T) {
	for _, name := range []string{"wrapped key", "ciphertext", "quantity", "revision", "different draft", "previous version"} {
		t.Run(name, func(t *testing.T) {
			d, msg := deliveryFixture(t)
			files := []attachment{{"note.txt", []byte("approved text")}}
			saved := saveMessage(t, d.db, msg, files)
			var wrapped, content []byte
			if err := d.db.QueryRow("SELECT wrapped,content FROM draft_files WHERE draft_id=?", saved.ID).Scan(&wrapped, &content); err != nil {
				t.Fatal(err)
			}
			run := func(query string, params ...any) {
				t.Helper()
				res, err := d.db.Exec(query, params...)
				if err != nil {
					t.Fatal(err)
				}
				if err = changed(res); err != nil {
					t.Fatal(err)
				}
			}
			switch name {
			case "wrapped key":
				wrapped[len(wrapped)-1] ^= 1
				run("UPDATE draft_files SET wrapped=? WHERE draft_id=?", wrapped, saved.ID)
			case "ciphertext":
				content[len(content)-1] ^= 1
				run("UPDATE draft_files SET content=? WHERE draft_id=?", content, saved.ID)
			case "quantity":
				run("UPDATE draft_files SET quantity=2 WHERE draft_id=?", saved.ID)
			case "revision":
				run("UPDATE draft_files SET revision='wrong-revision' WHERE draft_id=?", saved.ID)
			case "different draft", "previous version":
				if name == "previous version" {
					msg = saved
				}
				saved = saveMessage(t, d.db, msg, files)
				run("UPDATE draft_files SET wrapped=?,content=? WHERE draft_id=?", wrapped, content, saved.ID)
			}
			if got, e := draftFiles(d.db, saved); e == nil || len(got) != 0 {
				t.Fatal("inconsistent attachment record was accepted")
			}
		})
	}
}

func deliveryTicket(t *testing.T, d *desk, msg item, files []attachment) string {
	t.Helper()
	out, err := d.startApproval(t.Context(), msg, files)
	if err != nil {
		t.Fatal(err)
	}
	ticket := out.(map[string]string)["ticket"]
	if ticket == "" {
		t.Fatal("missing confirmation")
	}
	return ticket
}

func TestDeliveryApprovalLifecycle(t *testing.T) {
	for _, scenario := range []string{"cancel", "expired confirm", "expired before config", "canceled context"} {
		t.Run(scenario, func(t *testing.T) {
			d, msg := deliveryFixture(t)
			config := func() error {
				_, err := d.handle(t.Context(), "config", action{Text: "55555555-5555-5555-5555-555555555555"})
				return err
			}
			login := d.auth
			d.auth = func(c context.Context, id, tenant string) (public.AuthResult, error) {
				if err := config(); err == nil {
					t.Fatal("config modified during login")
				}
				return login(c, id, tenant)
			}
			ticket := deliveryTicket(t, d, msg, nil)
			if err := config(); err == nil {
				t.Fatal("config modified during confirmation")
			}
			if _, err := d.authorize(t.Context(), msg); err == nil {
				t.Fatal("second approval opened while pending")
			}
			if strings.HasPrefix(scenario, "expired") {
				d.mu.Lock()
				d.pending.expires = time.Now().Add(-time.Second)
				d.mu.Unlock()
			}
			switch scenario {
			case "cancel":
				if _, err := d.finish(t.Context(), ticket, false); err != nil {
					t.Fatal(err)
				}
			case "expired confirm":
				if _, err := d.finish(t.Context(), ticket, true); err == nil {
					t.Fatal("expired ticket accepted")
				}
			case "expired before config":
				if err := config(); err != nil {
					t.Fatal("expired approval still blocks config", err)
				}
			case "canceled context":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if _, err := d.finish(ctx, ticket, true); err == nil {
					t.Fatal("canceled context accepted")
				}
			}
			if _, err := d.finish(t.Context(), ticket, true); err == nil {
				t.Fatal("spent ticket accepted")
			}
			if err := config(); err != nil {
				t.Fatal("config still blocked", err)
			}
			if logs := listedV3(t, d.db, "log"); len(logs) != 0 {
				t.Fatal("pre-submit cancellation logged as mail")
			}
		})
	}
}

func TestDeliveryConcurrentConfirmAndInFlightEdit(t *testing.T) {
	d, msg := deliveryFixture(t)
	original := []attachment{{"original.txt", []byte("private-original-marker")}}
	saved := saveMessage(t, d.db, msg, original)
	ticket := deliveryTicket(t, d, saved, original)
	var count atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	var waiting sync.WaitGroup
	defer func() { unblock(); waiting.Wait() }()
	d.transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if count.Add(1) != 1 {
			return nil, errors.New("duplicate request")
		}
		var wire struct {
			Message struct {
				Body        struct{ ContentType, Content string }
				Attachments []struct {
					Name, ContentType string
					ContentBytes      []byte
				}
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&wire); err != nil {
			return nil, err
		}
		m := wire.Message
		if m.Body.ContentType != "HTML" || m.Body.Content != saved.Body || len(m.Attachments) != 1 ||
			m.Attachments[0].Name != original[0].Name || m.Attachments[0].ContentType != "text/plain" ||
			!bytes.Equal(m.Attachments[0].ContentBytes, original[0].Content) {
			return nil, errors.New("wrong message snapshot")
		}
		close(started)
		select {
		case <-release:
			return &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody}, nil
		case <-time.After(8 * time.Second):
			return nil, errors.New("test release timeout")
		}
	})

	// A barrier stands in for a slow response. The competing click arrives
	// while the first POST is in flight, not once processing has completed.
	done := make(chan error, 1)
	waiting.Go(func() { _, err := d.finish(t.Context(), ticket, true); done <- err })
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("request exited before transport: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach mock transport")
	}
	if _, err := d.finish(t.Context(), ticket, true); err == nil {
		t.Fatal("duplicate confirmation accepted")
	}
	if _, err := d.handle(t.Context(), "config", action{Text: ""}); err == nil {
		t.Fatal("config changed in flight")
	}
	logs := listedV3(t, d.db, "log")
	if len(logs) != 1 {
		t.Fatal("missing in-flight marker")
	}
	if _, err := d.handle(t.Context(), "delete", action{Item: logs[0]}); err == nil {
		t.Fatal("in-flight record deleted")
	}
	edited := saved
	edited.Body = "<p>newer draft</p>"
	replacement := []attachment{{"revised.txt", []byte("private-revised-marker")}}
	newer := saveMessage(t, d.db, edited, replacement)
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if count.Load() != 1 {
		t.Fatal("duplicate HTTP submission")
	}
	if got := listedV3(t, d.db, "draft"); len(got) != 1 || got[0] != newer {
		t.Fatal("newer draft removed")
	}
	if got, err := draftFiles(d.db, newer); err != nil || !reflect.DeepEqual(got, replacement) {
		t.Fatal("new attachments removed", err)
	}
	var total, bodyless int
	if err := d.db.QueryRow("SELECT count(*),sum(body='') FROM items WHERE kind='log'").Scan(&total, &bodyless); err != nil || total != 1 || bodyless != 1 {
		t.Fatalf("unexpected stored log: count=%d, bodyless=%d, err=%v", total, bodyless, err)
	}
	if _, err := d.handle(t.Context(), "config", action{Text: ""}); err != nil {
		t.Fatal("config still blocked after completion", err)
	}
}
