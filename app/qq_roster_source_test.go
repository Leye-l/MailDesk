package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQQRosterSourceParsingAndSecretRedaction(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "0.0.0.0", "localhost", "::", "::1"} {
		data, _ := json.Marshal(map[string]any{"host": host, "port": 3000, "path": "/onebot", "token": "SYNTHETIC-DETECTION-SECRET"})
		data = append([]byte{0xef, 0xbb, 0xbf}, data...)
		got, err := parseQQRosterSource(data)
		if err != nil || !got.Found || !got.TokenPresent || got.Token != "SYNTHETIC-DETECTION-SECRET" || !strings.HasSuffix(got.Endpoint, ":3000/onebot") {
			t.Fatalf("valid config rejected for host %s", host)
		}
		public, _ := json.Marshal(got)
		if strings.Contains(string(public), "SYNTHETIC") || strings.Contains(string(public), "token\":") {
			t.Fatal("credential escaped public metadata")
		}
	}
	for _, data := range []string{
		`{"host":"example.org","port":3000}`, `{"host":"192.168.1.1","port":3000}`, `{"host":"127.0.0.1","port":0}`,
		`{"port":65536}`, `{"port":true}`, `{"port":3e3}`, `{"port":"+3000"}`, `{"port":3000,"path":"//attacker"}`,
		`{"port":3000,"path":"/../secret"}`, `{"port":3000,"path":"/%2f"}`, `{"port":3000,"path":"/a?token=x"}`,
		`{"port":3000,"token":"line\r\nsecret"}`, `{"port":3000} {}`,
	} {
		if _, err := parseQQRosterSource([]byte(data)); err == nil {
			t.Fatalf("invalid config accepted: %s", data)
		}
	}
}

func TestQQRosterSourceBoundedAncestorDetection(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "project", "release")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := qqRosterSourceFromRoots([]string{child}); err != nil || got.Found {
		t.Fatal("missing configuration should not be invented")
	}
	config := filepath.Join(root, "LLBot", "onebot_default_http.json")
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"host":"0.0.0.0","port":3000,"token":"SYNTHETIC-ONLY"}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := qqRosterSourceFromRoots([]string{child, child})
	if err != nil || !got.Found || got.Endpoint != "http://127.0.0.1:3000" {
		t.Fatal("fixed known config should be detected once")
	}
	public, _ := json.Marshal(got)
	if strings.Contains(string(public), root) || strings.Contains(string(public), "SYNTHETIC-ONLY") {
		t.Fatal("public detection leaks local path or token")
	}
	if err := os.WriteFile(config, make([]byte, 65537), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = qqRosterSourceFromRoots([]string{child}); err == nil {
		t.Fatal("oversized config should be rejected")
	}
}
