package main

import (
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// A closed set of data fields, never arbitrary CSS. A nil style preserves the
// historical template bytes and save identity. Colored spans keep ordinary
// selectable text visible in mail clients which ignore advanced gradient CSS.
type emailProductStyle struct {
	Mode       string
	StartColor string
	EndColor   string
	Direction  string
	FontSize   int
	Bold       bool
	Align      string
}

var emailProductColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func normalizeEmailProductStyle(style *emailProductStyle) (*emailProductStyle, error) {
	if style == nil {
		return nil, nil
	}
	if style.Mode != "solid" && style.Mode != "gradient" ||
		!emailProductColor.MatchString(style.StartColor) || !emailProductColor.MatchString(style.EndColor) ||
		style.Direction != "horizontal" && style.Direction != "vertical" && style.Direction != "diagonal" ||
		style.FontSize < 12 || style.FontSize > 48 ||
		style.Align != "left" && style.Align != "center" && style.Align != "right" {
		return nil, errors.New("产品名称样式格式不正确，请使用颜色选择器和12–48号字号")
	}
	copy := *style
	copy.StartColor, copy.EndColor = strings.ToLower(copy.StartColor), strings.ToLower(copy.EndColor)
	return &copy, nil
}

// Use the same deterministic cluster rules as the browser helper rather than
// version-dependent ICU segmentation. Marks, variation/skin modifiers, ZWJ
// sequences and pairs of regional indicators remain in one colored span.
func emailProductClusters(text string) []string {
	clusters := []string{}
	var previous rune
	regionalRun := 0
	regional := func(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }
	for _, r := range text {
		join := len(clusters) > 0 && previous != '\n' && r != '\n' &&
			(unicode.IsMark(r) || r == 0xfe0e || r == 0xfe0f || r >= 0x1f3fb && r <= 0x1f3ff ||
				r == 0x200d || previous == 0x200d || regional(r) && regional(previous) && regionalRun%2 == 1)
		if join {
			clusters[len(clusters)-1] += string(r)
		} else {
			clusters = append(clusters, string(r))
		}
		if regional(r) {
			regionalRun++
		} else {
			regionalRun = 0
		}
		previous = r
	}
	return clusters
}

func emailProductInterpolatedColor(start, end string, position float64) string {
	a, _ := strconv.ParseUint(start[1:], 16, 24)
	b, _ := strconv.ParseUint(end[1:], 16, 24)
	channels := [3]uint64{}
	for n, shift := range []uint{16, 8, 0} {
		x, y := float64(a>>shift&255), float64(b>>shift&255)
		channels[n] = uint64(math.Floor(x + (y-x)*position + 0.5))
	}
	return fmt.Sprintf("#%02x%02x%02x", channels[0], channels[1], channels[2])
}

func emailProductStyledText(text string, style *emailProductStyle, unresolved bool) string {
	weight := 400
	if style.Bold {
		weight = 700
	}
	var output strings.Builder
	fmt.Fprintf(&output, `<span style="display:block;color:%s;font-size:%dpx;font-weight:%d;text-align:%s;line-height:1.5">`, style.StartColor, style.FontSize, weight, style.Align)
	if style.Mode == "solid" || unresolved {
		output.WriteString(strings.ReplaceAll(stdhtml.EscapeString(text), "\n", "<br>"))
	} else {
		lines := strings.Split(text, "\n")
		for row, line := range lines {
			if row > 0 {
				output.WriteString("<br>")
			}
			clusters := emailProductClusters(line)
			for column, cluster := range clusters {
				x, y := 0.0, 0.0
				if len(clusters) > 1 {
					x = float64(column) / float64(len(clusters)-1)
				}
				if len(lines) > 1 {
					y = float64(row) / float64(len(lines)-1)
				}
				position := x
				if style.Direction == "vertical" {
					position = y
				} else if style.Direction == "diagonal" && len(lines) > 1 {
					position = (x + y) / 2
				}
				fmt.Fprintf(&output, `<span style="color:%s">%s</span>`, emailProductInterpolatedColor(style.StartColor, style.EndColor, position), stdhtml.EscapeString(cluster))
			}
		}
	}
	output.WriteString("</span>")
	return output.String()
}

// Apply style only to the first product token in visible body text. The HTML
// document title, subject, subsequent copyright and all source markup retain
// their previous semantics. Fragments remain supported without a body wrapper.
func renderEmailProductBody(source string, values map[string]string, style *emailProductStyle, unresolved bool) (string, error) {
	hasBody := false
	probe := html.NewTokenizer(strings.NewReader(source))
	for {
		tt := probe.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.StartTagToken && probe.Token().Data == "body" {
			hasBody = true
			break
		}
	}
	var output strings.Builder
	z := html.NewTokenizer(strings.NewReader(source))
	inBody, inHead, inTitle, styled := false, false, false, false
	for {
		tt := z.Next()
		raw := string(z.Raw())
		switch tt {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				return "", errors.New("HTML邮件解析失败")
			}
			if !styled {
				return "", errors.New("模板正文缺少可设置样式的产品名称参数")
			}
			return output.String(), nil
		case html.StartTagToken, html.SelfClosingTagToken:
			switch z.Token().Data {
			case "body":
				inBody = true
			case "head":
				inHead = true
			case "title":
				inTitle = true
			}
			if unresolved {
				output.WriteString(raw)
			} else {
				output.WriteString(emailParameterText(raw, values, true, false))
			}
		case html.EndTagToken:
			switch z.Token().Data {
			case "body":
				inBody = false
			case "head":
				inHead = false
			case "title":
				inTitle = false
			}
			output.WriteString(raw)
		case html.TextToken:
			eligible := !inHead && !inTitle && (!hasBody || inBody)
			parts := strings.SplitN(raw, "{{产品名称}}", 2)
			plain := func(text string) string {
				if unresolved {
					return text
				}
				return emailParameterText(text, values, true, !inTitle)
			}
			if eligible && !styled && len(parts) == 2 {
				output.WriteString(plain(parts[0]))
				value := "{{产品名称}}"
				if !unresolved {
					value = emailParameterValue("产品名称", values["产品名称"])
				}
				output.WriteString(emailProductStyledText(value, style, unresolved))
				output.WriteString(plain(parts[1]))
				styled = true
			} else {
				output.WriteString(plain(raw))
			}
		default:
			output.WriteString(raw)
		}
	}
}

func renderStyledStaticTemplate(source item, values map[string]string, style *emailProductStyle, unresolved bool) (item, error) {
	bound := source
	var err error
	if !unresolved {
		bound, err = renderStaticTaskTemplate(source, values, true)
		if err != nil {
			return source, err
		}
	}
	if style == nil {
		return bound, nil
	}
	style, err = normalizeEmailProductStyle(style)
	if err != nil {
		return source, err
	}
	bound.Body, err = renderEmailProductBody(source.Body, values, style, unresolved)
	if err != nil {
		return source, err
	}
	return normalizeContent(bound)
}
