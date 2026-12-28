package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func automaticTaskFixture(t *testing.T, count int) (*desk, taskRequest) {
	t.Helper()
	d, q := taskFixture(t, 1, count)
	i := emailResetFixture(t)
	i.Subject = "{{产品名称}} | {{用户名}} | {{6位验证码}}"
	i.Body = strings.ReplaceAll(i.Body, "{{6位验证码}}", "{{6位验证码}} / {{6位验证码}}")
	raw, err := save(d.db, i)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := raw.(item)
	q.TemplateID, q.TemplateUpdated = tmpl.ID, tmpl.Updated
	q.AutoRecipientParameters = true
	q.TemplateValues = map[string]string{"产品名称": "Synthetic <Product>", "重置密码链接": "https://example.org/reset?one=1&two=2"}
	q.CreateKey = "12345678-2222-4222-8222-123456789abc"
	return d, q
}

type automaticParameterRow struct {
	id     int64
	email  string
	sealed []byte
	values map[string]string
}

func automaticParameterRows(t *testing.T, d *desk, id int64) []automaticParameterRow {
	t.Helper()
	rows, err := d.db.Query(`SELECT r.id,r.email,p."values" FROM task_recipients r JOIN task_recipient_parameters p ON p.recipient_id=r.id WHERE r.task_id=? ORDER BY r.id`, id)
	if err != nil {
		t.Fatal(err)
	}
	result := []automaticParameterRow{}
	for rows.Next() {
		var row automaticParameterRow
		if err = rows.Scan(&row.id, &row.email, &row.sealed); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		result = append(result, row)
	}
	rows.Close()
	for n := range result {
		row := &result[n]
		plain, err := winProtect(row.sealed, taskRecipientParameterContext(id, row.id, row.email), true)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(plain, &row.values); err != nil {
			t.Fatal(err)
		}
		clear(plain)
	}
	return result
}

