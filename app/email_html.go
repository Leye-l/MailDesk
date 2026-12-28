package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	stdhtml "html"
)

const emailHTMLFormat = "EmailHTML"

var emailTemplateToken = regexp.MustCompile(`\{\{([A-Za-z0-9_\p{Han}]{1,40})\}\}`)
var emailTemplateName = regexp.MustCompile(`^[A-Za-z0-9_\p{Han}]{1,40}$`)
var emailCode6 = regexp.MustCompile(`^[0-9]{6}$`)
var emailCSSFunction = regexp.MustCompile(`([A-Za-z_-][A-Za-z0-9_-]*)\s*\(`)
var emailCSSProperty = regexp.MustCompile(`^[a-z-]+$`)
var emailDimension = regexp.MustCompile(`^[0-9]{1,4}%?$`)
var emailValueLineBreaks = regexp.MustCompile(`\n+`)
var emailClassList = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,47}(\s+[A-Za-z][A-Za-z0-9_-]{0,47})*$`)
var emailCSSIdent = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,47}$`)
var emailCSSClassSel = regexp.MustCompile(`^\.[A-Za-z][A-Za-z0-9_-]{0,47}(:(hover|focus))?$`)
var emailCSSStop = regexp.MustCompile(`^(?i)(from|to|100%|[0-9]{1,2}%)$`)
var emailCSSMediaReduced = regexp.MustCompile(`^\(\s*prefers-reduced-motion\s*:\s*reduce\s*\)$`)

func isEmailURLField(name string) bool {
	return name == "重置密码链接" || strings.HasSuffix(name, "链接")
}

func isEmailURLToken(raw string) bool {
	if !strings.HasPrefix(raw, "{{") || !strings.HasSuffix(raw, "}}") {
		return false
	}
	name := raw[2 : len(raw)-2]
	return emailTemplateName.MatchString(name) && isEmailURLField(name)
}

func htmlMailFormat(format string) bool { return format == "HTML" || format == emailHTMLFormat }
func mailWireFormat(format string) string {
	if format == emailHTMLFormat {
		return "HTML"
	}
	return format
}

func emailTemplateFields(subject, body string) ([]string, error) {
	all := subject + "\n" + body
	clean := emailTemplateToken.ReplaceAllString(all, "")
	if strings.Contains(clean, "{{") || strings.Contains(clean, "}}") || strings.Contains(all, "{{{") || strings.Contains(all, "}}}") {
		return nil, errors.New("模板变量须为 {{字段名}}，不能嵌套、留空或包含空格")
	}
	seen := map[string]bool{}
	for _, match := range emailTemplateToken.FindAllStringSubmatch(all, -1) {
		seen[match[1]] = true
	}
	fields := make([]string, 0, len(seen))
	for name := range seen {
		fields = append(fields, name)
	}
	sort.Strings(fields)
	return fields, nil
}

func emailHasUnfilledVariables(i item) bool {
	return i.Format == emailHTMLFormat && (strings.Contains(i.Subject+i.Body, "{{") || strings.Contains(i.Subject+i.Body, "}}"))
}

func emailHTTPS(raw string) bool {
	if raw == "" || len(raw) > 2048 || !utf8.ValidString(raw) || strings.Contains(raw, "\\") ||
		strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.Contains(decoded, "\\") || strings.IndexFunc(decoded, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return false
	}
	// Hosts cannot contain percent escapes, HTML delimiters, or separators.
	return !strings.ContainsAny(u.Hostname(), "%<>\"'{}")
}

