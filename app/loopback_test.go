package main

import (
	"errors"
	"net"
	"strings"
	"testing"
)

type portListener struct {
	port   int
	closed bool
}

func (l *portListener) Accept() (net.Conn, error) { return nil, errors.New("unused") }
func (l *portListener) Close() error              { l.closed = true; return nil }
func (l *portListener) Addr() net.Addr            { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: l.port} }
func TestBrowserListenerPortRange(t *testing.T) {
	low := &portListener{port: 6697}
	calls := 0
	got, err := browserListenerWith(func(network, host string) (net.Listener, error) {
		calls++
		if network != "tcp4" || !strings.HasPrefix(host, "127.0.0.1:") {
			t.Fatal("not loopback")
		}
		if calls == 1 {
			return low, nil
		}
		if calls == 2 {
			return nil, errors.New("busy")
		}
		if host != "127.0.0.1:25001" {
			t.Fatal("wrong retry")
		}
		return &portListener{port: 25001}, nil
	}, func() int {
		if calls < 2 {
			return 25000
		}
		return 25001
	})
	if err != nil || got.Addr().(*net.TCPAddr).Port != 25001 || !low.closed || calls != 3 {
		t.Fatal("unsafe port or failed retry")
	}
	safe := &portListener{port: 50000}
	got, err = browserListenerWith(func(string, string) (net.Listener, error) { return safe, nil }, func() int { t.Fatal("unnecessary retry"); return 0 })
	if err != nil || got != safe || safe.closed {
		t.Fatal("safe ephemeral port replaced")
	}
	attempts := 0
	got, err = browserListenerWith(func(string, string) (net.Listener, error) { attempts++; return nil, errors.New("busy") }, func() int { return 20000 })
	if err == nil || got != nil || attempts != 65 {
		t.Fatal("retry bound")
	}
}

func TestBrowserListenerPrefersFixedPortAndFallsBackWhenBusy(t *testing.T) {
	fixed := &portListener{port: defaultBrowserPort}
	got, err := browserListenerPrefer(func(network, host string) (net.Listener, error) {
		if network != "tcp4" || host != "127.0.0.1:23180" {
			t.Fatalf("unexpected listen target %s %s", network, host)
		}
		return fixed, nil
	}, defaultBrowserPort, func() int { t.Fatal("unexpected fallback"); return 0 })
	if err != nil || got != fixed || fixed.closed {
		t.Fatalf("fixed port not used: err=%v got=%v", err, got)
	}

	fallback := &portListener{port: 41234}
	calls := 0
	got, err = browserListenerPrefer(func(network, host string) (net.Listener, error) {
		calls++
		if calls == 1 {
			if host != "127.0.0.1:23180" {
				t.Fatalf("expected fixed port first, got %s", host)
			}
			return nil, errors.New("address already in use")
		}
		return fallback, nil
	}, defaultBrowserPort, func() int { return 41234 })
	if err != nil || got != fallback || calls != 2 {
		t.Fatalf("fallback failed when fixed port busy: err=%v calls=%d", err, calls)
	}
}
