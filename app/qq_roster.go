package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxQQRosterGroups        = 200
	maxQQRosterRows          = 250000
	maxQQRosterBody          = 32 << 20
	maxQQRosterLevelAccounts = 10000
	defaultQQLevelWorkers    = 2
	maxQQLevelWorkers        = 32
)

type qqRosterRequest struct {
	Endpoint, Token                  string
	UseDetected                      bool
	ConnectionID, JobID, SnapshotKey string
	GroupIDs                         []string
	ExcludeAdmins                    *bool
	SkipSelf, SkipBots               bool
	Page, PageSize                   int
	Query, Format, Group             string
	AcceptCandidates                 bool
	PreviewKey                       string
	Confirm                          bool
	MinimumQQLevel                   int
	LevelWorkers                     int
	ForceLevelRefresh                bool
	AutoSaveCustomers                bool
	CustomerGroup                    string
}
type qqRosterIdentity struct {
	UserID   string `json:"userID"`
	Nickname string `json:"nickname"`
}
type qqRosterGroup struct {
	GroupID     string `json:"groupID"`
	Name        string `json:"name"`
	MemberCount int    `json:"memberCount"`
	Fetched     bool   `json:"fetched,omitempty"`
	FetchedAt   string `json:"fetchedAt,omitempty"`
	SavedCount  int    `json:"savedCount,omitempty"`
}
type qqRosterMemberSource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}
type qqRosterPerson struct {
	QQ              string                 `json:"qq"`
	Name            string                 `json:"name"`
	Nickname        string                 `json:"nickname"`
	Card            string                 `json:"card"`
	EmailCandidate  string                 `json:"emailCandidate"`
	SourceGroupID   string                 `json:"sourceGroupID"`
	SourceGroupName string                 `json:"sourceGroupName"`
	SourceCount     int                    `json:"sourceCount"`
	Role            string                 `json:"role"`
	Groups          []qqRosterMemberSource `json:"groups"`
	QQLevel         *int                   `json:"qqLevel,omitempty"`
	LevelCheckedAt  string                 `json:"levelCheckedAt,omitempty"`
	LevelSource     string                 `json:"levelSource"`
	LevelState      string                 `json:"levelState"`
}
type qqRosterOptions struct {
	GroupIDs          []string `json:"groupIDs"`
	ExcludeAdmins     bool     `json:"excludeAdmins"`
	SkipSelf          bool     `json:"skipSelf"`
	SkipBots          bool     `json:"skipBots"`
	MinimumQQLevel    int      `json:"minimumQQLevel"`
	LevelWorkers      int      `json:"levelWorkers"`
	ForceLevelRefresh bool     `json:"forceLevelRefresh"`
	AutoSaveCustomers bool     `json:"autoSaveCustomers"`
	CustomerGroup     string   `json:"customerGroup"`
}
type qqRosterSnapshot struct {
	Key               string                `json:"snapshotKey"`
	JobID             string                `json:"jobID"`
	ConnectionID      string                `json:"connectionID"`
	Identity          qqRosterIdentity      `json:"identity"`
	Groups            []qqRosterGroup       `json:"groups"`
	People            []qqRosterPerson      `json:"people"`
	EvaluatedPeople   []qqRosterPerson      `json:"-"`
	CanRefilterLevels bool                  `json:"canRefilterLevels"`
	RawRows           int                   `json:"rawRows"`
	ExcludedAccounts  int                   `json:"excludedAccounts"`
	InvalidRows       int                   `json:"invalidRows"`
	Warnings          []string              `json:"warnings"`
	Created           string                `json:"created"`
	Expires           string                `json:"expires"`
	Options           qqRosterOptions       `json:"options"`
	LevelTotal        int                   `json:"levelTotal"`
	LevelChecked      int                   `json:"levelChecked"`
	ExcludedLowLevel  int                   `json:"excludedLowLevel"`
	UnknownLevel      int                   `json:"unknownLevel"`
	CacheHits         int                   `json:"cacheHits"`
	FreshChecks       int                   `json:"freshChecks"`
	PendingLevel      int                   `json:"pendingLevel"`
	CustomerSave      *qqCustomerSaveReport `json:"customerSave,omitempty"`
}
type qqRosterPreviewSnapshot struct {
	ConnectionID     string           `json:"connectionID"`
	JobID            string           `json:"jobID"`
	Identity         qqRosterIdentity `json:"identity"`
	People           []qqRosterPerson `json:"people"`
	Options          qqRosterOptions  `json:"options"`
	RawRows          int              `json:"rawRows"`
	ExcludedAccounts int              `json:"excludedAccounts"`
	LevelTotal       int              `json:"levelTotal"`
	LevelChecked     int              `json:"levelChecked"`
	CacheHits        int              `json:"cacheHits"`
	FreshChecks      int              `json:"freshChecks"`
	ExcludedLowLevel int              `json:"excludedLowLevel"`
	UnknownLevel     int              `json:"unknownLevel"`
	PendingLevel     int              `json:"pendingLevel"`
	Created          string           `json:"created"`
}
type qqRosterConnection struct {
	id       string
	identity qqRosterIdentity
	groups   []qqRosterGroup
	client   *qqRosterClient
}
type qqRosterJob struct {
	id, connectionID, state, phase, created, updated, expires, error                     string
	totalGroups, completedGroups, rawRows, uniqueAccounts, excludedAccounts, invalidRows int
	warnings                                                                             []string
	cancel                                                                               context.CancelFunc
	done                                                                                 chan struct{}
	groupIDs                                                                             []string
	options                                                                              qqRosterOptions
	levelTotal, levelChecked, excludedLowLevel, unknownLevel                             int
	cacheHits, freshChecks, pendingLevel                                                 int
}
type qqRosterRuntime struct {
	connection    *qqRosterConnection
	job           *qqRosterJob
	snapshot      *qqRosterSnapshot
	preview       *qqRosterPreviewSnapshot
	generation    uint64
	connecting    bool
	connectCancel context.CancelFunc
	workerDone    chan struct{}
}
type qqRosterClient struct {
	base  string
	token string
	http  *http.Client
}
type qqRosterRetryError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *qqRosterRetryError) Error() string {
	return "OneBot 暂时限流或不可用，正在按限额退避"
}
func qqRosterRetryAfter(raw string) time.Duration {
	if seconds, e := strconv.ParseInt(raw, 10, 64); e == nil && seconds > 0 {
		// Values beyond the local budget are never shortened into an early
		// retry. Saturation avoids duration overflow before the caller rejects.
		return time.Duration(min(seconds, 3600)) * time.Second
	}
	if len(raw) > 0 && strings.IndexFunc(raw, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
		return time.Hour
	}
	if at, e := http.ParseTime(raw); e == nil {
		return max(0, time.Until(at))
	}
	return 0
}

