package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const externalAPIKeyEntropy = "MailDesk/external-api/v1"

type externalAPIRequest struct {
	Enabled    bool
	RequireKey bool
}

type externalAPIStatusResponse struct {
	Enabled    bool   `json:"enabled"`
	RequireKey bool   `json:"requireKey"`
	HasKey     bool   `json:"hasKey"`
	Key        string `json:"key"`
	Updated    string `json:"updated,omitempty"`
	BaseURL    string `json:"baseUrl"`
}

func initExternalAPI(db *sql.DB) error {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS external_api_settings(
   id INTEGER PRIMARY KEY CHECK(id=1),
   enabled INTEGER NOT NULL DEFAULT 1,
   require_key INTEGER NOT NULL DEFAULT 0,
   key_hash TEXT NOT NULL DEFAULT '',
   key_blob BLOB,
   updated TEXT NOT NULL DEFAULT ''
 );`)
	if err != nil {
		return err
	}
	// Migrate databases created by v3.29/v3.30 that lacked require_key.
	rows, err := db.Query("PRAGMA table_info(external_api_settings)")
	if err != nil {
		return err
	}
	hasRequireKey := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if scanErr := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); scanErr == nil && name == "require_key" {
			hasRequireKey = true
		}
	}
	rows.Close()
	if !hasRequireKey {
		if _, err = db.Exec("ALTER TABLE external_api_settings ADD COLUMN require_key INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		if _, err = db.Exec("UPDATE external_api_settings SET enabled=1, require_key=0 WHERE id=1"); err != nil {
			return err
		}
	}
	_, err = db.Exec(`INSERT OR IGNORE INTO external_api_settings(id, enabled, require_key, key_hash, updated) VALUES(1, 1, 0, '', '');`)
	return err
}

func generateExternalAPIKey() (key, hash string, blob []byte, err error) {
	var raw [24]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", nil, errors.New("生成随机 API Key 失败")
	}
	key = "mdk_" + hex.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(key))
	hash = hex.EncodeToString(sum[:])
	blob, err = winProtect([]byte(key), externalAPIKeyEntropy, false)
	if err != nil {
		return "", "", nil, err
	}
	return key, hash, blob, nil
}

func (d *desk) externalAPIBaseURL() string {
	d.mu.Lock()
	host := d.listenHost
	d.mu.Unlock()
	if host == "" {
		host = fmt.Sprintf("127.0.0.1:%d", defaultBrowserPort)
	}
	return "http://" + host + "/v1"
}

func (d *desk) readExternalAPIStatus() (externalAPIStatusResponse, error) {
	var out externalAPIStatusResponse
	out.BaseURL = d.externalAPIBaseURL()
	var enabled, requireKey int
	var keyHash, updated string
	var blob []byte
	err := d.db.QueryRow("SELECT enabled,require_key,key_hash,key_blob,updated FROM external_api_settings WHERE id=1").Scan(&enabled, &requireKey, &keyHash, &blob, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		out.Enabled = true
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Enabled = enabled != 0
	out.RequireKey = requireKey != 0
	out.HasKey = keyHash != "" && len(blob) > 0
	out.Updated = updated
	if len(blob) > 0 {
		if plain, e := winProtect(blob, externalAPIKeyEntropy, true); e == nil {
			out.Key = string(plain)
			clear(plain)
		}
	}
	return out, nil
}

func (d *desk) externalAPIAdmin(op string, q externalAPIRequest) (any, error) {
	switch op {
	case "externalAPIStatus":
		return d.readExternalAPIStatus()
	case "externalAPISave":
		var keyHash string
		var blob []byte
		if err := d.db.QueryRow("SELECT key_hash,key_blob FROM external_api_settings WHERE id=1").Scan(&keyHash, &blob); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		now := timestamp()
		enabledInt, requireKeyInt := 0, 0
		if q.Enabled {
			enabledInt = 1
		}
		if q.RequireKey {
			requireKeyInt = 1
		}
		if q.RequireKey && (keyHash == "" || len(blob) == 0) {
			_, newHash, newBlob, err := generateExternalAPIKey()
			if err != nil {
				return nil, err
			}
			_, err = d.db.Exec(`INSERT INTO external_api_settings(id,enabled,require_key,key_hash,key_blob,updated) VALUES(1,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled,require_key=excluded.require_key,key_hash=excluded.key_hash,key_blob=excluded.key_blob,updated=excluded.updated`,
				enabledInt, requireKeyInt, newHash, newBlob, now)
			if err != nil {
				return nil, err
			}
		} else {
			_, err := d.db.Exec(`INSERT INTO external_api_settings(id,enabled,require_key,key_hash,key_blob,updated) VALUES(1,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET enabled=excluded.enabled,require_key=excluded.require_key,updated=excluded.updated`,
				enabledInt, requireKeyInt, keyHash, blob, now)
			if err != nil {
				return nil, err
			}
		}
		return d.readExternalAPIStatus()
	case "externalAPIRotate":
		_, newHash, newBlob, err := generateExternalAPIKey()
		if err != nil {
			return nil, err
		}
		now := timestamp()
		_, err = d.db.Exec(`INSERT INTO external_api_settings(id,enabled,require_key,key_hash,key_blob,updated) VALUES(1,1,1,?,?,?)
 ON CONFLICT(id) DO UPDATE SET key_hash=excluded.key_hash,key_blob=excluded.key_blob,updated=excluded.updated`,
			newHash, newBlob, now)
		if err != nil {
			return nil, err
		}
		return d.readExternalAPIStatus()
	default:
		return nil, errors.New("不支持的外部 API 配置操作")
	}
}

func (d *desk) authenticateExternalRequest(r *http.Request, host string) (int, error) {
	// Block cross-site browser requests (CSRF) while allowing direct local scripts/apps.
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && origin != "http://"+host {
		return http.StatusForbidden, errors.New("不允许跨站网页直接调用本机 API")
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return http.StatusForbidden, errors.New("不允许跨站网页直接调用本机 API")
	}
	var enabled, requireKey int
	var storedHash string
	err := d.db.QueryRow("SELECT enabled,require_key,key_hash FROM external_api_settings WHERE id=1").Scan(&enabled, &requireKey, &storedHash)
	if err != nil || enabled == 0 {
		return http.StatusForbidden, errors.New("外部 API 未启用，请在 MailDesk「外部 API」页面开启")
	}
	if requireKey == 0 {
		return http.StatusOK, nil
	}
	if storedHash == "" {
		return http.StatusForbidden, errors.New("外部 API 尚未生成密钥")
	}
	token := strings.TrimSpace(r.Header.Get("X-API-Key"))
	if token == "" {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			token = strings.TrimSpace(auth[7:])
		}
	}
	if token == "" {
		return http.StatusUnauthorized, errors.New("缺少 API Key（请通过 Authorization: Bearer <key> 或 X-API-Key 请求头传递）")
	}
	sum := sha256.Sum256([]byte(token))
	gotHash := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(storedHash)) != 1 {
		return http.StatusUnauthorized, errors.New("API Key 无效")
	}
	return http.StatusOK, nil
}

func writeExtJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeExtOK(w http.ResponseWriter, data any) {
	writeExtJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
}

func writeExtErr(w http.ResponseWriter, status int, msg string) {
	writeExtJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func decodeExtJSON(w http.ResponseWriter, r *http.Request, limit int64, dest any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(dest); err != nil {
		return errors.New("请求体 JSON 格式不正确或超出大小限制")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("请求体包含多余数据")
	}
	return nil
}

func queryInt(r *http.Request, name string, fallback int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func queryInt64(r *http.Request, name string) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func queryBool(r *http.Request, name string) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(name)))
	return v == "1" || v == "true" || v == "yes"
}

func (d *desk) handleExternalAPI(w http.ResponseWriter, r *http.Request, host string) {
	status, authErr := d.authenticateExternalRequest(r, host)
	if authErr != nil {
		writeExtErr(w, status, authErr.Error())
		return
	}
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1"), "/")
	if path == "" {
		path = "/"
	}

	switch {
	case path == "/health" && r.Method == http.MethodGet:
		var totalAccounts, connectedAccounts, cachedMessages int
		_ = d.db.QueryRow("SELECT count(*) FROM items WHERE kind='account'").Scan(&totalAccounts)
		_ = d.db.QueryRow("SELECT count(*) FROM auth_sessions WHERE state<>'reauth'").Scan(&connectedAccounts)
		_ = d.db.QueryRow("SELECT count(*) FROM inbox_messages").Scan(&cachedMessages)
		d.tasks.mu.Lock()
		taskRunning := d.tasks.id != 0
		d.tasks.mu.Unlock()
		writeExtOK(w, map[string]any{
			"service":             "MailDesk",
			"version":             mailDeskVersion,
			"time":                timestamp(),
			"accounts":            totalAccounts,
			"connectedAccounts":   connectedAccounts,
			"cachedMessages":      cachedMessages,
			"maxTaskConcurrency":  maxTaskConcurrency,
			"maxInboxConcurrency": maxInboxSyncConcurrency,
			"inboxSyncRunning":    d.inboxBatchStatus().Running,
			"taskRunning":         taskRunning,
		})
		return

	case path == "/accounts" && r.Method == http.MethodGet:
		res, err := d.listInboxAccounts(inboxRequest{
			Query:         r.URL.Query().Get("query"),
			Group:         r.URL.Query().Get("group"),
			Folder:        r.URL.Query().Get("folder"),
			OnlyConnected: queryBool(r, "only_connected"),
			Page:          queryInt(r, "page", 1),
			PageSize:      queryInt(r, "page_size", 50),
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case path == "/inbox/messages" && r.Method == http.MethodGet:
		res, err := d.listInboxMessages(inboxRequest{
			AccountID: queryInt64(r, "account_id"),
			Email:     r.URL.Query().Get("email"),
			Folder:    r.URL.Query().Get("folder"),
			Query:     r.URL.Query().Get("query"),
			Page:      queryInt(r, "page", 1),
			PageSize:  queryInt(r, "page_size", 30),
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case path == "/inbox/sync" && r.Method == http.MethodPost:
		d.handleExtInboxSync(w, r)
		return

	case path == "/inbox/sync/status" && r.Method == http.MethodGet:
		writeExtOK(w, d.inboxBatchStatus())
		return

	case path == "/inbox/sync/cancel" && r.Method == http.MethodPost:
		writeExtOK(w, d.cancelInboxBatchSync())
		return

	case path == "/inbox/message" && r.Method == http.MethodGet:
		d.handleExtInboxMessage(w, r)
		return

	case path == "/inbox/latest" && r.Method == http.MethodGet:
		d.handleExtInboxLatest(w, r)
		return

	case path == "/send" && r.Method == http.MethodPost:
		d.handleExtSend(w, r)
		return

	case path == "/customers" && r.Method == http.MethodGet:
		res, err := d.customersAPI(r.Context(), "customersList", customerRequest{
			Query:          r.URL.Query().Get("query"),
			Group:          r.URL.Query().Get("group"),
			Provider:       r.URL.Query().Get("provider"),
			DeliveryStatus: r.URL.Query().Get("delivery_status"),
			Page:           queryInt(r, "page", 1),
			PageSize:       queryInt(r, "page_size", 20),
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case path == "/templates" && r.Method == http.MethodGet:
		res, err := listing(d.db, action{
			Item:  item{Kind: "template"},
			Query: r.URL.Query().Get("query"),
			Page:  queryInt(r, "page", 1),
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case path == "/tasks" && r.Method == http.MethodGet:
		res, err := d.listTasks(taskRequest{
			Query:  r.URL.Query().Get("query"),
			Status: r.URL.Query().Get("status"),
			Page:   queryInt(r, "page", 1),
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case path == "/tasks" && r.Method == http.MethodPost:
		var req taskRequest
		if err := decodeExtJSON(w, r, 4<<20, &req); err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		res, err := d.createTask(r.Context(), req)
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return

	case strings.HasPrefix(path, "/tasks/"):
		d.handleExtTaskByID(w, r, strings.TrimPrefix(path, "/tasks/"))
		return
	}

	writeExtErr(w, http.StatusNotFound, "接口路径不存在或请求方法不支持")
}

func (d *desk) handleExtInboxSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID   int64   `json:"accountId"`
		Email       string  `json:"email"`
		AccountIDs  []int64 `json:"accountIds"`
		Group       string  `json:"group"`
		All         bool    `json:"all"`
		Async       bool    `json:"async"`
		Folder      string  `json:"folder"`
		Limit       int     `json:"limit"`
		Concurrency int     `json:"concurrency"`
	}
	if r.ContentLength != 0 {
		if err := decodeExtJSON(w, r, 1<<20, &body); err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if !body.All && len(body.AccountIDs) == 0 && body.Group == "" && (body.AccountID > 0 || strings.TrimSpace(body.Email) != "") {
		res, err := d.syncInboxAccount(r.Context(), inboxRequest{
			AccountID: body.AccountID,
			Email:     body.Email,
			Folder:    body.Folder,
			Limit:     body.Limit,
		})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeExtOK(w, res)
		return
	}
	snap, err := d.startInboxBatchSync(inboxRequest{
		AccountIDs:  body.AccountIDs,
		Group:       body.Group,
		Folder:      body.Folder,
		Limit:       body.Limit,
		Concurrency: body.Concurrency,
	})
	if err != nil {
		writeExtErr(w, http.StatusConflict, err.Error())
		return
	}
	if body.Async {
		writeExtJSON(w, http.StatusAccepted, map[string]any{"ok": true, "data": snap})
		return
	}
	// Synchronous wait until batch completes or request context ends.
	d.inboxMu.Lock()
	var done chan struct{}
	if d.inboxSync != nil {
		done = d.inboxSync.done
	}
	d.inboxMu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-r.Context().Done():
			writeExtOK(w, d.inboxBatchStatus())
			return
		}
	}
	writeExtOK(w, d.inboxBatchStatus())
}

func (d *desk) handleExtInboxMessage(w http.ResponseWriter, r *http.Request) {
	id := queryInt64(r, "id")
	refresh := queryBool(r, "refresh")
	if id <= 0 {
		remoteID := strings.TrimSpace(r.URL.Query().Get("remote_id"))
		folder, err := normalizeInboxFolder(r.URL.Query().Get("folder"))
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		accID := queryInt64(r, "account_id")
		email := strings.TrimSpace(r.URL.Query().Get("email"))
		if remoteID == "" || (accID <= 0 && email == "") {
			writeExtErr(w, http.StatusBadRequest, "请提供 id，或提供 (account_id 或 email) + remote_id")
			return
		}
		if accID > 0 {
			err = d.db.QueryRow("SELECT id FROM inbox_messages WHERE account_id=? AND folder=? AND remote_id=?", accID, folder, remoteID).Scan(&id)
		} else {
			err = d.db.QueryRow("SELECT id FROM inbox_messages WHERE account_email=? AND folder=? AND remote_id=?", email, folder, remoteID).Scan(&id)
		}
		if errors.Is(err, sql.ErrNoRows) {
			writeExtErr(w, http.StatusNotFound, "未找到对应邮件")
			return
		}
		if err != nil {
			writeExtErr(w, http.StatusInternalServerError, "查询邮件失败")
			return
		}
	}
	detail, err := d.getInboxMessageDetail(r.Context(), id, refresh)
	if err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeExtOK(w, detail)
}

func (d *desk) handleExtInboxLatest(w http.ResponseWriter, r *http.Request) {
	folder, err := normalizeInboxFolder(r.URL.Query().Get("folder"))
	if err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	accID := queryInt64(r, "account_id")
	email := strings.TrimSpace(r.URL.Query().Get("email"))
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	fromFilter := strings.TrimSpace(r.URL.Query().Get("from"))
	refresh := queryBool(r, "refresh")
	withBody := r.URL.Query().Get("with_body") != "0" && strings.ToLower(r.URL.Query().Get("with_body")) != "false"

	if refresh && (accID > 0 || email != "") {
		if _, syncErr := d.syncInboxAccount(r.Context(), inboxRequest{
			AccountID: accID,
			Email:     email,
			Folder:    folder,
			Limit:     15,
		}); syncErr != nil {
			writeExtErr(w, http.StatusBadGateway, "实时刷新邮箱失败："+syncErr.Error())
			return
		}
	}

	where := " WHERE folder=?"
	args := []any{folder}
	if accID > 0 {
		where += " AND account_id=?"
		args = append(args, accID)
	} else if email != "" {
		where += " AND account_email=?"
		args = append(args, email)
	}
	if fromFilter != "" {
		where += " AND instr(lower(from_name||' '||from_email),lower(?))>0"
		args = append(args, fromFilter)
	}
	if query != "" {
		where += " AND instr(lower(subject||' '||from_name||' '||from_email||' '||snippet),lower(?))>0"
		args = append(args, query)
	}

	var msgID int64
	err = d.db.QueryRow("SELECT id FROM inbox_messages"+where+" ORDER BY received_at DESC, id DESC LIMIT 1", args...).Scan(&msgID)
	if errors.Is(err, sql.ErrNoRows) {
		writeExtOK(w, map[string]any{"found": false, "message": nil, "extractedCode": ""})
		return
	}
	if err != nil {
		writeExtErr(w, http.StatusInternalServerError, "查询最新邮件失败")
		return
	}
	if withBody {
		detail, e := d.getInboxMessageDetail(r.Context(), msgID, false)
		if e != nil {
			writeExtErr(w, http.StatusBadGateway, e.Error())
			return
		}
		writeExtOK(w, map[string]any{"found": true, "message": detail, "extractedCode": detail.ExtractedCode})
		return
	}
	var m inboxMessageSummary
	err = d.db.QueryRow(`SELECT id,account_id,account_email,folder,remote_id,
 from_name,from_email,to_text,subject,snippet,received_at,is_read,has_attachments,protocol,body_loaded,synced_at
 FROM inbox_messages WHERE id=?`, msgID).Scan(
		&m.ID, &m.AccountID, &m.AccountEmail, &m.Folder, &m.RemoteID,
		&m.FromName, &m.FromEmail, &m.ToText, &m.Subject, &m.Snippet, &m.ReceivedAt,
		&m.IsRead, &m.HasAttachments, &m.Protocol, &m.BodyLoaded, &m.SyncedAt,
	)
	if err != nil {
		writeExtErr(w, http.StatusInternalServerError, "读取邮件摘要失败")
		return
	}
	m.ExtractedCode = extractVerificationCode(m.Subject, m.Snippet)
	writeExtOK(w, map[string]any{"found": true, "message": m, "extractedCode": m.ExtractedCode})
}

func (d *desk) handleExtSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sender    string `json:"sender"`
		Recipient string `json:"recipient"`
		Subject   string `json:"subject"`
		Body      string `json:"body"`
		Format    string `json:"format"`
	}
	if err := decodeExtJSON(w, r, 4<<20, &body); err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	format := strings.TrimSpace(body.Format)
	if format == "" {
		format = "Text"
	}
	mailItem := item{
		Kind:      "draft",
		Sender:    strings.TrimSpace(body.Sender),
		Recipient: strings.TrimSpace(body.Recipient),
		Subject:   strings.TrimSpace(body.Subject),
		Body:      body.Body,
		Format:    format,
	}
	if err := validate(mailItem, true); err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	mailItem, err := normalizeContent(mailItem)
	if err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err = validate(mailItem, true); err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	accID, err := accountKey(d.db, mailItem.Sender)
	if err != nil {
		writeExtErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Serialize concurrent /v1/send requests targeting the same sender account
	// while allowing distinct accounts to send fully in parallel.
	unlockSender := d.senderLocks.Lock(accID)
	defer unlockSender()

	p, hit := d.sendCredCache.get(accID)
	if !hit {
		var exp time.Time
		p, exp, err = d.taskCredentialWithExpiry(r.Context(), taskSender{ID: accID, Sender: mailItem.Sender})
		if err != nil {
			writeExtErr(w, http.StatusBadRequest, err.Error())
			return
		}
		d.sendCredCache.put(accID, p, exp)
	}
	defer func() {
		p.token = ""
		p.smtp = nil
	}()

	// Persist conservative unknown log before any submission bytes leave the host.
	tx, err := d.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeExtErr(w, http.StatusInternalServerError, "记录发信日志失败")
		return
	}
	now := timestamp()
	res, err := tx.ExecContext(r.Context(), "INSERT INTO items(kind,sender,recipient,subject,label,updated) VALUES('log',?,?,?,?,?)",
		mailItem.Sender, mailItem.Recipient, mailItem.Subject, "API 提交，状态待核对", now)
	if err != nil {
		_ = tx.Rollback()
		writeExtErr(w, http.StatusInternalServerError, "写入发信日志失败")
		return
	}
	logID, _ := res.LastInsertId()
	if _, err = tx.ExecContext(r.Context(), "INSERT INTO delivery_results(log_id,draft_id,revision,state) VALUES(?,NULL,'','unknown')", logID); err != nil {
		_ = tx.Rollback()
		writeExtErr(w, http.StatusInternalServerError, "写入发信结果失败")
		return
	}
	if _, err = tx.ExecContext(r.Context(), "INSERT INTO delivery_channels(log_id,channel) VALUES(?,?)", logID, p.transport); err != nil {
		_ = tx.Rollback()
		writeExtErr(w, http.StatusInternalServerError, "写入发信通道失败")
		return
	}
	if err = tx.Commit(); err != nil {
		writeExtErr(w, http.StatusInternalServerError, "提交发信日志失败")
		return
	}

	sendCtx, cancel := context.WithTimeout(context.Background(), 28*time.Second)
	defer cancel()
	if p.smtp != nil {
		err = d.sendSMTP(sendCtx, *p.smtp, mailItem, nil)
	} else if p.transport == "outlook" {
		err = submitOutlookMail(sendCtx, d.transport, p.token, mailItem, nil)
	} else {
		err = submitMail(sendCtx, d.transport, p.token, mailItem, nil)
	}
	state, label := taskResultMessage(err, p.transport)
	if state == "unauthorized" {
		d.sendCredCache.evict(accID)
	}
	finNow := timestamp()
	_, _ = d.db.Exec("UPDATE items SET label=?,updated=? WHERE id=? AND kind='log'", label, finNow, logID)
	_, _ = d.db.Exec("UPDATE delivery_results SET state=? WHERE log_id=?", state, logID)

	result := map[string]any{
		"logId":     logID,
		"state":     state,
		"channel":   p.transport,
		"message":   label,
		"sender":    mailItem.Sender,
		"recipient": mailItem.Recipient,
	}
	if err != nil {
		code := http.StatusBadGateway
		switch state {
		case "unauthorized":
			code = http.StatusUnauthorized
		case "throttled":
			code = http.StatusTooManyRequests
		case "rejected":
			code = http.StatusBadRequest
		}
		writeExtJSON(w, code, map[string]any{"ok": false, "error": label, "data": result})
		return
	}
	writeExtOK(w, result)
}

func (d *desk) handleExtTaskByID(w http.ResponseWriter, r *http.Request, tail string) {
	parts := strings.Split(tail, "/")
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		writeExtErr(w, http.StatusBadRequest, "无效的任务 ID")
		return
	}
	if len(parts) == 1 && r.Method == http.MethodGet {
		res, e := d.taskDetail(taskRequest{ID: id, Page: queryInt(r, "page", 1)})
		if e != nil {
			writeExtErr(w, http.StatusBadRequest, e.Error())
			return
		}
		writeExtOK(w, res)
		return
	}
	if len(parts) == 2 && r.Method == http.MethodPost {
		var updated string
		if e := d.db.QueryRow("SELECT updated FROM mail_tasks WHERE id=?", id).Scan(&updated); e != nil {
			writeExtErr(w, http.StatusNotFound, "任务不存在")
			return
		}
		var res any
		var e error
		switch parts[1] {
		case "start":
			res, e = d.startTask(r.Context(), taskRequest{ID: id, Updated: updated, Confirm: true}, false)
		case "resume":
			res, e = d.startTask(r.Context(), taskRequest{ID: id, Updated: updated, Confirm: true}, true)
		case "pause":
			res, e = d.controlTask(taskRequest{ID: id, Updated: updated}, "paused")
		case "cancel":
			res, e = d.controlTask(taskRequest{ID: id, Updated: updated}, "cancelled")
		default:
			writeExtErr(w, http.StatusNotFound, "不支持的任务操作")
			return
		}
		if e != nil {
			writeExtErr(w, http.StatusBadRequest, e.Error())
			return
		}
		writeExtOK(w, res)
		return
	}
	writeExtErr(w, http.StatusNotFound, "接口路径不存在或请求方法不支持")
}
