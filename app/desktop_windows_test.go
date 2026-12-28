//go:build windows

package main

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestDesktopABI(t *testing.T) {
	want := [3]uintptr{72, 48, 976}
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = [3]uintptr{40, 32, 956}
	}
	got := [3]uintptr{unsafe.Sizeof(trayClass{}), unsafe.Sizeof(trayMessage{}), unsafe.Sizeof(trayIcon{})}
	if got != want {
		t.Fatalf("window class / message / icon sizes: %v, expected %v", got, want)
	}
}

func TestDesktopConsoleGuard(t *testing.T) {
	for _, tc := range []struct {
		args  int
		count uintptr
		first uint32
		hide  bool
	}{
		{1, 1, 7, true}, {1, 2, 7, false}, {1, 1, 8, false}, {1, 0, 0, false}, {2, 1, 7, false},
	} {
		if exclusiveConsole(tc.args, tc.count, tc.first, 7) != tc.hide {
			t.Errorf("console guard %+v", tc)
		}
	}
}

func TestDesktopMenuDispatch(t *testing.T) {
	for _, modern := range []bool{false, true} {
		opened, quit := 0, 0
		state := trayWindow{modern: modern, open: func() { opened++ }, quit: func() { quit++ }}
		state.selectEvent(0x0203, nil)
		state.selectEvent(0x0401, nil)
		state.selectEvent(0x0201, nil) // no action on a single click
		for _, id := range []uintptr{0, trayOpen, trayQuit} {
			pick := func() uintptr { return id }
			state.selectEvent(0x007b, pick)
			state.selectEvent(0x0205, pick)
		}
		if opened != 3 || quit != 1 {
			t.Fatalf("unexpected commands: opens=%d quit=%d", opened, quit)
		}
	}
}

func TestDesktopNoBrowser(t *testing.T) {
	t.Setenv("MAILDESK_NO_BROWSER", "1")
	if err := desktop("http://127.0.0.1:8080/", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := desktop("https://example.com", nil, nil); err == nil {
		t.Fatal("non-local URL accepted")
	}
}

func TestDesktopResources(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("resources target Windows x64")
	}
	var module windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &module); err != nil {
		t.Fatal(err)
	}
	for _, id := range []windows.ResourceID{windows.RT_GROUP_ICON, windows.RT_MANIFEST, windows.RT_VERSION} {
		resource, err := windows.FindResource(module, windows.ResourceID(1), id)
		if err != nil {
			t.Fatalf("missing PE resource %d: %v", id, err)
		}
		data, err := windows.LoadResourceData(module, resource)
		if err != nil || len(data) < 6 {
			t.Fatalf("empty PE resource %d: %v", id, err)
		}
		if id == windows.RT_GROUP_ICON && data[4] < 8 {
			t.Fatal("missing high-DPI icon sizes")
		}
		if id == windows.RT_MANIFEST && !strings.Contains(string(data), "asInvoker") {
			t.Fatal("unexpected manifest")
		}
	}
}

// Use our own invisible message window, never the real shell: these fakes
// cannot add icons, open a browser, hide a console, or touch another app.
func TestDesktopLoop(t *testing.T) {
	const address = "http://127.0.0.1:12345/"
	for _, tc := range []string{"open and close", "no shell", "browser error", "service stop"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var window uintptr
			var sequence strings.Builder
			record := func(s string) { sequence.WriteString(s) }
			var mock trayPlatform
			mock.notify = func(op uintptr, n *trayIcon) bool {
				if n.window == 0 || n.icon == 0 || n.message != trayEvent {
					t.Error("empty tray state")
				}
				window = n.window
				switch op {
				case trayAdd:
					record("add ")
				case trayModify:
					record("modify ")
				case trayDelete:
					record("delete ")
				case traySetVersion:
					record("v4 ")
				}
				return tc != "no shell"
			}
			mock.hideConsole = func() uintptr {
				record("console ")
				if tc == "service stop" {
					cancel()
					return 0
				}
				trayPost.Call(window, trayEvent, 0, 0x10203)
				if tc == "open and close" {
					trayPost.Call(window, 0x0010, 0, 0)
					trayPost.Call(window, 0x0010, 0, 0)
				}
				return 0
			}
			mock.open = func(got string) error {
				record("open ")
				if got != address {
					t.Errorf("url %q", got)
				}
				if tc == "browser error" {
					return fmt.Errorf("simulated failure")
				}
				return nil
			}
			err := runTray(address, ctx.Done(), func() { record("quit "); cancel() }, mock)
			if (err != nil) != (tc == "browser error" || tc == "no shell") {
				t.Fatalf("unexpected error: %v", err)
			}
			want := map[string]string{
				"open and close": "add v4 console open quit delete ",
				"no shell":       "add modify ",
				"browser error":  "add v4 console open delete ",
				"service stop":   "add v4 console delete ",
			}[tc]
			if got := sequence.String(); got != want {
				t.Fatalf("events %q, wanted %q", got, want)
			}
			if ctx.Err() == context.DeadlineExceeded {
				t.Fatal("tray loop did not exit")
			}
			if _, ok := trayWindows.Load(window); ok {
				t.Fatal("window not released")
			}
		})
	}
}