// A separate, intentionally narrow email schema preserves validated source
// bytes. It never expands the old rich-editor HTML allowlist or loads resources.
func normalizeEmailHTML(i item) (item, error) {
	if _, err := emailTemplateFields(i.Subject, i.Body); err != nil {
		return i, err
	}
	z := html.NewTokenizer(strings.NewReader(i.Body))
	depth, nodes := 0, 0
	stack := []string{}
	void := map[string]bool{"meta": true, "br": true, "hr": true}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return i, errors.New("HTML邮件解析失败")
			}
			if depth != 0 {
				return i, errors.New("HTML邮件标签未完整闭合")
			}
			return i, nil
		case html.DoctypeToken:
			t := z.Token()
			if t.Data != "html" || len(t.Attr) != 0 {
				return i, errors.New("HTML邮件仅支持标准 HTML doctype")
			}
		case html.CommentToken:
			comment := strings.ToLower(string(z.Text()))
			if strings.ContainsAny(comment, "<>") || strings.Contains(comment, "[if") || strings.Contains(comment, "{{") || strings.Contains(comment, "}}") {
				return i, errors.New("HTML邮件不支持条件注释、嵌入内容或注释变量")
			}
		case html.TextToken:
			if len(stack) > 0 && stack[len(stack)-1] == "style" {
				if err := validateEmailStyleSheet(string(z.Text())); err != nil {
					return i, err
				}
				continue
			}
			if len(stack) > 0 && (stack[len(stack)-1] == "head" || stack[len(stack)-1] == "html") && strings.TrimSpace(string(z.Text())) != "" {
				return i, errors.New("HTML邮件结构不正确")
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			nodes++
			if nodes > 4000 || depth > 60 {
				return i, errors.New("HTML邮件节点过多或嵌套过深")
			}
			if !emailRawAttributesUnique(string(z.Raw())) {
				return i, errors.New("HTML邮件属性须使用唯一名称和完整引号")
			}
			t := z.Token()
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			if err := validateEmailElement(t, parent, i.Kind == "template"); err != nil {
				return i, err
			}
			if !void[t.Data] {
				if tt == html.SelfClosingTagToken {
					return i, errors.New("HTML邮件非空标签须明确闭合")
				}
				stack = append(stack, t.Data)
				depth++
			}
		case html.EndTagToken:
			t := z.Token()
			if depth == 0 || stack[len(stack)-1] != t.Data {
				return i, errors.New("HTML邮件标签嵌套或闭合顺序不正确")
			}
			stack = stack[:len(stack)-1]
			depth--
		default:
			return i, errors.New("HTML邮件包含不支持的内容")
		}
	}
}

// x/net/html intentionally discards duplicate attributes during tokenization.
// Validate this small raw grammar first so a different mail renderer cannot
// choose an unchecked duplicate value. All email attributes must be quoted.
func emailRawAttributesUnique(raw string) bool {
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' }
	i := 1
	for i < len(raw) && !space(raw[i]) && raw[i] != '>' && raw[i] != '/' {
		i++
	}
	seen := map[string]bool{}
	for i < len(raw) {
		for i < len(raw) && space(raw[i]) {
			i++
		}
		if i >= len(raw) {
			return false
		}
		if raw[i] == '>' {
			return i == len(raw)-1
		}
		if raw[i] == '/' {
			return i+1 == len(raw)-1 && raw[i+1] == '>'
		}
		start := i
		for i < len(raw) && (raw[i] >= 'a' && raw[i] <= 'z' || raw[i] >= 'A' && raw[i] <= 'Z' || raw[i] >= '0' && raw[i] <= '9' || raw[i] == '-') {
			i++
		}
		if i == start {
			return false
		}
		key := strings.ToLower(raw[start:i])
		if seen[key] {
			return false
		}
		seen[key] = true
		for i < len(raw) && space(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] != '=' {
			return false
		}
		i++
		for i < len(raw) && space(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] != '\'' && raw[i] != '"' {
			return false
		}
		quote := raw[i]
		i++
		for i < len(raw) && raw[i] != quote {
			i++
		}
		if i >= len(raw) {
			return false
		}
		i++
		if i < len(raw) && !space(raw[i]) && raw[i] != '/' && raw[i] != '>' {
			return false
		}
	}
	return false
}

