package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

const (
	imapMaxLiteralBytes = 4 << 20
	imapMaxLineBytes    = 256 << 10
)

type imapAuthConfig struct {
	Host        string
	Port        int
	Username    string
	Password    string
	AccessToken string
	SendID      bool
	TLSConfig   *tls.Config
	Dial        func(context.Context, string, string) (net.Conn, error)
}

type fetchedInboxMessage struct {
	RemoteID       string
	FromName       string
	FromEmail      string
	ToText         string
	Subject        string
	Snippet        string
	ReceivedAt     string
	IsRead         bool
	HasAttachments bool
	BodyText       string
	BodyHTML       string
	BodyLoaded     bool
	Protocol       string
}

func imapServerForSMTP(cfg smtpConfig) (host string, port int, sendID bool, ok bool) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "qq":
		return "imap.qq.com", 993, false, true
	case "163":
		return "imap.163.com", 993, true, true
	case "126":
		return "imap.126.com", 993, true, true
	case "gmail":
		return "imap.gmail.com", 993, false, true
	case "custom":
		h := strings.ToLower(strings.TrimSpace(cfg.Host))
		if h == "" {
			return "", 0, false, false
		}
		if strings.HasPrefix(h, "smtp.") {
			h = "imap." + strings.TrimPrefix(h, "smtp.")
		}
		if !smtpHostValid(h) {
			return "", 0, false, false
		}
		return h, 993, strings.HasSuffix(h, ".163.com") || strings.HasSuffix(h, ".126.com"), true
	default:
		return "", 0, false, false
	}
}

type imapResponseItem struct {
	Text     string
	Literals [][]byte
}

type imapClient struct {
	conn net.Conn
	r    *bufio.Reader
	w    *bufio.Writer
	seq  int
}

func dialIMAP(ctx context.Context, cfg imapAuthConfig) (*imapClient, error) {
	if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("IMAP 服务器地址无效")
	}
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 12 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	raw, err := dial(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, errors.New("连接 IMAP 服务器失败，请检查网络或防火墙")
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	tlsCfg := cfg.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	} else {
		clone := tlsCfg.Clone()
		if clone.ServerName == "" {
			clone.ServerName = cfg.Host
		}
		if clone.MinVersion == 0 {
			clone.MinVersion = tls.VersionTLS12
		}
		tlsCfg = clone
	}
	secure := tls.Client(raw, tlsCfg)
	if err = secure.HandshakeContext(ctx); err != nil {
		stop()
		_ = raw.Close()
		return nil, errors.New("IMAP TLS 加密握手失败")
	}
	c := &imapClient{
		conn: secure,
		r:    bufio.NewReaderSize(secure, 64*1024),
		w:    bufio.NewWriterSize(secure, 16*1024),
	}
	// Read greeting line (* OK ...)
	greeting, err := c.readItem()
	if err != nil || !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(greeting.Text)), "* OK") {
		stop()
		_ = secure.Close()
		return nil, errors.New("IMAP 服务器未返回正常欢迎响应")
	}
	// Stop canceling goroutine only on Close by wrapping conn.
	c.conn = &cancelStopConn{Conn: secure, stop: stop}
	return c, nil
}

type cancelStopConn struct {
	net.Conn
	stop func() bool
}

func (c *cancelStopConn) Close() error {
	if c.stop != nil {
		c.stop()
	}
	return c.Conn.Close()
}

