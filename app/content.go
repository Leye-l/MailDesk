package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Mirror the editor's limited schema, without remote resources, event attributes,
// styles, embeds or arbitrary client markup. Both stored and outgoing HTML pass here.
func normalizeContent(i item) (item, error) {
	if len(i.Body) > 65536 || !utf8.ValidString(i.Body) {
		return i, errors.New("正文过长，请缩短到 64 KiB 以内")
	}
	switch i.Format {
	case "", "Text":
		i.Format = "Text"
		return i, nil
	case "HTML":
	case emailHTMLFormat:
		return normalizeEmailHTML(i)
	default:
		return i, errors.New("正文格式无效")
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(i.Body), root)
	if err != nil {
		return i, errors.New("正文格式解析失败，请粘贴为纯文本")
	}
	var buf bytes.Buffer
	for _, n := range nodes {
		if err := filterNode(n, 0); err != nil {
			return i, err
		}
		if err := html.Render(&buf, n); err != nil {
			return i, err
		}
	}
	if buf.Len() > 65536 {
		return i, errors.New("正文过长，请缩短到 64 KiB 以内")
	}
	i.Body = buf.String()
	return i, nil
}

func filterNode(n *html.Node, depth int) error {
	if depth > 40 {
		return errors.New("正文嵌套过深，请清除格式")
	}
	if n.Type == html.TextNode {
		return nil
	}
	if n.Type != html.ElementNode || n.Namespace != "" {
		return errors.New("正文包含不支持的内容，请清除格式")
	}
	attrs := n.Attr
	n.Attr = nil
	switch n.Data {
	case "p", "br", "strong", "em", "u", "s", "ul", "ol", "li", "blockquote", "code", "h2", "h3", "hr":
	case "a":
		var href string
		for _, a := range attrs {
			if a.Key == "href" && a.Namespace == "" {
				href = strings.TrimSpace(a.Val)
			}
		}
		u, err := url.Parse(href)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(href, "\\") || len(href) > 2048 {
			return errors.New("超链接仅支持完整的 HTTPS 网址")
		}
		n.Attr = []html.Attribute{{Key: "href", Val: u.String()}, {Key: "rel", Val: "noopener noreferrer"}}
	default:
		return errors.New("正文包含不支持的格式，请清除格式后重试")
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if err := filterNode(c, depth+1); err != nil {
			return err
		}
	}
	return nil
}
func hasContent(i item) bool {
	if !htmlMailFormat(i.Format) {
		return strings.TrimSpace(i.Body) != ""
	}
	z := html.NewTokenizer(strings.NewReader(i.Body))
	insideHead := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.TextToken:
			if i.Format == emailHTMLFormat && insideHead {
				continue
			}
			if strings.TrimFunc(string(z.Text()), func(c rune) bool { return unicode.IsSpace(c) || unicode.Is(unicode.Cf, c) }) != "" {
				return true
			}
		case html.StartTagToken:
			if i.Format == emailHTMLFormat {
				t := z.Token()
				if t.Data == "head" {
					insideHead = true
				}
			}
		case html.EndTagToken:
			if i.Format == emailHTMLFormat {
				t := z.Token()
				if t.Data == "head" {
					insideHead = false
				}
			}
		}
	}
}

// Browser file contents are sent with one message. Draft attachments use the
// protected store in draft_files.go; a file name is never a filesystem path.
type attachment struct {
	Name    string
	Content []byte
}

const maxFileBytes = 2 << 20

var fileTypes = map[string]string{
	".txt": "text/plain", ".csv": "text/csv", ".pdf": "application/pdf",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

func extension(name string) string { return strings.ToLower(path.Ext(name)) }
func checkFiles(files []attachment) error {
	if len(files) > 5 {
		return errors.New("每封邮件最多 5 个附件")
	}
	total := 0
	seen := map[string]bool{}
	for _, f := range files {
		total += len(f.Content)
		if total > maxFileBytes {
			return errors.New("附件合计不能超过 2 MiB")
		}
		if f.Name == "" || len(f.Name) > 180 || strings.TrimSpace(f.Name) != f.Name || strings.ContainsAny(f.Name, "/\\:*?\"<>|") ||
			strings.IndexFunc(f.Name, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) >= 0 {
			return errors.New("附件文件名无效或过长")
		}
		key := strings.ToLower(f.Name)
		if seen[key] {
			return fmt.Errorf("附件重名：%s", f.Name)
		}
		seen[key] = true
		if len(f.Content) == 0 {
			return fmt.Errorf("%s 是空文件", f.Name)
		}
		if !fileFormatMatches(extension(f.Name), f.Content) {
			return fmt.Errorf("%s 的格式不受支持或与扩展名不符", f.Name)
		}
	}
	return nil
}

func fileFormatMatches(ext string, data []byte) bool {
	switch ext {
	case ".txt", ".csv":
		return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
	case ".pdf":
		return bytes.HasPrefix(data, []byte("%PDF-"))
	case ".jpg", ".jpeg":
		return bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff})
	case ".png":
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case ".docx", ".xlsx", ".pptx":
		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
			return false
		}
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return false
		}
		expected := map[string]string{".docx": "word/document.xml", ".xlsx": "xl/workbook.xml", ".pptx": "ppt/presentation.xml"}[ext]
		var contents, main bool
		for _, f := range r.File {
			if strings.HasSuffix(strings.ToLower(f.Name), "/vbaproject.bin") {
				return false
			}
			if f.Name == "[Content_Types].xml" {
				contents = true
			}
			if f.Name == expected {
				main = true
			}
		}
		return contents && main
	}
	return false
}
