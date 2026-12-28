package main

import (
	"context"
	"crypto/x509"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

//go:embed site
var site embed.FS

type desk struct {
	db                *sql.DB
	auth              func(context.Context, string, string) (public.AuthResult, error)
	sessionLogin      func(context.Context, string, string, string, []byte, bool) (public.AuthResult, []byte, error)
	identityTransport http.RoundTripper
	volatile          map[int64]sessionRow
	lastAuthExpiry    time.Time
	transport         http.RoundTripper
	smtpDial          smtpDialer
	smtpExchange      func(context.Context, smtpConfig, *item, []attachment) error
	mu                sync.Mutex
	pending           *approval
	busy              bool
	credentialImport  credentialImportLease // guarded by mu; concurrent batches from one import only
	dir               string
	shutdown          func()
	closed            bool
	stopping          context.Context
	tasks             taskRuntime
	renewCancel       context.CancelFunc
	renewDone         chan struct{}
	renewCursor       int64
	authMetadata      map[int64]loginInfo // public allowlisted fields, keyed by auth revision
	qqMu              sync.Mutex
	qqCustomerGate    qqCustomerSaveGate
	qqRoster          qqRosterRuntime
	listenHost        string
	inboxMu           sync.Mutex
	inboxTokens       map[string]inboxCachedToken
	inboxSync         *inboxSyncRuntime
	authRecoverMu     sync.Mutex
	authRecover       *authRecoveryRuntime
	tokenFlight       keyedFlight[string]
	syncFlight        keyedFlight[inboxSyncAccountResult]
	hostPool          hostLimiter
	sendCredCache     taskCredentialCache
	senderLocks       keyedMutex
	imapDial          func(context.Context, string, string) (net.Conn, error)
	imapRoots         *x509.CertPool
	imapHostOverride  string
	imapPortOverride  int
}

type apiRequest struct {
	action
	SaveKey        string
	Rows           []item
	Files          []attachment
	Prefs          preferences
	Credential     credentialInput
	SMTP           smtpConfig
	ImportOptions  *credentialImportOptions
	Customers      customerRequest
	Task           taskRequest
	SessionUpdated string
	QQ             qqRosterRequest
	TemplateConfig *templateEditConfig
	Inbox          inboxRequest
	ExternalAPI    externalAPIRequest
	Copy           copyLibraryRequest
	AuthRecover    authRecoveryRequest
}

func (d *desk) handle(ctx context.Context, op string, a action) (any, error) {
	return d.api(ctx, op, apiRequest{action: a})
}

func (d *desk) api(ctx context.Context, op string, q apiRequest) (any, error) {
	a := q.action
	switch op {
	case "verify", "login", "refreshLogin", "authRecoverStart", "credentialRetention", "updateCredential", "connectCredential", "importCredentials", "connectSMTP", "smtpSetupCheck", "forgetLogin", "editAccount", "removeAccounts", "delete", "config", "quit", "taskStart", "taskResume":
		if err := d.cancelAuthorizationRenewal(ctx); err != nil {
			return nil, err
		}
	}
	switch op {
	case "qqRosterPreview", "qqRosterRefilter", "qqRosterState", "qqRosterSource", "qqRosterConnect", "qqRosterGroups", "qqRosterStart", "qqRosterStatus", "qqRosterCancel", "qqRosterDisconnect", "qqRosterList", "qqRosterExport", "qqRosterCustomerPreview", "qqRosterCustomerImport":
		return d.qqRosterAPI(ctx, op, q.QQ)
	case "customersList", "customersPreview", "customersImport", "customersSave", "customersDelete", "customersDelivery":
		return d.customersAPI(ctx, op, q.Customers)
	case "tasksList", "taskAudiencePreview", "taskCreate", "taskDetail", "taskStart", "taskPause", "taskResume", "taskCancel", "taskDelete":
		return d.tasksAPI(ctx, op, q.Task)
	case "inboxAccounts", "inboxMessages", "inboxMessageDetail", "inboxSyncOne", "inboxSyncAllStart", "inboxSyncStatus", "inboxSyncCancel":
		return d.inboxAPI(ctx, op, q.Inbox)
	case "externalAPIStatus", "externalAPISave", "externalAPIRotate":
		return d.externalAPIAdmin(op, q.ExternalAPI)
	case "copiesList", "copiesSave", "copiesImport", "copiesDelete":
		return d.copyLibraryAPI(ctx, op, q.Copy)
	case "authRecoverStart", "authRecoverStatus", "authRecoverCancel":
		return d.authRecoverAPI(ctx, op, q.AuthRecover)
	case "home":
		return workspace(d.db)
	case "list":
		if a.Item.Kind == "" {
			a.Item.Kind = "account"
		}
		raw, err := visibleRows(d.db, a)
		if err != nil {
			return nil, err
		}
		return d.accountSessions(raw)
	case "suggest":
		return suggestions(d.db, a.Query)
	case "recent":
		if !draftAddress(a.Query) {
			return []string{}, nil
		}
		return readStrings(d.db, `SELECT recipient FROM items WHERE kind='log' AND label IN ('Graph 已接受','Outlook 已接受','SMTP 已接受')
		 AND recipient<>'' AND instr(lower(recipient),lower(?))>0 GROUP BY recipient COLLATE NOCASE
		 ORDER BY max(updated) DESC LIMIT 8`, a.Query)
	case "inspect":
		return inspectAddresses(d.db, a.Text)
	case "add":
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.busy {
			return nil, errors.New("请先完成正在进行的登录、SMTP 验证或发送，再添加邮箱")
		}
		return addAddresses(d.db, a)
	case "editAccount", "removeAccounts":
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.inUseLocked() {
			return nil, errors.New("请先完成或取消正在进行的登录、SMTP 验证或发送")
		}
		var oldSender string
		if op == "editAccount" && len(q.Rows) == 1 {
			_ = d.db.QueryRow("SELECT sender FROM items WHERE id=? AND kind='account'", q.Rows[0].ID).Scan(&oldSender)
		}
		raw, err := maintainAccounts(d.db, op, q.Rows, a)
		if err == nil && (op == "removeAccounts" || !strings.EqualFold(oldSender, strings.TrimSpace(a.Item.Sender))) {
			ids := make([]int64, 0, len(q.Rows))
			for _, row := range q.Rows {
				delete(d.volatile, row.ID)
				ids = append(ids, row.ID)
			}
			d.clearInboxTokensFor(ids...)
		}
		return raw, err
	case "default", "regroup":
		return maintainAccounts(d.db, op, q.Rows, a)
	case "groupPreview", "changeGroup":
		return changeGroup(d.db, a, op == "changeGroup")
	case "signature", "setSignature":
		return signature(d.db, a, op == "setSignature")
	case "signatureInfo":
		return signatureInfo(d.db, a.Item.Sender)
	case "verify":
		return d.verifyWith(ctx, a.Item, loginOptions{Remember: a.Remember, Force: a.Force})
	case "sessionStatus":
		return d.sessionInfo(a.Item)
	case "forgetLogin":
		return d.forgetLogin(a.Item)
	case "connectCredential":
		return d.connectCredential(ctx, q.Credential, a.Text, a.Remember)
	case "credentialInfo":
		return d.credentialInfo(a.Item)
	case "credentialRetention":
		return d.credentialRetention(ctx, a.Item, q.SessionUpdated, a.Remember)
	case "updateCredential":
		return d.updateCredential(ctx, a.Item, q.Credential, a.Remember)
	case "refreshLogin":
		rows := q.Rows
		if len(rows) == 0 && a.Item.ID > 0 {
			rows = []item{a.Item}
		}
		return d.refreshLogins(ctx, rows)
	case "connectSMTP":
		return d.connectSMTP(ctx, a.Item, q.SMTP, a.Remember)
	case "smtpSettings":
		return d.smtpSettings(a.Item)
	case "smtpSetupInfo":
		return d.smtpSetupInfo(a.Item)
	case "smtpSetupCheck":
		return d.smtpSetupCheck(ctx, a.Item)
	case "importCredentials":
		return d.importCredentialsWith(ctx, a.Text, q.Credential.Tenant, q.ImportOptions)
	case "save":
		return saveRequestWithTemplateConfig(d.db, a.Item, q.Files, q.SaveKey, q.TemplateConfig)
	case "templateConfig":
		return readTemplateEditConfig(d.db, a.Item)
	case "linkedDraft":
		return linkedDraft(d.db, a.Item)
	case "reportSent", "undoReport":
		return d.reportSent(a.Item, a.ReportedAt, op == "undoReport")
	case "files":
		return draftFiles(d.db, a.Item)
	case "delete":
		if a.Item.Kind == "account" {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.inUseLocked() {
				return nil, errors.New("请先完成或取消正在进行的登录、SMTP 验证或发送")
			}
			raw, err := maintainAccounts(d.db, "removeAccounts", []item{a.Item}, a)
			if err == nil {
				delete(d.volatile, a.Item.ID)
				d.clearInboxTokensFor(a.Item.ID)
			}
			return raw, err
		}
		if a.Item.Kind == "log" {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.busy {
				return nil, errors.New("邮件正在提交或核对，请稍后再删除记录")
			}
		}
		res, err := d.db.Exec("DELETE FROM items WHERE id=? AND kind=? AND updated=?", a.Item.ID, a.Item.Kind, a.Item.Updated)
		if err != nil {
			return nil, err
		}
		return true, changed(res)
	case "config":
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.inUseLocked() {
			return nil, errors.New("请先完成或取消正在进行的登录和发送")
		}
		return setRegistration(d.db, a.Text, a.Tenant)
	case "prefs":
		return writePreferences(d.db, q.Prefs)
	case "backup":
		if d.dir == "" {
			return nil, errors.New("此运行模式暂不支持备份")
		}
		return snapshot(ctx, d.db, d.dir)
	case "preview":
		raw, err := previewMessageForUser(d.db, a.Item, q.Files)
		if err != nil {
			return nil, err
		}
		info, err := d.sessionInfo(item{Sender: a.Item.Sender})
		if err != nil {
			return nil, err
		}
		if info.State == "none" {
			return raw, nil
		}
		b, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var result map[string]any
		if err = json.Unmarshal(b, &result); err != nil {
			return nil, err
		}
		result["Login"] = info
		return result, nil
	case "login":
		return d.approveAfterReview(ctx, a.Item, q.Files, a.Reviewed, a.ReportedAt, loginOptions{Remember: a.Remember, Force: a.Force})
	case "confirm", "cancel":
		return d.finish(ctx, a.Ticket, op == "confirm")
	case "quit":
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.inUseLocked() {
			return nil, errors.New("请先完成或取消正在进行的登录和发送")
		}
		if d.shutdown == nil {
			return nil, errors.New("运行环境不支持从页面退出")
		}
		d.closed = true
		d.shutdown()
		return true, nil
	}
	return nil, errors.New("不支持的操作")
}

func (d *desk) router(host string) http.Handler {
	d.mu.Lock()
	if d.listenHost == "" && host != "" {
		d.listenHost = host
	}
	d.mu.Unlock()
	root, _ := fs.Sub(site, "site")
	assets := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "local only", 403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			d.handleExternalAPI(w, r, host)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; connect-src 'self'")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				http.Error(w, "method", 405)
				return
			}
			if r.URL.Path == "/health" {
				io.WriteString(w, "MailDesk/3")
				return
			}
			if r.URL.Path != "/" && strings.HasSuffix(r.URL.Path, "/") {
				http.NotFound(w, r)
				return
			}
			assets.ServeHTTP(w, r)
			return
		}
		if r.Method != "POST" || r.Header.Get("Origin") != "http://"+host || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Maildesk") != "3" {
			http.Error(w, "请从本机的 MailDesk 窗口操作", 403)
			return
		}
		op := strings.TrimPrefix(r.URL.Path, "/api/")
		limit := int64(1 << 20)
		switch op {
		case "add", "inspect":
			limit = 68 << 20
		case "login", "save", "preview", "importCredentials":
			limit = 4 << 20
		case "customersPreview", "customersImport":
			limit = 8 << 20
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		dec.DisallowUnknownFields()
		var q apiRequest
		if dec.Decode(&q) != nil || dec.Decode(&struct{}{}) != io.EOF {
			http.Error(w, "数据格式不正确或超出大小限制", 400)
			return
		}
		value, err := d.api(r.Context(), op, q)
		if err != nil {
			if op == "confirm" {
				h.Set("X-Maildesk-Outcome", deliveryState(err))
			}
			// Avoid returning raw SQL and local paths on database failures.
			var dbFailure interface{ Code() int }
			if errors.As(err, &dbFailure) {
				http.Error(w, fmt.Sprintf("本地存储暂时不可用（%d），请检查空间并稍后重试", dbFailure.Code()), 500)
			} else {
				http.Error(w, err.Error(), 400)
			}
			return
		}
		h.Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	})
}