func (c *imapClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

var imapLiteralSuffix = regexp.MustCompile(`\{(\d+)\+?\}\s*$`)

func (c *imapClient) readLine() (string, error) {
	var buf bytes.Buffer
	for {
		frag, isPrefix, err := c.r.ReadLine()
		if err != nil {
			return "", err
		}
		if buf.Len()+len(frag) > imapMaxLineBytes {
			return "", errors.New("IMAP 响应行过长")
		}
		buf.Write(frag)
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

func (c *imapClient) readItem() (imapResponseItem, error) {
	var item imapResponseItem
	var text strings.Builder
	for {
		line, err := c.readLine()
		if err != nil {
			return item, err
		}
		if text.Len() > 0 {
			text.WriteByte(' ')
		}
		text.WriteString(line)
		m := imapLiteralSuffix.FindStringSubmatch(line)
		if m == nil {
			break
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 0 || n > imapMaxLiteralBytes {
			return item, errors.New("IMAP 邮件体超出大小限制")
		}
		lit := make([]byte, n)
		if n > 0 {
			if _, err = io.ReadFull(c.r, lit); err != nil {
				return item, err
			}
		}
		item.Literals = append(item.Literals, lit)
	}
	item.Text = text.String()
	return item, nil
}

func (c *imapClient) nextTag() string {
	c.seq++
	return fmt.Sprintf("A%04d", c.seq)
}

func imapQuote(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}

func (c *imapClient) cmd(command string) ([]imapResponseItem, string, error) {
	tag := c.nextTag()
	if _, err := fmt.Fprintf(c.w, "%s %s\r\n", tag, command); err != nil {
		return nil, "", err
	}
	if err := c.w.Flush(); err != nil {
		return nil, "", err
	}
	return c.readUntilTagged(tag, false)
}

func (c *imapClient) readUntilTagged(tag string, sendEmptyOnCont bool) ([]imapResponseItem, string, error) {
	var untagged []imapResponseItem
	prefix := tag + " "
	for {
		item, err := c.readItem()
		if err != nil {
			return untagged, "", err
		}
		trimmed := strings.TrimSpace(item.Text)
		if strings.HasPrefix(trimmed, "+") {
			if sendEmptyOnCont {
				_, _ = c.w.WriteString("\r\n")
				_ = c.w.Flush()
			}
			continue
		}
		if strings.HasPrefix(trimmed, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
			upper := strings.ToUpper(rest)
			if strings.HasPrefix(upper, "OK") {
				return untagged, rest, nil
			}
			return untagged, rest, errors.New(rest)
		}
		untagged = append(untagged, item)
	}
}

func (c *imapClient) authenticate(cfg imapAuthConfig) error {
	if cfg.AccessToken != "" {
		raw := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", cfg.Username, cfg.AccessToken)
		b64 := base64.StdEncoding.EncodeToString([]byte(raw))
		tag := c.nextTag()
		if _, err := fmt.Fprintf(c.w, "%s AUTHENTICATE XOAUTH2 %s\r\n", tag, b64); err != nil {
			return errors.New("IMAP XOAUTH2 发送失败")
		}
		if err := c.w.Flush(); err != nil {
			return errors.New("IMAP XOAUTH2 写入失败")
		}
		if _, _, err := c.readUntilTagged(tag, true); err != nil {
			return errors.New("IMAP XOAUTH2 登录未通过，可能缺少 IMAP.AccessAsUser.All 权限")
		}
	} else {
		if _, _, err := c.cmd("LOGIN " + imapQuote(cfg.Username) + " " + imapQuote(cfg.Password)); err != nil {
			return errors.New("IMAP 账号或授权码验证失败，请确认邮箱已开启 IMAP 服务")
		}
	}
	if cfg.SendID {
		_, _, _ = c.cmd(`ID ("name" "MailDesk" "version" "3.43" "vendor" "MailDesk")`)
	}
	return nil
}

func imapFolderCandidates(folder string) []string {
	switch folder {
	case "junk":
		return []string{"Junk", "Junk Email", "&V4NXPpCuTvY-", "Spam", "Bulk Mail", "[Gmail]/Spam"}
	case "sent":
		return []string{"Sent", "Sent Items", "&XfJT0ZAB-", "Sent Messages", "[Gmail]/Sent Mail"}
	default:
		return []string{"INBOX"}
	}
}

func (c *imapClient) examineFolder(folder string) (bool, error) {
	for _, name := range imapFolderCandidates(folder) {
		if _, _, err := c.cmd("EXAMINE " + imapQuote(name)); err == nil {
			return true, nil
		}
	}
	if folder == "inbox" {
		return false, errors.New("无法打开 IMAP 收件箱（INBOX）")
	}
	// Discover localized / special-use mailbox names via LIST.
	items, _, err := c.cmd(`LIST "" "*"`)
	if err != nil {
		return false, nil
	}
	wantAttr := `\Junk`
	if folder == "sent" {
		wantAttr = `\Sent`
	}
	for _, it := range items {
		if !strings.Contains(strings.ToLower(it.Text), strings.ToLower(wantAttr)) {
			continue
		}
		if name := extractIMAPMailboxName(it.Text); name != "" {
			if _, _, e := c.cmd("EXAMINE " + imapQuote(name)); e == nil {
				return true, nil
			}
		}
	}
	return false, nil
}

func extractIMAPMailboxName(listLine string) string {
	idx := strings.LastIndex(listLine, `"`)
	if idx > 0 {
		start := strings.LastIndex(listLine[:idx], `"`)
		if start >= 0 && start < idx {
			return listLine[start+1 : idx]
		}
	}
	fields := strings.Fields(listLine)
	if len(fields) > 0 {
		return strings.Trim(fields[len(fields)-1], `"`)
	}
	return ""
}

func (c *imapClient) logout() {
	_, _, _ = c.cmd("LOGOUT")
}

var (
	imapUIDRe          = regexp.MustCompile(`(?i)\bUID\s+(\d+)`)
	imapFlagsRe        = regexp.MustCompile(`(?i)\bFLAGS\s*\(([^)]*)\)`)
	imapInternalDateRe = regexp.MustCompile(`(?i)\bINTERNALDATE\s+"([^"]+)"`)
)

func parseIMAPInternalDate(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{
		"2-Jan-2006 15:04:05 -0700",
		"02-Jan-2006 15:04:05 -0700",
		time.RFC1123Z,
		time.RFC1123,
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func checkIMAP(ctx context.Context, cfg imapAuthConfig) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := dialIMAP(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = c.authenticate(cfg); err != nil {
		return err
	}
	ok, err := c.examineFolder("inbox")
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("无法打开 IMAP 收件箱（INBOX）")
	}
	c.logout()
	return nil
}

func fetchIMAPList(ctx context.Context, cfg imapAuthConfig, folder string, limit int, protocol string) ([]fetchedInboxMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := dialIMAP(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err = c.authenticate(cfg); err != nil {
		return nil, err
	}
	ok, err := c.examineFolder(folder)
	if err != nil {
		return nil, err
	}
	if !ok {
		c.logout()
		return []fetchedInboxMessage{}, nil
	}
	untagged, _, err := c.cmd("UID SEARCH ALL")
	if err != nil {
		return nil, errors.New("IMAP 检索邮件列表失败")
	}
	var uids []uint64
	for _, it := range untagged {
		trimmed := strings.TrimSpace(it.Text)
		if !strings.HasPrefix(strings.ToUpper(trimmed), "* SEARCH") {
			continue
		}
		for _, tok := range strings.Fields(trimmed)[2:] {
			if uid, e := strconv.ParseUint(tok, 10, 64); e == nil && uid > 0 {
				uids = append(uids, uid)
			}
		}
	}
	if len(uids) == 0 {
		c.logout()
		return []fetchedInboxMessage{}, nil
	}
	slices.Sort(uids)
	if limit <= 0 {
		limit = 20
	}
	if len(uids) > limit {
		uids = uids[len(uids)-limit:]
	}
	parts := make([]string, len(uids))
	for i, u := range uids {
		parts[i] = strconv.FormatUint(u, 10)
	}
	fetchCmd := fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE BODY.PEEK[HEADER.FIELDS (FROM TO SUBJECT DATE MESSAGE-ID CONTENT-TYPE)])", strings.Join(parts, ","))
	fetched, _, err := c.cmd(fetchCmd)
	if err != nil {
		return nil, errors.New("IMAP 读取邮件头失败")
	}
	c.logout()

	out := make([]fetchedInboxMessage, 0, len(fetched))
	for _, it := range fetched {
		if !strings.Contains(strings.ToUpper(it.Text), "FETCH") {
			continue
		}
		uidMatch := imapUIDRe.FindStringSubmatch(it.Text)
		if uidMatch == nil {
			continue
		}
		msg := fetchedInboxMessage{
			RemoteID: uidMatch[1],
			Protocol: protocol,
		}
		if fm := imapFlagsRe.FindStringSubmatch(it.Text); fm != nil {
			msg.IsRead = strings.Contains(strings.ToLower(fm[1]), `\seen`)
		}
		if dm := imapInternalDateRe.FindStringSubmatch(it.Text); dm != nil {
			msg.ReceivedAt = parseIMAPInternalDate(dm[1])
		}
		if len(it.Literals) > 0 {
			parsed := parseRFC822(it.Literals[0], false)
			msg.FromName = parsed.FromName
			msg.FromEmail = parsed.FromEmail
			msg.ToText = parsed.ToText
			msg.Subject = parsed.Subject
			msg.HasAttachments = parsed.HasAttachments
			if parsed.ReceivedAt != "" && msg.ReceivedAt == "" {
				msg.ReceivedAt = parsed.ReceivedAt
			}
		}
		if msg.ReceivedAt == "" {
			msg.ReceivedAt = time.Now().UTC().Format(time.RFC3339)
		}
		out = append(out, msg)
	}
	// Newest first by received time, tie-break by numeric UID descending.
	slices.SortFunc(out, func(a, b fetchedInboxMessage) int {
		if a.ReceivedAt != b.ReceivedAt {
			if a.ReceivedAt > b.ReceivedAt {
				return -1
			}
			return 1
		}
		ua, _ := strconv.ParseUint(a.RemoteID, 10, 64)
		ub, _ := strconv.ParseUint(b.RemoteID, 10, 64)
		if ua > ub {
			return -1
		}
		if ua < ub {
			return 1
		}
		return 0
	})
	return out, nil
}

func fetchIMAPMessageBody(ctx context.Context, cfg imapAuthConfig, folder, uid, protocol string) (fetchedInboxMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := strconv.ParseUint(strings.TrimSpace(uid), 10, 64); err != nil {
		return fetchedInboxMessage{}, errors.New("无效的 IMAP 邮件编号")
	}
	c, err := dialIMAP(ctx, cfg)
	if err != nil {
		return fetchedInboxMessage{}, err
	}
	defer c.Close()
	if err = c.authenticate(cfg); err != nil {
		return fetchedInboxMessage{}, err
	}
	ok, err := c.examineFolder(folder)
	if err != nil {
		return fetchedInboxMessage{}, err
	}
	if !ok {
		c.logout()
		return fetchedInboxMessage{}, errors.New("未找到对应的邮件文件夹")
	}
	fetched, _, err := c.cmd(fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE BODY.PEEK[])", strings.TrimSpace(uid)))
	if err != nil {
		return fetchedInboxMessage{}, errors.New("IMAP 读取邮件正文失败")
	}
	c.logout()
	for _, it := range fetched {
		if !strings.Contains(strings.ToUpper(it.Text), "FETCH") || len(it.Literals) == 0 {
			continue
		}
		msg := parseRFC822(it.Literals[0], true)
		msg.RemoteID = strings.TrimSpace(uid)
		msg.Protocol = protocol
		msg.BodyLoaded = true
		if fm := imapFlagsRe.FindStringSubmatch(it.Text); fm != nil {
			msg.IsRead = strings.Contains(strings.ToLower(fm[1]), `\seen`)
		}
		if dm := imapInternalDateRe.FindStringSubmatch(it.Text); dm != nil && msg.ReceivedAt == "" {
			msg.ReceivedAt = parseIMAPInternalDate(dm[1])
		}
		return msg, nil
	}
	return fetchedInboxMessage{}, errors.New("远程邮箱未找到该邮件，可能已被删除或移动")
}

// MIME / RFC822 parsing helpers

func decodeMIMEHeader(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	dec := mime.WordDecoder{
		CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
			data, err := io.ReadAll(io.LimitReader(input, 64<<10))
			if err != nil {
				return nil, err
			}
			return strings.NewReader(convertCharsetToUTF8(charset, data)), nil
		},
	}
	decoded, err := dec.DecodeHeader(raw)
	if err != nil {
		return sanitizeUTF8(raw)
	}
	return sanitizeUTF8(decoded)
}

func convertCharsetToUTF8(charset string, data []byte) string {
	cs := strings.ToLower(strings.TrimSpace(charset))
	switch cs {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return sanitizeUTF8(string(data))
	case "iso-8859-1", "latin1", "latin-1":
		var b strings.Builder
		b.Grow(len(data))
		for _, ch := range data {
			b.WriteRune(rune(ch))
		}
		return b.String()
	}
	if converted, ok := decodeCharsetBytes(cs, data); ok {
		return sanitizeUTF8(converted)
	}
	return sanitizeUTF8(string(data))
}

func sanitizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return strings.ReplaceAll(s, "\x00", "")
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

func parseRFC822(raw []byte, readBody bool) fetchedInboxMessage {
	var out fetchedInboxMessage
	if !readBody {
		// Ensure mail.ReadMessage sees header termination.
		raw = append(append([]byte(nil), raw...), "\r\n\r\n"...)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return out
	}
	out.Subject = decodeMIMEHeader(msg.Header.Get("Subject"))
	if fromRaw := strings.TrimSpace(msg.Header.Get("From")); fromRaw != "" {
		if addr, e := mail.ParseAddress(fromRaw); e == nil {
			out.FromName = decodeMIMEHeader(addr.Name)
			out.FromEmail = strings.TrimSpace(addr.Address)
		} else {
			out.FromEmail = decodeMIMEHeader(fromRaw)
		}
	}
	if toRaw := strings.TrimSpace(msg.Header.Get("To")); toRaw != "" {
		if list, e := mail.ParseAddressList(toRaw); e == nil {
			names := make([]string, 0, len(list))
			for _, a := range list {
				names = append(names, a.Address)
			}
			out.ToText = strings.Join(names, ", ")
		} else {
			out.ToText = decodeMIMEHeader(toRaw)
		}
	}
	if dt, e := msg.Header.Date(); e == nil {
		out.ReceivedAt = dt.UTC().Format(time.RFC3339)
	}
	ct := msg.Header.Get("Content-Type")
	if strings.Contains(strings.ToLower(ct), "multipart/mixed") {
		out.HasAttachments = true
	}
	if !readBody {
		return out
	}
	textPart, htmlPart, hasAtt := extractMIMEParts(ct, msg.Header.Get("Content-Transfer-Encoding"), msg.Body, 0)
	out.BodyText = strings.TrimSpace(textPart)
	out.BodyHTML = strings.TrimSpace(htmlPart)
	if hasAtt {
		out.HasAttachments = true
	}
	if out.BodyText == "" && out.BodyHTML != "" {
		out.BodyText = htmlToPlainText(out.BodyHTML)
	}
	out.Snippet = makeSnippet(out.BodyText)
	out.BodyLoaded = true
	return out
}

func decodeTransferEncoding(enc string, r io.Reader) ([]byte, error) {
	limited := io.LimitReader(r, 2<<20)
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "base64":
		raw, err := io.ReadAll(limited)
		if err != nil {
			return nil, err
		}
		cleaned := strings.Map(func(c rune) rune {
			if c == '\r' || c == '\n' || c == ' ' || c == '\t' {
				return -1
			}
			return c
		}, string(raw))
		if decoded, e := base64.StdEncoding.DecodeString(cleaned); e == nil {
			return decoded, nil
		}
		if decoded, e := base64.RawStdEncoding.DecodeString(cleaned); e == nil {
			return decoded, nil
		}
		return raw, nil
	case "quoted-printable":
		return io.ReadAll(io.LimitReader(quotedprintable.NewReader(limited), 2<<20))
	default:
		return io.ReadAll(limited)
	}
}

func extractMIMEParts(contentType, transferEncoding string, body io.Reader, depth int) (textOut, htmlOut string, hasAtt bool) {
	if depth > 6 {
		return "", "", false
	}
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = "text/plain"
		params = map[string]string{}
	}
	mediaType = strings.ToLower(mediaType)
	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return "", "", false
		}
		mr := multipart.NewReader(body, boundary)
		for range 40 {
			part, e := mr.NextPart()
			if e != nil {
				break
			}
			disp := strings.ToLower(part.Header.Get("Content-Disposition"))
			if strings.HasPrefix(disp, "attachment") {
				hasAtt = true
				_ = part.Close()
				continue
			}
			t, h, att := extractMIMEParts(part.Header.Get("Content-Type"), part.Header.Get("Content-Transfer-Encoding"), part, depth+1)
			_ = part.Close()
			if att {
				hasAtt = true
			}
			if textOut == "" && t != "" {
				textOut = t
			}
			if htmlOut == "" && h != "" {
				htmlOut = h
			}
		}
		return textOut, htmlOut, hasAtt
	}
	raw, err := decodeTransferEncoding(transferEncoding, body)
	if err != nil {
		return "", "", hasAtt
	}
	decoded := convertCharsetToUTF8(params["charset"], raw)
	switch mediaType {
	case "text/html":
		return "", decoded, hasAtt
	case "text/plain", "":
		return decoded, "", hasAtt
	default:
		return "", "", true
	}
}