func TestTaskAutomaticParametersFreezeRenderAndQueueUsesActualRecipient(t *testing.T) {
	d, q := automaticTaskFixture(t, 2)
	s := createTestTask(t, d, q)
	if s.State != "draft" || !s.AutomaticParameters {
		t.Fatal("automatic task not frozen draft", s)
	}
	params := automaticParameterRows(t, d, s.ID)
	if len(params) != 2 || params[0].values["6位验证码"] == params[1].values["6位验证码"] {
		t.Fatal("codes not independent", len(params))
	}
	for _, row := range params {
		if row.values["用户名"] != row.email || !emailCode6.MatchString(row.values["6位验证码"]) || len(row.sealed) > 2048 || bytes.Contains(row.sealed, []byte(row.email)) || bytes.Contains(row.sealed, []byte(row.values["6位验证码"])) {
			t.Fatal("invalid/missing protected compact parameter record")
		}
	}
	detail, err := d.taskDetail(taskRequest{ID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	p := detail.(map[string]any)
	if p["automaticParameters"] != true || p["previewRecipient"] != params[0].email || !strings.Contains(p["body"].(string), params[0].values["6位验证码"]) || strings.Contains(p["body"].(string), "{{") || !strings.Contains(p["previewSubject"].(string), params[0].email) {
		t.Fatal("detail does not show first recipient's frozen values")
	}
	if again := createTestTask(t, d, q); again.ID != s.ID || !reflect.DeepEqual(automaticParameterRows(t, d, s.ID), params) {
		t.Fatal("replay changed parameters")
	}
	seen := map[string]bool{}
	var mu sync.Mutex
	d.smtpExchange = func(_ context.Context, _ smtpConfig, i *item, _ []attachment) error {
		if i == nil {
			t.Error("unexpected SMTP setup verification")
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		var expected *automaticParameterRow
		for n := range params {
			if params[n].email == i.Recipient {
				expected = &params[n]
			}
		}
		if expected == nil || !strings.Contains(i.Subject, i.Recipient) || strings.Contains(i.Subject+i.Body, "{{") || strings.Count(i.Body, expected.values["6位验证码"]) != 2 || !strings.Contains(i.Body, i.Recipient) || !strings.Contains(i.Body, "Synthetic &lt;Product&gt;") {
			t.Error("worker did not apply this recipient's frozen values")
		}
		seen[i.Recipient] = true
		return nil
	}
	startTestTask(t, d, s, false)
	finished := waitTask(t, d, s.ID, "completed")
	if finished.Accepted != 2 || len(seen) != 2 || !reflect.DeepEqual(automaticParameterRows(t, d, s.ID), params) {
		t.Fatal("queue did not preserve frozen parameters", finished.Accepted)
	}
}

type automaticFailReader struct{}

func (automaticFailReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestTaskAutomaticParametersFailureRollsBackAndCollisionBounded(t *testing.T) {
	d, q := automaticTaskFixture(t, 2)
	prior := taskRecipientRandom
	t.Cleanup(func() { taskRecipientRandom = prior })
	for _, reader := range []io.Reader{automaticFailReader{}, bytes.NewReader(make([]byte, 4096))} {
		taskRecipientRandom = reader
		if _, err := d.createTask(t.Context(), q); err == nil {
			t.Fatal("failed/colliding random source created task")
		}
		for _, table := range []string{"mail_tasks", "task_recipients", "task_automatic_parameters", "task_recipient_parameters"} {
			var count int
			if err := d.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
				t.Fatal("random failure escaped atomic rollback", table, count, err)
			}
		}
	}
	taskRecipientRandom = prior
	s := createTestTask(t, d, q)
	if s.Total != 2 {
		t.Fatal("failed creation consumed replay key")
	}
	if _, err := d.db.Exec("DELETE FROM mail_tasks WHERE id=?", s.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"task_automatic_parameters", "task_recipient_parameters"} {
		var count int
		_ = d.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count)
		if count != 0 {
			t.Fatal("automatic records did not cascade", table)
		}
	}
}

func TestTaskAutomaticParametersRejectOverridesAndLongRecipientAtomicValidation(t *testing.T) {
	d, q := automaticTaskFixture(t, 1)
	for _, name := range []string{"用户名", "6位验证码"} {
		q.TemplateValues[name] = "123456"
		if _, err := d.createTask(t.Context(), q); err == nil {
			t.Fatal("automatic field override accepted", name)
		}
		delete(q.TemplateValues, name)
	}
	longEmail := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 50) + ".com"
	if !address(longEmail) || len(longEmail) <= 200 {
		t.Fatal("long valid recipient fixture invalid", len(longEmail))
	}
	if _, err := d.db.Exec("UPDATE customers SET email=?", longEmail); err != nil {
		t.Fatal(err)
	}
	s := createTestTask(t, d, q)
	p := automaticParameterRows(t, d, s.ID)
	if p[0].values["用户名"] != longEmail {
		t.Fatal("automatic full recipient was truncated")
	}
	detail, err := d.taskDetail(taskRequest{ID: s.ID})
	if err != nil || !strings.Contains(detail.(map[string]any)["body"].(string), longEmail) {
		t.Fatal("long recipient did not render", err)
	}
	manual := emailResetValues()
	manual["用户名"] = longEmail
	if _, err = renderEmailTemplate(emailResetFixture(t), manual); err == nil {
		t.Fatal("manual username length limit was broadened")
	}
}

func TestTaskAutomaticParametersMissingOrSwappedCannotSend(t *testing.T) {
	for _, mode := range []string{"delete-all", "swap-blob"} {
		t.Run(mode, func(t *testing.T) {
			d, q := automaticTaskFixture(t, 2)
			s := createTestTask(t, d, q)
			params := automaticParameterRows(t, d, s.ID)
			if mode == "delete-all" {
				_, _ = d.db.Exec("DELETE FROM task_recipient_parameters")
				if _, err := d.taskSummary(s.ID); err == nil {
					t.Fatal("missing all parameters silently became legacy")
				}
			} else {
				_, _ = d.db.Exec(`UPDATE task_recipient_parameters SET "values"=? WHERE recipient_id=?`, params[1].sealed, params[0].id)
				if _, err := d.taskDetail(taskRequest{ID: s.ID}); err == nil {
					t.Fatal("cross-recipient parameter blob accepted")
				}
				d.smtpExchange = func(context.Context, smtpConfig, *item, []attachment) error {
					t.Error("corrupt parameters reached mock transport")
					return errors.New("should not send")
				}
				startTestTask(t, d, s, false)
				paused := waitTask(t, d, s.ID, "paused")
				if paused.Pending != 2 || paused.Unknown != 0 || paused.Accepted != 0 {
					t.Fatal("invalid parameters were claimed", paused)
				}
			}
		})
	}
}

func TestTaskAutomaticParametersFingerprintAndLegacyManualCompatibility(t *testing.T) {
	d, q := automaticTaskFixture(t, 1)
	s := createTestTask(t, d, q)
	q.AutoRecipientParameters = false
	q.TemplateValues["用户名"], q.TemplateValues["6位验证码"] = "手动用户名", "123456"
	if _, err := d.createTask(t.Context(), q); err == nil {
		t.Fatal("automatic/manual replay collision")
	}
	q.CreateKey = ""
	manual := createTestTask(t, d, q)
	if manual.AutomaticParameters {
		t.Fatal("legacy manual mode became automatic")
	}
	detail, err := d.taskDetail(taskRequest{ID: manual.ID})
	if err != nil || !strings.Contains(detail.(map[string]any)["body"].(string), "手动用户名") {
		t.Fatal("legacy manual values changed", err)
	}
	if s.ID == manual.ID {
		t.Fatal("manual task not independent")
	}
	// Same-recipient rendering repeats are deterministic and never regenerate.
	params := automaticParameterRows(t, d, s.ID)
	if len(params) != 1 || len(params[0].values) != 2 {
		t.Fatal(fmt.Sprintf("bad parameter count %d", len(params)))
	}
}
