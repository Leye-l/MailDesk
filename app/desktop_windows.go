//go:build windows

package main

// Desktop integration is independent of the HTTP listener. If Explorer isn't
// available the application still works from its original console.
import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"github.com/pkg/browser"
	"golang.org/x/sys/windows"
)

const (
	trayEvent      = 0x8001 // WM_APP + 1
	trayStop       = 0x8002
	trayOpen       = 1
	trayQuit       = 2
	trayAdd        = 0
	trayModify     = 1
	trayDelete     = 2
	traySetVersion = 4
)

var (
	trayUser     = windows.NewLazySystemDLL("user32.dll")
	trayKernel   = windows.NewLazySystemDLL("kernel32.dll")
	trayNotify   = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	trayDef      = trayUser.NewProc("DefWindowProcW")
	trayPost     = trayUser.NewProc("PostMessageW")
	trayNext     = trayUser.NewProc("GetMessageW")
	trayDispatch = trayUser.NewProc("DispatchMessageW")
	trayCallback = windows.NewCallback(trayWindowProc)
	trayWindows  sync.Map // HWND -> *trayWindow. All Win32 calls run on the window thread.
)

// WNDCLASSW, MSG and NOTIFYICONDATAW. Keep native alignment on both x86 and x64.
type trayClass struct {
	style                              uint32
	proc                               uintptr
	classBytes, windowBytes            int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}
type trayPoint struct{ x, y int32 }
type trayMessage struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	point          trayPoint
	private        uint32
}
type trayIcon struct {
	size               uint32
	window             uintptr
	id, flags, message uint32
	icon               uintptr
	tip                [128]uint16
	state, mask        uint32
	info               [256]uint16
	version            uint32
	title              [64]uint16
	infoFlags          uint32
	guid               windows.GUID
	balloon            uintptr
}
type trayWindow struct {
	icon            trayIcon
	menu, restarted uintptr
	modern          bool
	err             error
	open, quit      func()
	shellNotify     func(uintptr, *trayIcon) bool
}

// Keep the desktop-facing effects separate so tests can run a real message
// loop without ever adding an icon or launching a browser.
type trayPlatform struct {
	notify      func(uintptr, *trayIcon) bool
	hideConsole func() uintptr
	open        func(string) error
}

// GetConsoleProcessList normally contains both the calling shell and MailDesk.
// Hide only an interactive, exclusive launch console, never a shared shell,
// pseudoconsole or an explicit CLI invocation.
func exclusiveConsole(args int, n uintptr, pid, self uint32) bool {
	return args == 1 && n == 1 && pid == self
}

func hideLaunchConsole() uintptr {
	var ids [2]uint32
	n, _, _ := trayKernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	if !exclusiveConsole(len(os.Args), n, ids[0], windows.GetCurrentProcessId()) {
		return 0
	}
	h, _, _ := trayKernel.NewProc("GetConsoleWindow").Call()
	if h == 0 {
		return 0
	}
	visible, _, _ := trayUser.NewProc("IsWindowVisible").Call(h)
	if visible == 0 {
		return 0
	}
	trayUser.NewProc("ShowWindow").Call(h, windows.SW_HIDE)
	return h
}

func notifyShell(op uintptr, icon *trayIcon) bool {
	ok, _, _ := trayNotify.Call(op, uintptr(unsafe.Pointer(icon)))
	return ok != 0
}

func (t *trayWindow) install() bool {
	if !t.shellNotify(trayAdd, &t.icon) && !t.shellNotify(trayModify, &t.icon) {
		return false
	}
	// Version 4 receives keyboard selection and a context-menu message.
	t.icon.version = 4
	t.modern = t.shellNotify(traySetVersion, &t.icon)
	return true
}

func trayMenu() (uintptr, error) {
	m, _, err := trayUser.NewProc("CreatePopupMenu").Call()
	if m == 0 {
		return 0, fmt.Errorf("创建托盘菜单: %w", err)
	}
	appendItem := trayUser.NewProc("AppendMenuW")
	for _, item := range []struct {
		id    uintptr
		label string
	}{
		{trayOpen, "打开 MailDesk (&O)"}, {trayQuit, "退出 MailDesk (&Q)"},
	} {
		label, _ := windows.UTF16PtrFromString(item.label)
		if ok, _, err := appendItem.Call(m, 0, item.id, uintptr(unsafe.Pointer(label))); ok == 0 {
			trayUser.NewProc("DestroyMenu").Call(m)
			return 0, fmt.Errorf("初始化托盘菜单: %w", err)
		}
	}
	return m, nil
}

func (t *trayWindow) popup() uintptr {
	var p trayPoint
	if ok, _, _ := trayUser.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return 0
	}
	h := t.icon.window
	trayUser.NewProc("SetForegroundWindow").Call(h)
	// TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON.
	id, _, _ := trayUser.NewProc("TrackPopupMenu").Call(t.menu, 0x182, uintptr(p.x), uintptr(p.y), 0, h, 0)
	trayPost.Call(h, 0, 0, 0) // Finish foreground menu tracking before the next click.
	return id
}