type qqRosterStatus struct {
	CustomerSave      *qqCustomerSaveReport `json:"customerSave,omitempty"`
	CanRefilterLevels bool                  `json:"canRefilterLevels"`
	GroupIDs          []string              `json:"groupIDs"`
	ConnectionID      string                `json:"connectionID"`
	JobID             string                `json:"jobID"`
	SnapshotKey       string                `json:"snapshotKey"`
	State             string                `json:"state"`
	Phase             string                `json:"phase"`
	CompletedGroups   int                   `json:"completedGroups"`
	TotalGroups       int                   `json:"totalGroups"`
	RawRows           int                   `json:"rawRows"`
	UniqueAccounts    int                   `json:"uniqueAccounts"`
	ExcludedAccounts  int                   `json:"excludedAccounts"`
	InvalidRows       int                   `json:"invalidRows"`
	Warnings          []string              `json:"warnings"`
	Error             string                `json:"error"`
	Created           string                `json:"created"`
	Updated           string                `json:"updated"`
	Expires           string                `json:"expires"`
	Items             []qqRosterPerson      `json:"items"`
	Total             int                   `json:"total"`
	Page              int                   `json:"page"`
	PageSize          int                   `json:"pageSize"`
	Options           qqRosterOptions       `json:"options"`
	LevelTotal        int                   `json:"levelTotal"`
	LevelChecked      int                   `json:"levelChecked"`
	ExcludedLowLevel  int                   `json:"excludedLowLevel"`
	UnknownLevel      int                   `json:"unknownLevel"`
	CacheHits         int                   `json:"cacheHits"`
	FreshChecks       int                   `json:"freshChecks"`
	PendingLevel      int                   `json:"pendingLevel"`
}