func validateEmailElement(t html.Token, parent string, template bool) error {
	allowed := map[string]bool{"html": true, "head": true, "meta": true, "title": true, "style": true, "body": true,
		"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "td": true, "th": true,
		"div": true, "span": true, "p": true, "br": true, "hr": true, "h1": true, "h2": true, "h3": true,
		"h4": true, "h5": true, "h6": true, "strong": true, "b": true, "em": true, "i": true, "u": true,
		"s": true, "ul": true, "ol": true, "li": true, "blockquote": true, "code": true, "a": true}
	bad := errors.New("HTML邮件含不支持的标签、属性或外部资源")
	if !allowed[t.Data] {
		return bad
	}
	if t.Data == "style" {
		if parent != "head" || len(t.Attr) != 0 {
			return bad
		}
		return nil
	}
	seen := map[string]bool{}
	attrs := map[string]string{}
	for _, a := range t.Attr {
		key := strings.ToLower(a.Key)
		if seen[key] || a.Namespace != "" {
			return bad
		}
		seen[key], attrs[key] = true, a.Val
		if key == "href" && t.Data == "a" {
			if template && isEmailURLToken(a.Val) {
				continue
			}
			if !emailHTTPS(a.Val) || strings.ContainsAny(a.Val, "{}") {
				return errors.New("HTML邮件链接仅支持完整且不含凭据的 HTTPS 网址")
			}
			continue
		}
		if strings.Contains(a.Val, "{{") || strings.Contains(a.Val, "}}") {
			return errors.New("模板变量仅可放在正文文本或完整链接 href 中")
		}
		switch key {
		case "style":
			if err := validateEmailStyle(a.Val); err != nil {
				return err
			}
		case "class":
			trimmed := strings.TrimSpace(a.Val)
			if t.Data == "html" || t.Data == "head" || t.Data == "meta" || t.Data == "title" || len(trimmed) == 0 || len(trimmed) > 160 || !emailClassList.MatchString(trimmed) {
				return bad
			}
		case "lang":
			if !singleLine(a.Val, 32) || strings.ContainsAny(a.Val, "<>\"'") {
				return bad
			}
		case "dir":
			if a.Val != "ltr" && a.Val != "rtl" && a.Val != "auto" {
				return bad
			}
		case "title":
			if !singleLine(a.Val, 512) {
				return bad
			}
		case "role":
			if a.Val != "presentation" {
				return bad
			}
		case "width", "height", "cellpadding", "cellspacing", "border", "colspan", "rowspan":
			if !emailDimension.MatchString(a.Val) {
				return bad
			}
		case "align":
			if a.Val != "left" && a.Val != "right" && a.Val != "center" {
				return bad
			}
		case "valign":
			if a.Val != "top" && a.Val != "middle" && a.Val != "bottom" {
				return bad
			}
		case "target":
			if t.Data != "a" || (a.Val != "_blank" && a.Val != "_self") {
				return bad
			}
		case "rel":
			if t.Data != "a" || (a.Val != "noopener noreferrer" && a.Val != "noreferrer noopener" && a.Val != "noopener" && a.Val != "noreferrer") {
				return bad
			}
		case "charset", "name", "content":
			if t.Data != "meta" {
				return bad
			}
		default:
			return bad
		}
	}
	if t.Data == "meta" {
		if len(attrs) == 1 && strings.EqualFold(attrs["charset"], "utf-8") {
			return nil
		}
		if len(attrs) != 2 || attrs["name"] != "viewport" || attrs["content"] != "width=device-width, initial-scale=1.0" {
			return bad
		}
	}
	if t.Data == "a" && !seen["href"] {
		return errors.New("HTML邮件超链接缺少 HTTPS href")
	}
	return nil
}