func (t *trayWindow) selectEvent(event uint16, popup func() uintptr) {
	var id uintptr
	switch {
	case event == 0x0203 || event == 0x0401: // WM_LBUTTONDBLCLK, NIN_KEYSELECT
		id = trayOpen
	case t.modern && event == 0x007b, !t.modern && event == 0x0205: // WM_CONTEXTMENU, WM_RBUTTONUP
		id = popup()
	}
	if id == trayOpen {
		t.open()
	} else if id == trayQuit {
		t.quit()
	}
}

func trayWindowProc(h, msg, w, l uintptr) uintptr {
	if state, ok := trayWindows.Load(h); ok {
		t := state.(*trayWindow)
		switch uint32(msg) {
		case trayEvent:
			t.selectEvent(uint16(l), t.popup)
			return 0
		case uint32(t.restarted):
			// Explorer can restart while MailDesk is running.
			if !t.install() {
				t.err = errors.New("无法恢复 MailDesk 托盘图标，请使用控制台")
				trayPost.Call(h, trayStop, 0, 0)
			}
			return 0
		case 0x0010: // WM_CLOSE
			t.quit()
			return 0
		case trayStop:
			trayUser.NewProc("EndMenu").Call()
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		}
	}
	r, _, _ := trayDef.Call(h, msg, w, l)
	return r
}

// desktop belongs in its own goroutine. Closing done removes the tray icon;
// requestQuit should signal normal server cancellation without blocking.
func desktop(address string, done <-chan struct{}, requestQuit func()) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil {
		return errors.New("托盘仅支持本机 MailDesk 地址")
	}
	if os.Getenv("MAILDESK_NO_BROWSER") == "1" {
		return nil
	}
	select {
	case <-done:
		return nil
	default:
	}
	return runTray(address, done, requestQuit, trayPlatform{notifyShell, hideLaunchConsole, browser.OpenURL})
}

func runTray(address string, done <-chan struct{}, requestQuit func(), platform trayPlatform) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &instance); err != nil {
		return err
	}
	restartName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	restart, _, err := trayUser.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(restartName)))
	if restart == 0 {
		return fmt.Errorf("注册托盘通知: %w", err)
	}
	name, _ := windows.UTF16PtrFromString("MailDesk.Tray.V3")
	wc := trayClass{proc: trayCallback, instance: uintptr(instance), name: name}
	if atom, _, err := trayUser.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("注册托盘窗口: %w", err)
	}
	defer trayUser.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), wc.instance)
	// This invisible top-level window receives TaskbarCreated broadcasts.
	h, _, err := trayUser.NewProc("CreateWindowExW").Call(0x80, uintptr(unsafe.Pointer(name)), 0, 0x80000000, 0, 0, 0, 0, 0, 0, wc.instance, 0)
	if h == 0 {
		return fmt.Errorf("创建托盘窗口: %w", err)
	}
	defer trayUser.NewProc("DestroyWindow").Call(h)
	menu, err := trayMenu()
	if err != nil {
		return err
	}
	defer trayUser.NewProc("DestroyMenu").Call(menu)
	width, _, _ := trayUser.NewProc("GetSystemMetrics").Call(49)                               // SM_CXSMICON
	icon, _, _ := trayUser.NewProc("LoadImageW").Call(wc.instance, 1, 1, width, width, 0x8000) // IMAGE_ICON | LR_SHARED
	if icon == 0 {
		icon, _, _ = trayUser.NewProc("LoadIconW").Call(0, 32512)
	}
	if icon == 0 {
		return errors.New("加载 MailDesk 图标失败")
	}
	once := sync.OnceFunc(requestQuit)
	t := &trayWindow{
		icon: trayIcon{window: h, id: 1, message: trayEvent, icon: icon, flags: 0x87}, // MESSAGE | ICON | TIP | SHOWTIP
		menu: menu, restarted: restart, quit: once, shellNotify: platform.notify,
	}
	t.open = func() {
		if err := platform.open(address); err != nil {
			t.err = fmt.Errorf("打开浏览器失败，请在浏览器中访问 %s: %w", address, err)
			trayPost.Call(h, trayStop, 0, 0)
		}
	}
	t.icon.size = uint32(unsafe.Sizeof(t.icon))
	tip, _ := windows.UTF16FromString("MailDesk · 双击打开，右键显示菜单")
	copy(t.icon.tip[:], tip)
	trayWindows.Store(h, t)
	defer trayWindows.Delete(h)
	if !t.install() {
		return errors.New("系统托盘不可用，请保留控制台窗口")
	}
	defer t.shellNotify(trayDelete, &t.icon)
	console := platform.hideConsole()
	defer func() {
		if console != 0 && t.err != nil {
			trayUser.NewProc("ShowWindow").Call(console, windows.SW_SHOWNOACTIVATE)
		}
	}()

	stop, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-done:
			trayPost.Call(h, trayStop, 0, 0)
		case <-stop:
		}
	}()
	defer func() { close(stop); <-finished }()
	var m trayMessage
	for {
		r, _, err := trayNext.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1:
			t.err = fmt.Errorf("托盘消息循环: %w", err)
			return t.err
		case 0:
			return t.err
		}
		trayDispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}