func qqRosterID(raw json.RawMessage) (string, error) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return "", errors.New("QQ 标识格式异常")
		}
		text = strings.TrimSpace(text)
	} else {
		text = string(raw)
	}
	if len(text) < 1 || len(text) > 20 {
		return "", errors.New("QQ 标识应为有效数字")
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return "", errors.New("QQ 标识应为有效数字")
		}
	}
	text = strings.TrimLeft(text, "0")
	n, err := strconv.ParseUint(text, 10, 63)
	if err != nil || n == 0 {
		return "", errors.New("QQ 标识超出可用范围")
	}
	return text, nil
}
func validQQRosterID(text string) bool {
	got, err := qqRosterID(json.RawMessage(strconv.Quote(text)))
	return err == nil && got == text
}
func normalizeQQRosterEndpoint(raw string) (string, error) {
	fail := errors.New("OneBot 地址只支持本机 HTTP，例如 http://127.0.0.1:3000")
	if len(raw) > 2048 {
		return "", fail
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" {
		return "", fail
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", fail
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return "", fail
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", fail
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				return "", fail
			}
		}
	}
	u.Host = net.JoinHostPort(ip.String(), port)
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}
func newQQRosterClient(endpoint, token string) (*qqRosterClient, error) {
	base, err := normalizeQQRosterEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if len(token) > 16384 || strings.IndexFunc(token, func(c rune) bool { return unicode.IsControl(c) }) >= 0 {
		return nil, errors.New("OneBot Token 格式异常")
	}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 6 * time.Second}).DialContext, DisableKeepAlives: true, ResponseHeaderTimeout: 20 * time.Second}
	return &qqRosterClient{base: base, token: token, http: &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *qqRosterClient) call(ctx context.Context, action string, payload any, dest any) error {
	switch action {
	case "get_login_info", "get_group_list", "get_group_member_list", "get_group_member_info":
	default:
		return errors.New("不支持的 QQ 只读接口")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("QQ群请求参数异常")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+action, strings.NewReader(string(body)))
	if err != nil {
		return errors.New("创建QQ群请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("连接本机 OneBot 失败，请确认服务和端口")
	}
	defer res.Body.Close()
	if res.StatusCode == 429 || res.StatusCode == 503 {
		return &qqRosterRetryError{Status: res.StatusCode, RetryAfter: qqRosterRetryAfter(res.Header.Get("Retry-After"))}
	}
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return errors.New("OneBot 拒绝连接，请核对 Token")
	}
	if res.StatusCode != 200 {
		return errors.New("OneBot 请求未成功，请检查服务状态")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxQQRosterBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("读取 OneBot 响应失败")
	}
	if len(raw) > maxQQRosterBody {
		return errors.New("OneBot 响应超过 32 MiB 限制")
	}
	var envelope struct {
		Status  string          `json:"status"`
		Retcode *int            `json:"retcode"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Status != "ok" || envelope.Retcode == nil || *envelope.Retcode != 0 {
		return errors.New("OneBot 未完成读取，请确认 QQ 已登录及接口可用")
	}
	if string(envelope.Data) == "null" || len(envelope.Data) == 0 || json.Unmarshal(envelope.Data, dest) != nil {
		return errors.New("OneBot 返回的数据格式异常")
	}
	return nil
}
func (c *qqRosterClient) identity(ctx context.Context) (qqRosterIdentity, error) {
	var raw struct {
		UserID   json.RawMessage `json:"user_id"`
		Nickname string          `json:"nickname"`
	}
	if err := c.call(ctx, "get_login_info", struct{}{}, &raw); err != nil {
		return qqRosterIdentity{}, err
	}
	id, err := qqRosterID(raw.UserID)
	if err != nil {
		return qqRosterIdentity{}, err
	}
	if len(raw.Nickname) > 4096 {
		return qqRosterIdentity{}, errors.New("QQ 登录信息过长")
	}
	return qqRosterIdentity{UserID: id, Nickname: raw.Nickname}, nil
}
func (c *qqRosterClient) groups(ctx context.Context) ([]qqRosterGroup, error) {
	var rows []struct {
		GroupID     json.RawMessage `json:"group_id"`
		Name        string          `json:"group_name"`
		MemberCount int             `json:"member_count"`
	}
	if err := c.call(ctx, "get_group_list", map[string]any{"no_cache": true}, &rows); err != nil {
		return nil, err
	}
	if len(rows) > 10000 {
		return nil, errors.New("群列表超过 10000 个限制")
	}
	groups := []qqRosterGroup{}
	seen := map[string]bool{}
	for _, r := range rows {
		id, err := qqRosterID(r.GroupID)
		if err != nil || r.MemberCount < 0 || len(r.Name) > 4096 {
			return nil, errors.New("QQ群列表数据异常")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		groups = append(groups, qqRosterGroup{GroupID: id, Name: r.Name, MemberCount: r.MemberCount})
	}
	sort.Slice(groups, func(i, j int) bool { return qqRosterLess(groups[i].GroupID, groups[j].GroupID) })
	return groups, nil
}

// Account-level metadata comes only from the profile request. The member-list
// "level" is a per-group rank and its "qq_level" is a placeholder in LLBot.
// A literal zero from a successful profile response is a valid known level.
func qqRosterAccountLevel(raw json.RawMessage) *int {
	if len(raw) == 0 {
		return nil
	}
	var text string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &text) != nil {
			return nil
		}
	} else {
		text = string(raw)
	}
	if len(text) == 0 || len(text) > 16 {
		return nil
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return nil
		}
	}
	text = strings.TrimLeft(text, "0")
	if text == "" {
		text = "0"
	}
	n, err := strconv.Atoi(text)
	if err != nil || n > 999 {
		return nil
	}
	return &n
}
func (c *qqRosterClient) accountLevel(ctx context.Context, groupID, userID string) (*int, error) {
	var raw struct {
		UserID  json.RawMessage `json:"user_id"`
		GroupID json.RawMessage `json:"group_id"`
		QQLevel json.RawMessage `json:"qq_level"`
	}
	if err := c.call(ctx, "get_group_member_info", map[string]any{"group_id": groupID, "user_id": userID, "no_cache": false}, &raw); err != nil {
		return nil, err
	}
	got, err := qqRosterID(raw.UserID)
	if err != nil || got != userID {
		return nil, errors.New("QQ 账号等级资料身份不一致，本轮结果未保留")
	}
	if len(raw.GroupID) > 0 && string(raw.GroupID) != "null" {
		got, err = qqRosterID(raw.GroupID)
		if err != nil || got != groupID {
			return nil, errors.New("QQ 账号等级资料来源群不一致，本轮结果未保留")
		}
	}
	return qqRosterAccountLevel(raw.QQLevel), nil
}
func qqRosterLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
func qqRosterConnectionPublic(c *qqRosterConnection) any {
	return map[string]any{"connected": true, "connectionID": c.id, "identity": c.identity, "groups": append([]qqRosterGroup{}, c.groups...)}
}

func (d *desk) qqRosterAPI(ctx context.Context, op string, q qqRosterRequest) (any, error) {
	switch op {
	case "qqRosterConnect":
		return d.qqRosterConnect(ctx, q)
	case "qqRosterGroups":
		return d.qqRosterGroups(ctx, q)
	case "qqRosterStart":
		return d.qqRosterStart(ctx, q)
	case "qqRosterStatus":
		d.qqMu.Lock()
		defer d.qqMu.Unlock()
		return d.qqRosterStatusLocked(q)
	case "qqRosterCancel":
		return d.qqRosterCancel(q)
	case "qqRosterDisconnect":
		return d.qqRosterDisconnect(q)
	default:
		return d.qqRosterExtras(ctx, op, q)
	}
}
func (d *desk) qqRosterConnect(ctx context.Context, q qqRosterRequest) (any, error) {
	endpoint, token := q.Endpoint, q.Token
	if q.UseDetected {
		detected, err := detectQQRosterSource()
		if err != nil {
			return nil, err
		}
		if !detected.Found {
			return nil, errors.New("没有找到本机 OneBot 配置，请手动填写地址和 Token")
		}
		endpoint, token = detected.Endpoint, detected.Token
	}
	client, err := newQQRosterClient(endpoint, token)
	if err != nil {
		return nil, err
	}
	parent, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if d.stopping != nil {
		stop := context.AfterFunc(d.stopping, cancel)
		defer stop()
	}
	ctx = parent
	d.qqMu.Lock()
	if d.qqRoster.connecting || d.qqRoster.job != nil && d.qqRoster.job.state == "running" {
		d.qqMu.Unlock()
		return nil, errors.New("请先停止正在进行的QQ群读取")
	}
	if done := d.qqRoster.workerDone; done != nil {
		select {
		case <-done:
		default:
			d.qqMu.Unlock()
			return nil, errors.New("QQ群读取正在停止，请稍后连接")
		}
	}
	d.qqRoster.generation++
	generation := d.qqRoster.generation
	d.qqRoster.connecting = true
	d.qqRoster.connectCancel = cancel
	d.qqMu.Unlock()
	defer func() {
		d.qqMu.Lock()
		if d.qqRoster.generation == generation {
			d.qqRoster.connecting = false
			d.qqRoster.connectCancel = nil
		}
		d.qqMu.Unlock()
	}()
	identity, err := client.identity(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := client.groups(ctx)
	if err != nil {
		return nil, err
	}
	last, err := client.identity(ctx)
	if err != nil {
		return nil, err
	}
	if last.UserID != identity.UserID {
		return nil, errors.New("QQ 登录账号已切换，请重新连接")
	}
	c := &qqRosterConnection{id: rand.Text(), identity: identity, groups: groups, client: client}
	d.qqMu.Lock()
	if generation != d.qqRoster.generation || ctx.Err() != nil {
		d.qqMu.Unlock()
		return nil, errors.New("连接已取消，请重新连接")
	}
	d.qqRoster.connection = c
	d.qqRoster.job = nil
	d.qqRoster.snapshot = nil
	d.qqRoster.preview = nil
	result := qqRosterConnectionPublic(c).(map[string]any)
	d.qqMu.Unlock()
	result["groups"] = annotateFetchedQQGroups(d.db, result["groups"].([]qqRosterGroup))
	return result, nil
}
func (d *desk) qqRosterGroups(ctx context.Context, q qqRosterRequest) (any, error) {
	d.qqMu.Lock()
	c := d.qqRoster.connection
	if c == nil || q.ConnectionID != c.id {
		d.qqMu.Unlock()
		return nil, errors.New("QQ群连接已变化，请重新连接")
	}
	if d.qqRoster.connecting || d.qqRoster.job != nil && d.qqRoster.job.state == "running" {
		d.qqMu.Unlock()
		return nil, errors.New("请等待读取完成或停止后刷新群列表")
	}
	d.qqMu.Unlock()
	identity, err := c.client.identity(ctx)
	if err != nil {
		return nil, err
	}
	if identity.UserID != c.identity.UserID {
		return nil, errors.New("QQ 登录账号已切换，请重新连接")
	}
	groups, err := c.client.groups(ctx)
	if err != nil {
		return nil, err
	}
	last, err := c.client.identity(ctx)
	if err != nil {
		return nil, err
	}
	if last.UserID != c.identity.UserID {
		return nil, errors.New("QQ 登录账号已切换，请重新连接")
	}
	d.qqMu.Lock()
	if d.qqRoster.connection != c || d.qqRoster.job != nil && d.qqRoster.job.state == "running" {
		d.qqMu.Unlock()
		return nil, errors.New("QQ群连接或读取状态已变化，请刷新")
	}
	c.groups = groups
	d.qqRoster.snapshot = nil
	d.qqRoster.preview = nil
	d.qqRoster.job = nil
	result := qqRosterConnectionPublic(c).(map[string]any)
	d.qqMu.Unlock()
	result["groups"] = annotateFetchedQQGroups(d.db, result["groups"].([]qqRosterGroup))
	return result, nil
}
func (d *desk) qqRosterStart(ctx context.Context, q qqRosterRequest) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !q.Confirm {
		return nil, errors.New("请核对所选群及过滤条件后确认读取成员")
	}
	if q.MinimumQQLevel < 0 || q.MinimumQQLevel > 999 {
		return nil, errors.New("最低 QQ 账号等级应为 0 到 999 的整数，0 表示关闭筛选")
	}
	if q.LevelWorkers == 0 {
		q.LevelWorkers = defaultQQLevelWorkers
	}
	if q.LevelWorkers < 1 || q.LevelWorkers > maxQQLevelWorkers {
		return nil, errors.New("等级查询并发数应为 1 到 32 的整数")
	}
	if q.AutoSaveCustomers {
		q.CustomerGroup = strings.TrimSpace(q.CustomerGroup)
		if q.CustomerGroup == "" {
			q.CustomerGroup = "QQ群成员"
		}
		if !validLabel(q.CustomerGroup) {
			return nil, errors.New("请填写有效的客户分组名")
		}
	}
	if len(q.GroupIDs) == 0 || len(q.GroupIDs) > maxQQRosterGroups {
		return nil, errors.New("请选择 1 到 200 个群读取")
	}
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	c := d.qqRoster.connection
	if c == nil || q.ConnectionID != c.id || d.qqRoster.connecting {
		return nil, errors.New("QQ群连接已变化，请重新连接")
	}
	if d.qqRoster.job != nil && d.qqRoster.job.state == "running" {
		return nil, errors.New("已有QQ群读取任务，请先停止")
	}
	if done := d.qqRoster.workerDone; done != nil {
		select {
		case <-done:
		default:
			return nil, errors.New("QQ群读取正在停止，请稍后再开始")
		}
	}
	selected := []qqRosterGroup{}
	ids := map[string]bool{}
	for _, id := range q.GroupIDs {
		if !validQQRosterID(id) || ids[id] {
			return nil, errors.New("所选群号格式异常或重复")
		}
		ids[id] = true
		found := false
		for _, g := range c.groups {
			if g.GroupID == id {
				selected = append(selected, g)
				found = true
				break
			}
		}
		if !found {
			return nil, errors.New("所选群不在当前已加入列表，请刷新群列表")
		}
	}
	sort.Slice(selected, func(i, j int) bool { return qqRosterLess(selected[i].GroupID, selected[j].GroupID) })
	options := qqRosterOptions{ExcludeAdmins: true, SkipSelf: q.SkipSelf, SkipBots: q.SkipBots, MinimumQQLevel: q.MinimumQQLevel, LevelWorkers: q.LevelWorkers, ForceLevelRefresh: q.ForceLevelRefresh, AutoSaveCustomers: q.AutoSaveCustomers, CustomerGroup: q.CustomerGroup}
	if q.ExcludeAdmins != nil {
		options.ExcludeAdmins = *q.ExcludeAdmins
	}
	for _, g := range selected {
		options.GroupIDs = append(options.GroupIDs, g.GroupID)
	}
	parent := context.Background()
	if d.stopping != nil {
		parent = d.stopping
	}
	jobctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	now := timestamp()
	j := &qqRosterJob{id: rand.Text(), connectionID: c.id, state: "running", phase: "准备读取", created: now, updated: now, expires: time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339Nano), totalGroups: len(selected), warnings: []string{}, cancel: cancel, done: make(chan struct{})}
	j.groupIDs = append([]string{}, options.GroupIDs...)
	j.options = options
	j.options.GroupIDs = append([]string{}, options.GroupIDs...)
	d.qqRoster.job = j
	d.qqRoster.workerDone = j.done
	d.qqRoster.snapshot = nil
	d.qqRoster.preview = nil
	go d.runQQRoster(jobctx, c, j, selected, options)
	return d.qqRosterStatusLocked(qqRosterRequest{ConnectionID: c.id, JobID: j.id})
}
func (d *desk) qqRosterStatusLocked(q qqRosterRequest) (qqRosterStatus, error) {
	result := qqRosterStatus{Warnings: []string{}, Items: []qqRosterPerson{}, Page: 1, PageSize: 20}
	c, j := d.qqRoster.connection, d.qqRoster.job
	if c == nil || q.ConnectionID != c.id || j == nil || q.JobID != j.id {
		return result, errors.New("QQ群读取记录已变化，请重新获取")
	}
	result.ConnectionID, result.JobID, result.State, result.Phase = c.id, j.id, j.state, j.phase
	result.GroupIDs = append([]string{}, j.groupIDs...)
	result.Options = j.options
	result.Options.GroupIDs = append([]string{}, j.options.GroupIDs...)
	result.LevelTotal, result.LevelChecked, result.ExcludedLowLevel, result.UnknownLevel = j.levelTotal, j.levelChecked, j.excludedLowLevel, j.unknownLevel
	result.CacheHits, result.FreshChecks, result.PendingLevel = j.cacheHits, j.freshChecks, j.pendingLevel
	result.CompletedGroups, result.TotalGroups, result.RawRows, result.UniqueAccounts, result.ExcludedAccounts, result.InvalidRows = j.completedGroups, j.totalGroups, j.rawRows, j.uniqueAccounts, j.excludedAccounts, j.invalidRows
	result.Warnings = append(result.Warnings, j.warnings...)
	result.Error = j.error
	result.Created, result.Updated, result.Expires = j.created, j.updated, j.expires
	if j.state == "completed" && d.qqRoster.snapshot != nil {
		s := d.qqRoster.snapshot
		expiry, _ := time.Parse(time.RFC3339Nano, s.Expires)
		if !expiry.After(time.Now()) {
			return result, errors.New("QQ群预览已到期，请重新获取")
		}
		result.SnapshotKey = s.Key
		result.CustomerSave = cloneQQCustomerSaveReport(s.CustomerSave)
		result.CanRefilterLevels = s.CanRefilterLevels
		result.Total = len(s.People)
		result.PageSize = min(max(1, q.PageSize), 100)
		if q.PageSize <= 0 {
			result.PageSize = 20
		}
		result.Page = min(max(1, q.Page), max(1, (result.Total+result.PageSize-1)/result.PageSize))
		start := (result.Page - 1) * result.PageSize
		for _, p := range s.People[start:min(start+result.PageSize, result.Total)] {
			p.Groups = append([]qqRosterMemberSource{}, p.Groups...)
			if p.QQLevel != nil {
				level := *p.QQLevel
				p.QQLevel = &level
			}
			result.Items = append(result.Items, p)
		}
	}
	return result, nil
}
func (d *desk) qqRosterCancel(q qqRosterRequest) (any, error) {
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	j := d.qqRoster.job
	c := d.qqRoster.connection
	if c == nil || q.ConnectionID != c.id || j == nil || q.JobID != j.id {
		return nil, errors.New("QQ群读取记录已变化，请刷新")
	}
	if j.state == "running" {
		j.cancel()
		j.state = "cancelled"
		j.phase = "已停止"
		j.updated = timestamp()
		d.qqRoster.snapshot = nil
		d.qqRoster.preview = nil
	}
	return d.qqRosterStatusLocked(q)
}
func (d *desk) qqRosterDisconnect(q qqRosterRequest) (any, error) {
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	if d.qqRoster.connection != nil && q.ConnectionID != d.qqRoster.connection.id {
		return nil, errors.New("QQ群连接已变化，请刷新")
	}
	if d.qqRoster.job != nil {
		d.qqRoster.job.cancel()
	}
	if d.qqRoster.connectCancel != nil {
		d.qqRoster.connectCancel()
		d.qqRoster.connectCancel = nil
	}
	d.qqRoster.generation++
	d.qqRoster.connecting = false
	d.qqRoster.connection = nil
	d.qqRoster.job = nil
	d.qqRoster.snapshot = nil
	d.qqRoster.preview = nil
	return map[string]any{"connected": false}, nil
}
func (d *desk) stopQQRoster() {
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	if d.qqRoster.job != nil {
		d.qqRoster.job.cancel()
	}
	if d.qqRoster.connectCancel != nil {
		d.qqRoster.connectCancel()
		d.qqRoster.connectCancel = nil
	}
	d.qqRoster.generation++
	d.qqRoster.connection = nil
	d.qqRoster.snapshot = nil
	d.qqRoster.preview = nil
	d.qqRoster.job = nil
	d.qqRoster.connecting = false
}
func (d *desk) qqRosterSnapshot(q qqRosterRequest) (*qqRosterSnapshot, error) {
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	s, c, j := d.qqRoster.snapshot, d.qqRoster.connection, d.qqRoster.job
	if s == nil || c == nil || j == nil || j.state != "completed" || q.ConnectionID != c.id || q.JobID != j.id || q.SnapshotKey == "" || q.SnapshotKey != s.Key {
		return nil, errors.New("QQ群预览已变化，请重新读取并核对")
	}
	expiry, err := time.Parse(time.RFC3339Nano, s.Expires)
	if err != nil || !expiry.After(time.Now()) {
		return nil, errors.New("QQ群预览已到期，请重新读取")
	}
	copy := *s
	copy.CustomerSave = cloneQQCustomerSaveReport(s.CustomerSave)
	copy.Groups = append([]qqRosterGroup{}, s.Groups...)
	copy.Options.GroupIDs = append([]string{}, s.Options.GroupIDs...)
	copy.Warnings = append([]string{}, s.Warnings...)
	copy.People = make([]qqRosterPerson, len(s.People))
	for n, p := range s.People {
		p.Groups = append([]qqRosterMemberSource{}, p.Groups...)
		if p.QQLevel != nil {
			level := *p.QQLevel
			p.QQLevel = &level
		}
		copy.People[n] = p
	}
	copy.EvaluatedPeople = cloneQQRosterPeople(s.EvaluatedPeople)
	return &copy, nil
}
func cloneQQRosterPeople(people []qqRosterPerson) []qqRosterPerson {
	copy := make([]qqRosterPerson, len(people))
	for n, p := range people {
		p.Groups = append([]qqRosterMemberSource{}, p.Groups...)
		if p.QQLevel != nil {
			level := *p.QQLevel
			p.QQLevel = &level
		}
		copy[n] = p
	}
	return copy
}
func (d *desk) qqRosterPreview(q qqRosterRequest) (*qqRosterPreviewSnapshot, error) {
	d.qqMu.Lock()
	defer d.qqMu.Unlock()
	c, j, p := d.qqRoster.connection, d.qqRoster.job, d.qqRoster.preview
	if c == nil || j == nil || p == nil || q.ConnectionID != c.id || q.JobID != j.id || (j.state != "running" && j.state != "completed") {
		return nil, errors.New("成员预览尚未就绪或已失效，请等待群名单读取完成")
	}
	copy := *p
	copy.People = cloneQQRosterPeople(p.People)
	copy.Options.GroupIDs = append([]string{}, p.Options.GroupIDs...)
	return &copy, nil
}
func (d *desk) stopQQRosterAndWait(ctx context.Context) error {
	d.qqMu.Lock()
	done := d.qqRoster.workerDone
	d.qqMu.Unlock()
	d.stopQQRoster()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type qqRosterMember struct {
	GroupID  json.RawMessage `json:"group_id"`
	UserID   json.RawMessage `json:"user_id"`
	Nickname string          `json:"nickname"`
	Card     string          `json:"card"`
	Role     string          `json:"role"`
	IsRobot  bool            `json:"is_robot"`
}

func (d *desk) runQQRoster(ctx context.Context, c *qqRosterConnection, j *qqRosterJob, groups []qqRosterGroup, options qqRosterOptions) {
	defer close(j.done)
	defer j.cancel()
	people := map[string]*qqRosterPerson{}
	blocked := map[string]bool{}
	raw, invalid := 0, 0
	textBytes := 0
	warnings := []string{}
	levelTotal, levelChecked, excludedLowLevel, unknownLevel := 0, 0, 0, 0
	cacheHits, freshChecks := 0, 0
	evaluated := []qqRosterPerson{}
	freshCache := map[string]qqLevelCacheEntry{}
	discardPartialCache := false
	defer func() {
		// A user cancellation may retain already verified known levels, but only
		// after a bounded independent identity check. Fatal/schema failures and
		// identity changes never persist their partial result.
		if discardPartialCache || !errors.Is(ctx.Err(), context.Canceled) || len(freshCache) == 0 {
			return
		}
		cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		identity, err := c.client.identity(cleanup)
		if err == nil && identity.UserID == c.identity.UserID {
			_ = d.qqLevelCacheStore(cleanup, c.client.base, c.identity.UserID, freshCache, time.Now())
		}
	}()
	finish := func(err error) {
		var s *qqRosterSnapshot
		var save *qqCustomerSaveTx
		if err == nil {
			out := []qqRosterPerson{}
			for _, p := range evaluated {
				if p.LevelState == "passed" || p.LevelState == "unfiltered" {
					out = append(out, p)
				}
			}
			sort.Slice(out, func(a, b int) bool { return qqRosterLess(out[a].QQ, out[b].QQ) })
			s = &qqRosterSnapshot{Key: rand.Text(), JobID: j.id, ConnectionID: c.id, Identity: c.identity, Groups: append([]qqRosterGroup{}, groups...), People: out, RawRows: raw, ExcludedAccounts: len(blocked), InvalidRows: invalid, Warnings: append([]string{}, warnings...), Created: timestamp(), Expires: time.Now().Add(30 * time.Minute).UTC().Format(time.RFC3339Nano), Options: options, LevelTotal: levelTotal, LevelChecked: levelChecked, ExcludedLowLevel: excludedLowLevel, UnknownLevel: unknownLevel, EvaluatedPeople: cloneQQRosterPeople(evaluated), CacheHits: cacheHits, FreshChecks: freshChecks, CanRefilterLevels: options.MinimumQQLevel > 0}
			if options.AutoSaveCustomers {
				d.qqMu.Lock()
				current := d.qqRoster.job == j && d.qqRoster.connection == c && j.state == "running"
				if current {
					j.phase, j.updated = "保存客户到数据库", timestamp()
				}
				d.qqMu.Unlock()
				if !current {
					return
				}
				var release func()
				release, err = d.qqCustomerGate.acquire(ctx)
				if err == nil {
					defer release()
					save, err = prepareQQRosterCustomerSave(ctx, d.db, s)
				}
				if err != nil && ctx.Err() == nil {
					err = errors.New("客户数据库保存失败，本轮没有写入客户，请检查工作区后重新拉取")
				}
				if save != nil {
					defer save.Rollback()
				}
			}
		}
		d.qqMu.Lock()
		defer d.qqMu.Unlock()
		if d.qqRoster.job != j || d.qqRoster.connection != c || j.state != "running" {
			return
		}
		if ctx.Err() != nil && err == nil {
			err = ctx.Err()
		}
		// Only the short COMMIT and publishing the matching completed snapshot
		// share the roster lock. Cancellation during SQL preparation rolls back;
		// after COMMIT cancellation observes completed, never a partial save.
		if err == nil && save != nil {
			report, commitErr := save.Commit()
			if commitErr != nil {
				err = errors.New("客户数据库提交失败，本轮没有写入客户，请重新拉取")
			} else {
				s.CustomerSave = &report
			}
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			discardPartialCache = true
		}
		j.updated = timestamp()
		j.levelTotal, j.levelChecked, j.excludedLowLevel, j.unknownLevel = levelTotal, levelChecked, excludedLowLevel, unknownLevel
		j.cacheHits, j.freshChecks = cacheHits, freshChecks
		j.pendingLevel = max(0, levelTotal-levelChecked)
		j.warnings = append([]string{}, warnings...)
		d.qqRoster.snapshot = nil
		if err != nil {
			d.qqRoster.preview = nil
			if errors.Is(err, context.Canceled) {
				j.state, j.phase = "cancelled", "已停止"
			} else {
				j.state, j.phase, j.error = "failed", "读取失败", err.Error()
			}
			return
		}
		d.qqRoster.snapshot = s
		j.state, j.phase, j.expires = "completed", "读取完成", s.Expires
		if s.CustomerSave != nil {
			j.phase = "客户已保存到数据库"
		}
		j.uniqueAccounts, j.excludedAccounts, j.invalidRows = len(s.People), len(blocked), invalid
		j.warnings = append([]string{}, warnings...)
	}
	verify := func() error {
		identity, err := c.client.identity(ctx)
		if err != nil {
			return err
		}
		if identity.UserID != c.identity.UserID {
			return errors.New("QQ 登录账号已切换，本轮结果未保留")
		}
		return nil
	}
	if err := verify(); err != nil {
		finish(err)
		return
	}
	memberReads := startQQRosterMemberPipeline(ctx, c.client, groups)
	defer memberReads.close()
	for index, g := range groups {
		if ctx.Err() != nil {
			finish(ctx.Err())
			return
		}
		d.qqMu.Lock()
		if d.qqRoster.job != j || j.state != "running" {
			d.qqMu.Unlock()
			return
		}
		j.phase = "读取群成员"
		j.updated = timestamp()
		d.qqMu.Unlock()
		members, err := memberReads.next(index)
		if err != nil {
			finish(err)
			return
		}
		if len(members) == 0 && g.MemberCount > 0 {
			finish(errors.New("成员列表为空但群人数非零，请检查协议是否支持读取后重试"))
			return
		}
		if raw+len(members) > maxQQRosterRows {
			finish(errors.New("成员记录超过 250000 行限制，请减少群组"))
			return
		}
		if len(members) != g.MemberCount {
			warnings = append(warnings, "群 "+g.GroupID+" 的读取人数与群列表不同，可能是成员变动或缓存差异")
		}
		raw += len(members)
		for index, m := range members {
			if index%128 == 0 && ctx.Err() != nil {
				finish(ctx.Err())
				return
			}
			textBytes += len(m.Card) + len(m.Nickname) + len(g.Name) + 128
			if textBytes > 64<<20 {
				finish(errors.New("成员文本超过 64 MiB 限制，请减少群组"))
				return
			}
			if len(m.GroupID) > 0 && string(m.GroupID) != "null" {
				id, e := qqRosterID(m.GroupID)
				if e != nil || id != g.GroupID {
					finish(errors.New("成员来源群号不一致，本轮结果未保留"))
					return
				}
			}
			id, e := qqRosterID(m.UserID)
			if e != nil {
				invalid++
				continue
			}
			if len(m.Card) > 4096 || len(m.Nickname) > 4096 {
				invalid++
				continue
			}
			role := strings.ToLower(strings.TrimSpace(m.Role))
			if role != "owner" && role != "admin" && role != "member" {
				invalid++
				continue
			}
			if options.ExcludeAdmins && (role == "admin" || role == "owner") || options.SkipSelf && id == c.identity.UserID || options.SkipBots && m.IsRobot {
				blocked[id] = true
			}
			if blocked[id] {
				continue
			}
			p := people[id]
			if p == nil {
				name := strings.TrimSpace(m.Card)
				if name == "" {
					name = m.Nickname
				}
				p = &qqRosterPerson{QQ: id, Name: name, Nickname: m.Nickname, Card: m.Card, EmailCandidate: id + "@qq.com", SourceGroupID: g.GroupID, SourceGroupName: g.Name, Role: role, Groups: []qqRosterMemberSource{}}
				people[id] = p
			}
			duplicate := false
			for _, source := range p.Groups {
				if source.ID == g.GroupID {
					duplicate = true
					break
				}
			}
			if !duplicate {
				p.Groups = append(p.Groups, qqRosterMemberSource{ID: g.GroupID, Name: g.Name, Role: role})
			}
		}
		d.qqMu.Lock()
		if d.qqRoster.job == j && j.state == "running" {
			j.completedGroups = index + 1
			j.rawRows = raw
			j.invalidRows = invalid
			j.excludedAccounts = len(blocked)
			j.updated = timestamp()
		}
		d.qqMu.Unlock()
		members = nil
		memberReads.release(index)
	}
	if invalid > 0 {
		finish(errors.New("成员记录包含无效标识、角色或字段，本轮未生成完整名单"))
		return
	}
	candidateIDs := make([]string, 0, len(people))
	for id := range people {
		if !blocked[id] {
			candidateIDs = append(candidateIDs, id)
		}
	}
	sort.Slice(candidateIDs, func(i, j int) bool { return qqRosterLess(candidateIDs[i], candidateIDs[j]) })
	for _, id := range candidateIDs {
		p := *people[id]
		p.SourceCount = len(p.Groups)
		p.LevelState = "unfiltered"
		if options.MinimumQQLevel > 0 {
			p.LevelState = "pending"
		}
		evaluated = append(evaluated, p)
	}
	if options.AutoSaveCustomers && len(evaluated) > maxCustomerImport {
		finish(errors.New("本轮候选超过 10000 个客户，请缩小选群范围；本轮没有写入客户"))
		return
	}
	if options.MinimumQQLevel > 0 {
		levelTotal = len(evaluated)
	}
	if levelTotal > maxQQRosterLevelAccounts {
		finish(errors.New("等级筛选超过 10000 个待查账号，请缩小选群范围；本轮未生成名单"))
		return
	}
	preview := &qqRosterPreviewSnapshot{ConnectionID: c.id, JobID: j.id, Identity: c.identity, People: cloneQQRosterPeople(evaluated), Options: options, RawRows: raw, ExcludedAccounts: len(blocked), LevelTotal: levelTotal, PendingLevel: levelTotal, Created: timestamp()}
	preview.Options.GroupIDs = append([]string{}, options.GroupIDs...)
	d.qqMu.Lock()
	if d.qqRoster.job != j || d.qqRoster.connection != c || j.state != "running" {
		d.qqMu.Unlock()
		return
	}
	d.qqRoster.preview = preview
	j.levelTotal, j.pendingLevel = levelTotal, levelTotal
	j.phase = "群名单已就绪"
	j.updated = timestamp()
	d.qqMu.Unlock()
	if options.MinimumQQLevel > 0 {
		result, err := d.evaluateQQRosterLevels(ctx, c, j, evaluated, options)
		evaluated = result.People
		levelChecked = result.LevelChecked
		cacheHits = result.CacheHits
		freshChecks = result.FreshChecks
		excludedLowLevel = result.ExcludedLowLevel
		unknownLevel = result.UnknownLevel
		freshCache = result.Fresh
		if err != nil {
			finish(err)
			return
		}
		if unknownLevel > 0 {
			warnings = append(warnings, strconv.Itoa(unknownLevel)+" 个账号的 QQ 账号等级未知，已排除；未使用群内等级代替")
		}
		if levelTotal > 0 && unknownLevel == levelTotal {
			finish(errors.New("全部账号均未返回可用的 QQ 账号等级，当前接口可能不支持 qq_level；请关闭等级筛选或更换兼容服务"))
			return
		}
	}
	if err := verify(); err != nil {
		finish(err)
		return
	}
	if ctx.Err() != nil {
		finish(ctx.Err())
		return
	}
	if len(freshCache) > 0 {
		if err := d.qqLevelCacheStore(ctx, c.client.base, c.identity.UserID, freshCache, time.Now()); err != nil {
			if ctx.Err() != nil {
				finish(ctx.Err())
				return
			}
			warnings = append(warnings, "本轮等级缓存保存失败，完整结果仍可使用")
		}
	}
	finish(nil)
}

type qqRosterLevelEvaluation struct {
	People                                                               []qqRosterPerson
	LevelChecked, CacheHits, FreshChecks, ExcludedLowLevel, UnknownLevel int
	Fresh                                                                map[string]qqLevelCacheEntry
}
type qqRosterLevelLimiter struct {
	mu             sync.Mutex
	next, cooldown time.Time
}

func (l *qqRosterLevelLimiter) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		now := time.Now()
		next := l.next
		if l.cooldown.After(next) {
			next = l.cooldown
		}
		if !next.After(now) {
			l.next = now.Add(150 * time.Millisecond)
			l.mu.Unlock()
			return nil
		}
		delay := time.Until(next)
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func (l *qqRosterLevelLimiter) cool(delay time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	until := time.Now().Add(min(max(delay, 0), 30*time.Second))
	if until.After(l.cooldown) {
		l.cooldown = until
	}
}
func (c *qqRosterClient) accountLevelWithRetry(ctx context.Context, limiter *qqRosterLevelLimiter, group, id string) (*int, error) {
	for attempt := 0; attempt < 3; attempt++ {
		if err := limiter.wait(ctx); err != nil {
			return nil, err
		}
		level, err := c.accountLevel(ctx, group, id)
		if err == nil {
			return level, nil
		}
		var temporary *qqRosterRetryError
		if !errors.As(err, &temporary) || attempt == 2 {
			return nil, err
		}
		if temporary.RetryAfter > 30*time.Second {
			return nil, errors.New("OneBot 要求的等待时间超过本轮重试上限，请稍后重新核对")
		}
		delay := max(temporary.RetryAfter, time.Second*time.Duration(1<<attempt))
		limiter.cool(delay)
	}
	return nil, errors.New("等级查询暂时不可用")
}
func (d *desk) evaluateQQRosterLevels(ctx context.Context, c *qqRosterConnection, j *qqRosterJob, people []qqRosterPerson, options qqRosterOptions) (qqRosterLevelEvaluation, error) {
	out := qqRosterLevelEvaluation{People: cloneQQRosterPeople(people), Fresh: map[string]qqLevelCacheEntry{}}
	ids := make([]string, len(people))
	for n, p := range people {
		ids[n] = p.QQ
	}
	cached := map[string]qqLevelCacheEntry{}
	if options.ForceLevelRefresh {
		identity, err := c.client.identity(ctx)
		if err != nil {
			return out, err
		}
		if identity.UserID != c.identity.UserID {
			return out, errors.New("QQ 登录账号已切换，未清理或刷新等级缓存")
		}
		if err = d.qqLevelCacheForget(ctx, c.client.base, c.identity.UserID, ids); err != nil {
			return out, errors.New("本地 QQ 等级旧缓存清理失败，请检查工作区后重试")
		}
	} else {
		var err error
		cached, err = d.qqLevelCacheLoad(ctx, c.client.base, c.identity.UserID, ids, time.Now())
		if err != nil {
			return out, errors.New("本地 QQ 等级缓存读取失败，请检查工作区后重试")
		}
	}
	apply := func(index int, level *int, verifiedAt time.Time, source string) {
		p := &out.People[index]
		p.QQLevel = level
		p.LevelSource = source
		p.LevelCheckedAt = verifiedAt.UTC().Format(time.RFC3339Nano)
		out.LevelChecked++
		if source == "cache" {
			out.CacheHits++
		} else {
			out.FreshChecks++
		}
		if level == nil {
			p.LevelState = "unknown"
			out.UnknownLevel++
		} else if *level < options.MinimumQQLevel {
			p.LevelState = "below"
			out.ExcludedLowLevel++
		} else {
			p.LevelState = "passed"
		}
	}
	publish := func(index int) bool {
		d.qqMu.Lock()
		defer d.qqMu.Unlock()
		if d.qqRoster.job != j || d.qqRoster.connection != c || j.state != "running" || d.qqRoster.preview == nil {
			return false
		}
		p := d.qqRoster.preview
		if index >= 0 {
			p.People[index] = cloneQQRosterPeople(out.People[index : index+1])[0]
		} else {
			p.People = cloneQQRosterPeople(out.People)
		}
		p.LevelChecked, p.CacheHits, p.FreshChecks, p.ExcludedLowLevel, p.UnknownLevel, p.PendingLevel = out.LevelChecked, out.CacheHits, out.FreshChecks, out.ExcludedLowLevel, out.UnknownLevel, len(people)-out.LevelChecked
		j.levelChecked, j.cacheHits, j.freshChecks, j.excludedLowLevel, j.unknownLevel, j.pendingLevel = p.LevelChecked, p.CacheHits, p.FreshChecks, p.ExcludedLowLevel, p.UnknownLevel, p.PendingLevel
		j.phase = "后台核对 QQ 账号等级"
		j.updated = timestamp()
		return true
	}
	pending := []int{}
	for n, p := range out.People {
		if entry, ok := cached[p.QQ]; ok {
			level := entry.Level
			apply(n, &level, entry.VerifiedAt, "cache")
		} else {
			pending = append(pending, n)
		}
	}
	if !publish(-1) {
		return out, context.Canceled
	}
	if len(pending) == 0 {
		return out, nil
	}
	type result struct {
		index int
		level *int
		at    time.Time
		err   error
	}
	workctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := make(chan int)
	results := make(chan result, options.LevelWorkers)
	limiter := &qqRosterLevelLimiter{}
	var workers sync.WaitGroup
	for n := 0; n < options.LevelWorkers; n++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for index := range work {
				p := people[index]
				level, err := c.client.accountLevelWithRetry(workctx, limiter, p.SourceGroupID, p.QQ)
				select {
				case results <- result{index: index, level: level, at: time.Now(), err: err}:
				case <-workctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
	go func() {
		defer close(work)
		for _, index := range pending {
			select {
			case work <- index:
			case <-workctx.Done():
				return
			}
		}
	}()
	defer func() { cancel(); workers.Wait() }()
	for n := 0; n < len(pending); n++ {
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case r := <-results:
			if r.err != nil {
				return out, r.err
			}
			apply(r.index, r.level, r.at, "fresh")
			if r.level != nil {
				out.Fresh[out.People[r.index].QQ] = qqLevelCacheEntry{Level: *r.level, VerifiedAt: r.at}
			}
			if !publish(r.index) {
				return out, context.Canceled
			}
		}
	}
	return out, nil
}

func cloneQQCustomerSaveReport(report *qqCustomerSaveReport) *qqCustomerSaveReport {
	if report == nil {
		return nil
	}
	copy := *report
	return &copy
}

// All roster customer DB operations use this context-aware gate before either
// SQLite or qqMu. It also covers legacy manual imports across generations, so
// a stale auto-refilter cannot hold SQLite while a manual import holds qqMu.
type qqCustomerSaveGate struct {
	once sync.Once
	ch   chan struct{}
}

func (g *qqCustomerSaveGate) acquire(ctx context.Context) (func(), error) {
	g.once.Do(func() { g.ch = make(chan struct{}, 1) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.ch <- struct{}{}:
		return func() { <-g.ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