func validateEmailStyle(style string) error {
	bad := errors.New("HTML邮件包含不支持或危险的内联样式")
	if len(style) > 4096 {
		return bad
	}
	properties := map[string]bool{"margin": true, "margin-top": true, "margin-bottom": true, "margin-left": true, "margin-right": true,
		"padding": true, "padding-top": true, "padding-bottom": true, "padding-left": true, "padding-right": true,
		"background": true, "background-color": true, "background-image": true, "background-size": true, "background-position": true, "color": true,
		"font-family": true, "font-size": true, "font-weight": true, "font-style": true, "-webkit-font-smoothing": true,
		"text-align": true, "text-decoration": true, "text-transform": true, "letter-spacing": true, "line-height": true,
		"width": true, "max-width": true, "min-width": true, "height": true, "max-height": true, "min-height": true,
		"border": true, "border-top": true, "border-bottom": true, "border-left": true, "border-right": true,
		"border-radius": true, "border-color": true, "border-width": true, "border-style": true, "border-collapse": true,
		"border-spacing": true, "overflow": true, "box-shadow": true, "box-sizing": true, "display": true, "vertical-align": true,
		"word-break": true, "word-wrap": true, "overflow-wrap": true, "white-space": true, "table-layout": true,
		"opacity": true, "transform": true, "transform-origin": true, "transition": true, "outline": true,
		"animation": true, "animation-name": true, "animation-duration": true, "animation-timing-function": true,
		"animation-delay": true, "animation-iteration-count": true, "animation-direction": true, "animation-fill-mode": true}
	allowedFuncs := map[string]bool{
		"rgb": true, "rgba": true, "linear-gradient": true, "radial-gradient": true, "cubic-bezier": true,
		"translate": true, "translatex": true, "translatey": true, "translate3d": true,
		"scale": true, "scalex": true, "scaley": true, "rotate": true, "skewx": true, "skewy": true,
	}
	for _, decl := range strings.Split(style, ";") {
		if strings.TrimSpace(decl) == "" {
			continue
		}
		property, value, ok := strings.Cut(decl, ":")
		property, value = strings.ToLower(strings.TrimSpace(property)), strings.TrimSpace(value)
		if !ok || !emailCSSProperty.MatchString(property) || !properties[property] || value == "" {
			return bad
		}
		for _, r := range value {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || unicode.Is(unicode.Han, r) || strings.ContainsRune(" #%.,()'\"-+", r)) {
				return bad
			}
		}
		for _, match := range emailCSSFunction.FindAllStringSubmatch(value, -1) {
			name := strings.ToLower(match[1])
			if !allowedFuncs[name] {
				return bad
			}
		}
		if strings.Count(value, "(") != strings.Count(value, ")") || strings.Count(value, "(") > 8 {
			return bad
		}
	}
	return nil
}

// validateEmailStyleSheet permits only safe head-scoped animation stylesheets:
// @keyframes blocks, class-only selectors (.cls, .cls:hover, .cls:focus), and
// @media (prefers-reduced-motion: reduce). Every declaration passes validateEmailStyle.
func validateEmailStyleSheet(css string) error {
	bad := errors.New("HTML邮件样式表仅支持安全的动画关键帧与类选择器")
	if len(css) > 16384 || !utf8.ValidString(css) || strings.ContainsAny(css, "<>\\") ||
		strings.Contains(css, "/*") || strings.Contains(css, "*/") ||
		strings.Contains(css, "{{") || strings.Contains(css, "}}") {
		return bad
	}
	return parseEmailCSSRules(css, true)
}

