package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// Detection only reads the known local HTTP configuration. The public response
// deliberately omits its path and credential; it never contacts the QQ client.
type qqRosterDetected struct {
	Found        bool   `json:"found"`
	Endpoint     string `json:"endpoint"`
	Source       string `json:"source"`
	TokenPresent bool   `json:"tokenPresent"`
	Token        string `json:"-"`
}

func detectQQRosterSource() (qqRosterDetected, error) {
	var roots []string
	if cwd, err := os.Getwd(); err == nil {
		roots = append(roots, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		roots = append(roots, filepath.Dir(exe))
	}
	return qqRosterSourceFromRoots(roots)
}

func qqRosterSourceFromRoots(roots []string) (qqRosterDetected, error) {
	seen := map[string]bool{}
	foundInvalid := false
	for _, root := range roots {
		root, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		for depth := 0; depth < 8; depth++ {
			path := filepath.Join(root, "LLBot", "onebot_default_http.json")
			key := strings.ToLower(path)
			if !seen[key] {
				seen[key] = true
				info, err := os.Lstat(path)
				if err == nil {
					foundInvalid = true
					resolved, resolveErr := filepath.EvalSymlinks(path)
					if info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 65536 && resolveErr == nil && strings.EqualFold(resolved, path) {
						if file, openErr := os.Open(path); openErr == nil {
							data, readErr := io.ReadAll(io.LimitReader(file, 65537))
							file.Close()
							if readErr == nil && len(data) <= 65536 {
								if detected, parseErr := parseQQRosterSource(data); parseErr == nil {
									return detected, nil
								}
							}
						}
					}
				}
			}
			parent := filepath.Dir(root)
			if parent == root {
				break
			}
			root = parent
		}
	}
	if foundInvalid {
		return qqRosterDetected{}, errors.New("发现本地 OneBot 配置，但格式或地址不适用；请手动填写环回 HTTP 地址和令牌")
	}
	return qqRosterDetected{}, nil
}

func parseQQRosterSource(data []byte) (qqRosterDetected, error) {
	var config struct {
		Host  string          `json:"host"`
		Port  json.RawMessage `json:"port"`
		Path  string          `json:"path"`
		Token string          `json:"token"`
	}
	invalid := errors.New("本地 OneBot HTTP 配置格式不正确")
	if len(data) > 65536 {
		return qqRosterDetected{}, invalid
	}
	// Existing Windows LLBot launchers commonly write UTF-8 with a BOM.
	// Accept it without rewriting or weakening validation of the original file.
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	if json.Unmarshal(data, &config) != nil {
		return qqRosterDetected{}, invalid
	}
	host := strings.TrimSpace(config.Host)
	switch strings.ToLower(host) {
	case "", "0.0.0.0", "localhost":
		host = "127.0.0.1"
	case "::", "[::]", "[::1]":
		host = "::1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return qqRosterDetected{}, invalid
	}
	var portText string
	if len(config.Port) > 0 && config.Port[0] == '"' {
		if json.Unmarshal(config.Port, &portText) != nil {
			return qqRosterDetected{}, invalid
		}
	} else {
		portText = string(config.Port)
	}
	for _, c := range portText {
		if c < '0' || c > '9' {
			return qqRosterDetected{}, invalid
		}
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return qqRosterDetected{}, invalid
	}
	path := strings.TrimSpace(config.Path)
	if len(path) > 200 || strings.ContainsAny(path, "\\?#%\r\n") || strings.Contains(path, "..") || strings.Contains(path, "//") || (path != "" && !strings.HasPrefix(path, "/")) {
		return qqRosterDetected{}, invalid
	}
	for _, c := range path {
		if c != '/' && c != '-' && c != '_' && c != '.' && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return qqRosterDetected{}, invalid
		}
	}
	if len(config.Token) > 4096 || strings.IndexFunc(config.Token, unicode.IsControl) >= 0 {
		return qqRosterDetected{}, invalid
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(ip.String(), strconv.Itoa(port)), Path: strings.TrimRight(path, "/")}
	return qqRosterDetected{Found: true, Endpoint: u.String(), TokenPresent: config.Token != "", Token: config.Token, Source: "LLBot 本地 HTTP 配置"}, nil
}
