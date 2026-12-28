package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/netip"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A single user-configured sender. Never include the configuration or the
// remote server's diagnostic text in a browser response, log or error.
type smtpConfig struct {
	Provider, Sender, Host, Username, Password, Security string
	Port                                                 int
}

type smtpDialer func(context.Context, string, string) (net.Conn, error)

func smtpHostValid(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if len(host) == 0 || len(host) > 253 || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func validateSMTP(q smtpConfig) (smtpConfig, error) {
	if !address(q.Sender) || !draftAddress(q.Sender) ||
		(q.Username != "" && !strings.EqualFold(q.Username, q.Sender)) {
		return smtpConfig{}, errors.New("SMTP 用户名必须与发件邮箱一致")
	}
	q.Username = q.Sender
	if !singleLine(q.Password, 1024) || strings.TrimSpace(q.Password) == "" ||
		strings.IndexFunc(q.Password, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) >= 0 {
		return smtpConfig{}, errors.New("请填写有效的 SMTP 授权码，最长 1024 字节")
	}
	_, domain, _ := strings.Cut(q.Sender, "@")
	domain = strings.ToLower(domain)
	q.Provider = strings.ToLower(q.Provider)
	switch q.Provider {
	case "gmail":
		if domain != "gmail.com" && domain != "googlemail.com" {
			return smtpConfig{}, errors.New("发件邮箱域名与所选 Gmail 服务商不符；自有域名请使用自定义 SMTP")
		}
		// Gmail's preset fixes the authenticated endpoint. Google Workspace
		// custom domains can use the explicit custom SMTP configuration instead.
		q.Host, q.Port, q.Security = "smtp.gmail.com", 465, "tls"
	case "qq", "163", "126":
		if domain != q.Provider+".com" && !(q.Provider == "qq" && domain == "foxmail.com") {
			return smtpConfig{}, errors.New("发件邮箱域名与所选 SMTP 服务商不符")
		}
		// A preset cannot be redirected by stale custom-server form fields.
		q.Host, q.Port, q.Security = "smtp."+q.Provider+".com", 465, "tls"
	case "custom":
		if !smtpHostValid(q.Host) || q.Port < 1 || q.Port > 65535 {
			return smtpConfig{}, errors.New("请填写有效的 SMTP 主机名或 IP 地址和 1 至 65535 的端口")
		}
		q.Host = strings.ToLower(q.Host)
		q.Security = strings.ToLower(q.Security)
		if q.Security != "tls" && q.Security != "starttls" {
			return smtpConfig{}, errors.New("SMTP 仅支持 TLS 或 STARTTLS 加密连接")
		}
	default:
		return smtpConfig{}, errors.New("请选择 SMTP 服务商")
	}
	return q, nil
}

// 57 source bytes become a 76-character RFC 2045 base64 line.
func smtpBase64(w io.Writer, data []byte) error {
	var line [78]byte
	for chunk := range slices.Chunk(data, 57) {
		n := base64.StdEncoding.EncodedLen(len(chunk))
		base64.StdEncoding.Encode(line[:n], chunk)
		line[n], line[n+1] = '\r', '\n'
		if _, err := w.Write(line[:n+2]); err != nil {
			return err
		}
	}
	return nil
}

func smtpMessage(i item, files []attachment) ([]byte, error) {
	if err := validate(i, true); err != nil {
		return nil, err
	}
	i, err := normalizeContent(i)
	if err != nil {
		return nil, errors.New("正文格式无效，请检查后重试")
	}
	if err = validate(i, true); err != nil {
		return nil, err
	}
	if checkFiles(files) != nil {
		return nil, errors.New("请检查附件格式、名称、数量和大小")
	}
	var buf bytes.Buffer
	subject := mime.BEncoding.Encode("utf-8", i.Subject)
	if subject != i.Subject {
		subject = strings.ReplaceAll(subject, "?= =?", "?=\r\n =?")
	}
	fmt.Fprintf(&buf, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\n", i.Sender, i.Recipient, subject)
	fmt.Fprintf(&buf, "Date: %s\r\nMessage-ID: <%s@maildesk.invalid>\r\nMIME-Version: 1.0\r\n", time.Now().Format(time.RFC1123Z), rand.Text())
	contentType := "text/plain; charset=utf-8"
	if htmlMailFormat(i.Format) {
		contentType = "text/html; charset=utf-8"
	}
	text := strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n").Replace(i.Body)
	if len(files) == 0 {
		fmt.Fprintf(&buf, "Content-Type: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n", contentType)
		if err = smtpBase64(&buf, []byte(text)); err != nil {
			return nil, errors.New("邮件编码失败")
		}
		return buf.Bytes(), nil
	}
	mix := multipart.NewWriter(&buf)
	fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=\"%s\"\r\n\r\n", mix.Boundary())
	writePart := func(kind, name string, data []byte) error {
		h := textproto.MIMEHeader{"Content-Type": {kind}, "Content-Transfer-Encoding": {"base64"}}
		if name != "" {
			if !utf8.ValidString(name) {
				return errors.New("附件名称编码无效")
			}
			h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		}
		part, err := mix.CreatePart(h)
		if err != nil {
			return errors.New("邮件分段失败")
		}
		return smtpBase64(part, data)
	}
	if err = writePart(contentType, "", []byte(text)); err != nil {
		return nil, err
	}
	for _, f := range files {
		if err = writePart(fileTypes[extension(f.Name)], f.Name, f.Content); err != nil {
			return nil, err
		}
	}
	if mix.Close() != nil {
		return nil, errors.New("邮件分段失败")
	}
	return buf.Bytes(), nil
}

// LOGIN is used only when the verified TLS peer does not offer PLAIN.
// There is no second mechanism attempt after an authentication failure.
type smtpLoginAuth struct {
	host, username, password string
	step                     int
}

func (a *smtpLoginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS || server.Name != a.host {
		return "", nil, errors.New("SMTP 连接不安全")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

func (a *smtpLoginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more && a.step == 2 {
		return nil, nil
	}
	prompt := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(string(challenge))), ":")
	switch {
	case more && a.step == 0 && (prompt == "username" || prompt == "user name" || prompt == "login"):
		a.step++
		return []byte(a.username), nil
	case more && a.step == 1 && prompt == "password":
		a.step++
		return []byte(a.password), nil
	default:
		return nil, errors.New("SMTP 身份验证流程异常")
	}
}

func smtpFailure(err error, afterData bool) error {
	var status *textproto.Error
	if errors.As(err, &status) {
		switch {
		case status.Code == 530 || status.Code == 534 || status.Code == 535:
			return &deliveryError{"unauthorized", "SMTP 身份验证未通过。请检查 SMTP 服务是否开启及授权码是否有效。"}
		case status.Code >= 400 && status.Code < 500:
			return &deliveryError{"throttled", "SMTP 服务器暂未接受请求，请稍后再试。不会自动重试。"}
		case status.Code >= 500 && status.Code < 600:
			return &deliveryError{"rejected", "SMTP 服务器已明确拒绝请求。请核对邮箱、收件地址和邮件内容。"}
		}
	}
	if afterData {
		return &deliveryError{"unknown", "SMTP 提交结果不明。请先核对邮件是否已送达，避免重复发送。"}
	}
	return errors.New("SMTP 连接、加密或通信失败，邮件未提交。请检查服务器和网络设置")
}

func smtpCheck(ctx context.Context, q smtpConfig, dial smtpDialer) error {
	return smtpExchange(ctx, q, nil, nil, dial, nil)
}

func submitSMTP(ctx context.Context, q smtpConfig, i item, files []attachment, dial smtpDialer) error {
	return smtpExchange(ctx, q, &i, files, dial, nil)
}

// Production always uses the system root store. Tests pass an isolated root
// pool for a loopback server; hostname and certificate validation stay on.
func smtpExchange(ctx context.Context, q smtpConfig, i *item, files []attachment, dial smtpDialer, roots *x509.CertPool) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	q, err := validateSMTP(q)
	if err != nil {
		return err
	}
	var msg []byte
	if i != nil {
		if !strings.EqualFold(i.Sender, q.Sender) {
			return errors.New("发件邮箱必须与 SMTP 登录邮箱一致")
		}
		msg, err = smtpMessage(*i, files)
		if err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return smtpFailure(err, false)
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	raw, err := dial(ctx, "tcp", net.JoinHostPort(q.Host, strconv.Itoa(q.Port)))
	if err != nil {
		return smtpFailure(err, false)
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = raw.SetDeadline(deadline); err != nil {
		return smtpFailure(err, false)
	}
	config := &tls.Config{ServerName: q.Host, MinVersion: tls.VersionTLS12, RootCAs: roots}
	conn := raw
	if q.Security == "tls" {
		secure := tls.Client(raw, config)
		if err = secure.HandshakeContext(ctx); err != nil {
			return smtpFailure(err, false)
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, q.Host)
	if err != nil {
		return smtpFailure(err, false)
	}
	if err = client.Hello("localhost"); err != nil {
		return smtpFailure(err, false)
	}
	if q.Security == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return &deliveryError{"rejected", "服务器未提供 STARTTLS，已中止连接。未发送登录信息。"}
		}
		if err = client.StartTLS(config); err != nil {
			return smtpFailure(err, false)
		}
	}
	if state, ok := client.TLSConnectionState(); !ok || !state.HandshakeComplete || len(state.VerifiedChains) == 0 {
		return errors.New("SMTP 证书校验失败，未发送登录信息")
	}
	_, available := client.Extension("AUTH")
	methods := strings.Fields(strings.ToUpper(available))
	// NetEase Coremail (163/126) advertises both LOGIN and PLAIN, but rejects
	// AUTH PLAIN for many client authorization codes while accepting AUTH LOGIN.
	preferLogin := q.Provider == "163" || q.Provider == "126" ||
		strings.HasSuffix(q.Host, ".163.com") || strings.HasSuffix(q.Host, ".126.com")
	var auth smtp.Auth
	switch {
	case preferLogin && slices.Contains(methods, "LOGIN"):
		auth = &smtpLoginAuth{host: q.Host, username: q.Username, password: q.Password}
	case slices.Contains(methods, "PLAIN"):
		auth = smtp.PlainAuth("", q.Username, q.Password, q.Host)
	case slices.Contains(methods, "LOGIN"):
		auth = &smtpLoginAuth{host: q.Host, username: q.Username, password: q.Password}
	default:
		return &deliveryError{"rejected", "服务器未提供可用的 SMTP 登录方式"}
	}
	if err = client.Auth(auth); err != nil {
		return smtpFailure(err, false)
	}
	if i == nil {
		if err = client.Noop(); err != nil {
			return smtpFailure(err, false)
		}
	} else if err = smtpDeliver(client, *i, msg); err != nil {
		return err
	}
	// NOOP or the final DATA 250 has already succeeded. A failed QUIT must
	// not turn an accepted message into a failure that invites a duplicate.
	if short := time.Now().Add(2 * time.Second); short.Before(deadline) {
		_ = raw.SetDeadline(short)
	}
	_ = client.Quit()
	return nil
}

func smtpDeliver(client *smtp.Client, i item, msg []byte) error {
	if ok, _ := client.Extension("SMTPUTF8"); !ok && strings.IndexFunc(i.Sender+i.Recipient, func(r rune) bool { return r > unicode.MaxASCII }) != -1 {
		return &deliveryError{"rejected", "SMTP 服务不支持非 ASCII 邮箱地址"}
	}
	if err := client.Mail(i.Sender); err != nil {
		return smtpFailure(err, false)
	}
	if err := client.Rcpt(i.Recipient); err != nil {
		return smtpFailure(err, false)
	}
	data, err := client.Data()
	if err != nil {
		return smtpFailure(err, false)
	}
	// Never close the DATA writer on a failed write: Close commits the
	// message. Drop the underlying connection and report uncertainty.
	if n, err := data.Write(msg); err != nil || n != len(msg) {
		return smtpFailure(err, true)
	}
	if err = data.Close(); err != nil {
		return smtpFailure(err, true)
	}
	return nil
}