func parseEmailCSSRules(src string, allowAt bool) error {
	bad := errors.New("HTML邮件样式表仅支持安全的动画关键帧与类选择器")
	i, n := 0, len(src)
	skipSpace := func() {
		for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n' || src[i] == '\f') {
			i++
		}
	}
	readBalanced := func() (string, bool) {
		if i >= n || src[i] != '{' {
			return "", false
		}
		depth := 1
		start := i + 1
		i++
		for i < n && depth > 0 {
			switch src[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
			i++
		}
		if depth != 0 {
			return "", false
		}
		return src[start : i-1], true
	}
	for {
		skipSpace()
		if i >= n {
			return nil
		}
		start := i
		for i < n && src[i] != '{' && src[i] != '}' && src[i] != ';' {
			i++
		}
		if i >= n || src[i] != '{' {
			return bad
		}
		prelude := strings.TrimSpace(src[start:i])
		block, ok := readBalanced()
		if !ok || prelude == "" {
			return bad
		}
		if strings.HasPrefix(prelude, "@") {
			if !allowAt {
				return bad
			}
			lower := strings.ToLower(prelude)
			if strings.HasPrefix(lower, "@keyframes ") {
				name := strings.TrimSpace(prelude[len("@keyframes "):])
				if !emailCSSIdent.MatchString(name) {
					return bad
				}
				if err := parseEmailKeyframesBlock(block); err != nil {
					return err
				}
				continue
			}
			if strings.HasPrefix(lower, "@media ") {
				query := strings.TrimSpace(prelude[len("@media "):])
				if !emailCSSMediaReduced.MatchString(strings.ToLower(query)) {
					return bad
				}
				if err := parseEmailCSSRules(block, false); err != nil {
					return err
				}
				continue
			}
			return bad
		}
		for _, sel := range strings.Split(prelude, ",") {
			if !emailCSSClassSel.MatchString(strings.TrimSpace(sel)) {
				return bad
			}
		}
		if strings.ContainsAny(block, "{}") {
			return bad
		}
		if err := validateEmailStyle(block); err != nil {
			return err
		}
	}
}

func parseEmailKeyframesBlock(block string) error {
	bad := errors.New("HTML邮件动画关键帧格式不受支持")
	i, n := 0, len(block)
	count := 0
	for {
		for i < n && (block[i] == ' ' || block[i] == '\t' || block[i] == '\r' || block[i] == '\n' || block[i] == '\f') {
			i++
		}
		if i >= n {
			if count == 0 {
				return bad
			}
			return nil
		}
		start := i
		for i < n && block[i] != '{' && block[i] != '}' {
			i++
		}
		if i >= n || block[i] != '{' {
			return bad
		}
		stops := strings.TrimSpace(block[start:i])
		if stops == "" {
			return bad
		}
		for _, stop := range strings.Split(stops, ",") {
			if !emailCSSStop.MatchString(strings.TrimSpace(stop)) {
				return bad
			}
		}
		i++
		bodyStart := i
		for i < n && block[i] != '{' && block[i] != '}' {
			i++
		}
		if i >= n || block[i] != '}' {
			return bad
		}
		if err := validateEmailStyle(block[bodyStart:i]); err != nil {
			return err
		}
		i++
		count++
	}
}

// Text parameters are multiline; addresses, links and generated codes remain
// single-line values. Copy library tokens also render multiline marketing text.
// Canonical configuration retains LF, never HTML markup.
func emailMultilineField(name string) bool {
	return isCopyLibraryField(name) || (!isEmailURLField(name) && !autoEmailField(name))
}

func emailParameterValue(name, value string) string {
	if emailMultilineField(name) {
		return emailLF(value)
	}
	return value
}

func emailPlainParameter(value string) string {
	return emailValueLineBreaks.ReplaceAllString(value, " ")
}

func emailParameterText(source string, values map[string]string, keepAutomatic, multiline bool) string {
	return emailTemplateToken.ReplaceAllStringFunc(source, func(token string) string {
		name := token[2 : len(token)-2]
		if keepAutomatic && autoEmailField(name) {
			return token
		}
		value := emailParameterValue(name, values[name])
		if multiline {
			return strings.ReplaceAll(stdhtml.EscapeString(value), "\n", "<br>")
		}
		return stdhtml.EscapeString(emailPlainParameter(value))
	})
}

