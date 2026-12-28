package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const maxRows = 200000

type report struct {
	Addresses           []string
	Duplicates, Invalid int
	invalidLines        []int
}

func address(s string) bool {
	if len(s) > 254 || !utf8.ValidString(s) || strings.ContainsAny(s, "\r\n\t <>\x00") || strings.Contains(s, "----") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) }) >= 0 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == "" && strings.Count(s, "@") == 1
}

// Keep file order deterministic even when chunks finish out of order.
func importAddresses(r io.Reader, workers int) (report, error) {
	if workers < 1 || workers > 32 {
		return report{}, errors.New("并发数应为 1 到 32")
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 4096)
	type row struct {
		value string
		line  int
	}
	var rows []row
	line := 0
	for sc.Scan() {
		line++
		// Match a complete literal suffix before any whitespace normalization.
		// A delimiter left in the prefix means this is not a single address.
		s := strings.TrimPrefix(sc.Text(), "\ufeff")
		s, masked := strings.CutSuffix(s, "|***|***|***")
		if !masked {
			s, masked = strings.CutSuffix(s, "----***----***----***")
		}
		if strings.Contains(s, "----") || strings.ContainsAny(s, ",;\t|") {
			return report{}, fmt.Errorf("第 %d 行格式不符：只接受单列地址或后三列均为 *** 的脱敏名单。请勿提供密码或令牌", line)
		}
		if !masked {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
		}
		if len(rows) >= maxRows || len(s) > 254 {
			return report{}, fmt.Errorf("第 %d 行超出 20 万行或单地址 254 字节上限", line)
		}
		rows = append(rows, row{value: s, line: line})
	}
	if sc.Err() != nil {
		return report{}, fmt.Errorf("第 %d 行读取失败或行过长", line+1)
	}
	const chunk = 256
	queue := make(chan int, workers)
	var wg sync.WaitGroup
	for range min(workers, (len(rows)+chunk-1)/chunk) {
		wg.Go(func() {
			for start := range queue {
				for i := start; i < min(len(rows), start+chunk); i++ {
					if !address(rows[i].value) {
						rows[i].value = ""
					}
				}
			}
		})
	}
	for i := 0; i < len(rows); i += chunk {
		queue <- i
	}
	close(queue)
	wg.Wait()
	seen := make(map[string]struct{}, len(rows))
	out := report{invalidLines: []int{}}
	for _, row := range rows {
		s := row.value
		if s == "" {
			out.Invalid++
			if len(out.invalidLines) < 6 {
				out.invalidLines = append(out.invalidLines, row.line)
			}
			continue
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			out.Duplicates++
			continue
		}
		seen[key] = struct{}{}
		out.Addresses = append(out.Addresses, s)
	}
	return out, nil
}

func load(path string) (report, error) {
	f, err := os.Open(path)
	if err != nil {
		return report{}, errors.New("地址文件打开失败")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return report{}, errors.New("请使用不超过 32 MiB 的普通文本文件")
	}
	return importAddresses(f, min(8, runtime.GOMAXPROCS(0)))
}

func (r report) summary() string {
	return fmt.Sprintf("unique=%d duplicate=%d invalid=%d", len(r.Addresses), r.Duplicates, r.Invalid)
}