func htmlToPlainText(rawHTML string) string {
	z := html.NewTokenizer(strings.NewReader(rawHTML))
	var out strings.Builder
	skipDepth := 0
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return collapseWhitespace(out.String())
		case html.StartTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if tag == "script" || tag == "style" || tag == "noscript" || tag == "head" {
				skipDepth++
			} else if skipDepth == 0 && (tag == "br" || tag == "p" || tag == "div" || tag == "tr" || tag == "li") {
				out.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := strings.ToLower(string(name))
			if (tag == "script" || tag == "style" || tag == "noscript" || tag == "head") && skipDepth > 0 {
				skipDepth--
			} else if skipDepth == 0 && (tag == "p" || tag == "div" || tag == "tr" || tag == "li") {
				out.WriteByte('\n')
			}
		case html.SelfClosingTagToken:
			name, _ := z.TagName()
			if skipDepth == 0 && strings.EqualFold(string(name), "br") {
				out.WriteByte('\n')
			}
		case html.TextToken:
			if skipDepth == 0 {
				out.Write(z.Text())
				out.WriteByte(' ')
			}
		}
	}
}

func collapseWhitespace(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			cleaned = append(cleaned, strings.Join(fields, " "))
		}
	}
	return strings.Join(cleaned, "\n")
}

func makeSnippet(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) > 240 {
		return string(runes[:240]) + "…"
	}
	return flat
}