// Validation deliberately still forbids variables in arbitrary attributes,
// comments and active/raw-text elements. The sole attribute exception is an
// entire HTTPS reset-link href. Preserve original raw source instead of DOM
// serializing so email table layout, styles and quoting stay byte-for-byte.
// <title> is RCDATA, not visible HTML flow: its newlines become spaces rather
// than literal <br> text. Ordinary text nodes receive escaped lines with <br>.
func renderEmailBody(source string, values map[string]string, keepAutomatic bool) (string, error) {
	var output strings.Builder
	z := html.NewTokenizer(strings.NewReader(source))
	inTitle, inStyle := false, false
	for {
		tt := z.Next()
		raw := string(z.Raw())
		switch tt {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return "", errors.New("HTML邮件解析失败")
			}
			return output.String(), nil
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			output.WriteString(emailParameterText(raw, values, keepAutomatic, false))
			if t.Data == "title" {
				inTitle = true
			} else if t.Data == "style" {
				inStyle = true
			}
		case html.EndTagToken:
			t := z.Token()
			if t.Data == "title" {
				inTitle = false
			} else if t.Data == "style" {
				inStyle = false
			}
			output.WriteString(raw)
		case html.TextToken:
			if inStyle {
				output.WriteString(raw)
			} else {
				output.WriteString(emailParameterText(raw, values, keepAutomatic, !inTitle))
			}
		default:
			output.WriteString(raw)
		}
	}
}

func renderEmailSubject(source string, values map[string]string, keepAutomatic bool) string {
	return emailTemplateToken.ReplaceAllStringFunc(source, func(token string) string {
		name := token[2 : len(token)-2]
		if keepAutomatic && autoEmailField(name) {
			return token
		}
		return emailPlainParameter(emailParameterValue(name, values[name]))
	})
}

func renderEmailTemplate(i item, values map[string]string) (item, error) {
	if i.Format != emailHTMLFormat {
		if len(values) != 0 {
			return i, errors.New("仅完整 HTML 邮件模板支持模板变量")
		}
		return i, nil
	}
	fields, err := emailTemplateFields(i.Subject, i.Body)
	if err != nil {
		return i, err
	}
	if len(fields) != len(values) {
		return i, errors.New("请填写全部模板变量，且不要提交未声明的字段")
	}
	expected := map[string]bool{}
	for _, name := range fields {
		expected[name] = true
	}
	for name, value := range values {
		if !emailTemplateName.MatchString(name) || !expected[name] {
			return i, errors.New("模板变量包含未声明的字段")
		}
		limit, bytes := 2000, 8000
		if name == "产品名称" {
			limit, bytes = 500, 2000
		} else if autoEmailField(name) && !isCopyLibraryField(name) {
			limit, bytes = 200, 800
		}
		value = emailParameterValue(name, value)
		if strings.Contains(value, "{{") || strings.Contains(value, "}}") || strings.TrimSpace(value) == "" || !utf8.ValidString(value) {
			return i, fmt.Errorf("模板变量 %s 不能为空或包含其他变量", name)
		}
		if isEmailURLField(name) {
			if !emailHTTPS(value) {
				return i, fmt.Errorf("%s须为完整且不含凭据的 HTTPS 网址", name)
			}
		} else {
			if len(value) > bytes || utf8.RuneCountInString(value) > limit {
				return i, fmt.Errorf("模板变量 %s 过长，最多%d字", name, limit)
			}
			if strings.IndexFunc(value, func(r rune) bool {
				return unicode.IsControl(r) && !(r == '\n' && emailMultilineField(name))
			}) >= 0 {
				return i, fmt.Errorf("模板变量 %s 含不支持的控制字符；仅普通文本参数支持换行", name)
			}
		}
		if name == "6位验证码" && !emailCode6.MatchString(value) {
			return i, errors.New("验证码须为6位数字")
		}
	}
	if _, err = normalizeEmailHTML(i); err != nil {
		return i, err
	}
	i.Subject = renderEmailSubject(i.Subject, values, false)
	i.Body, err = renderEmailBody(i.Body, values, false)
	if err != nil {
		return i, err
	}
	i.Kind = "draft"
	if !singleLine(i.Subject, 512) || emailHasUnfilledVariables(i) {
		return i, errors.New("模板主题过长、包含控制字符或仍有未填写变量")
	}
	return normalizeContent(i)
}
