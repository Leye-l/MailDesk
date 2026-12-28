package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
	"github.com/pkg/browser"
)

const mailDeskVersion = "3.43.0"

// A second launch reopens the existing local workspace, never another
// independent sending process. Port data is trusted only while the data
// directory's process lock is held and the service identifies itself.
func existingURL(f *os.File) (string, error) {
	client := http.Client{Timeout: 350 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for range 40 {
		var buf [16]byte
		n, _ := f.ReadAt(buf[:], 0)
		port, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
		if err == nil && port >= 1024 && port < 65536 {
			u := fmt.Sprintf("http://127.0.0.1:%d/", port)
			if r, err := client.Get(u + "health"); err == nil {
				data, _ := io.ReadAll(io.LimitReader(r.Body, 40))
				r.Body.Close()
				if r.StatusCode == 200 && string(data) == "MailDesk/3" {
					return u, nil
				}
			}
		}
		time.Sleep(125 * time.Millisecond)
	}
	return "", errors.New("另一个 MailDesk 正在启动或退出，请稍后重试")
}

func serve() error {
	dir := os.Getenv("MAILDESK_HOME")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(base, "MailDesk")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	quiet := os.Getenv("MAILDESK_NO_BROWSER") == "1"
	lock, err := os.OpenFile(filepath.Join(dir, "instance-v3.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	unlock, primary, err := instanceLock(lock)
	if err != nil {
		return err
	}
	if !primary {
		url, err := existingURL(lock)
		if err != nil {
			return err
		}
		fmt.Println(url)
		if !quiet {
			return browser.OpenURL(url)
		}
		return nil
	}
	defer unlock()
	if err = lock.Truncate(0); err != nil {
		return err
	}
	defer lock.Truncate(0)
	db, err := workingStore(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = recoverTasks(db); err != nil {
		return err
	}
	if err = seedNewGroupNoticeTemplate(db); err != nil {
		return err
	}
	l, err := browserListener()
	if err != nil {
		return err
	}
	defer l.Close()
	host := l.Addr().String()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	httpPool := sharedHTTPTransport()
	defer httpPool.CloseIdleConnections()
	d := desk{
		db:                db,
		auth:              loginAt,
		dir:               dir,
		shutdown:          cancel,
		stopping:          ctx,
		transport:         httpPool,
		identityTransport: httpPool,
		listenHost:        host,
	}
	defer func() {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = d.stopQQRosterAndWait(ctx)
	}()
	d.sessionLogin = func(ctx context.Context, app, tenant, sender string, cache []byte, force bool) (public.AuthResult, []byte, error) {
		return sdkSessionIdentity(ctx, app, tenant, sender, cache, force)
	}
	renewalDone := make(chan struct{})
	go func() { defer close(renewalDone); d.runAuthorizationLifecycle(ctx) }()
	defer func() { cancel(); <-renewalDone }()
	server := http.Server{Handler: d.router(host), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 300 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 32768}
	url := "http://" + host + "/"
	_, err = lock.WriteAt([]byte(strconv.Itoa(l.Addr().(*net.TCPAddr).Port)), 0)
	if err != nil {
		return err
	}
	fmt.Println(url)
	fmt.Println("MailDesk " + mailDeskVersion + " · 可从应用设置、系统托盘或 Ctrl+C 退出")
	serveResult := make(chan error, 1)
	go func() { serveResult <- server.Serve(l) }()
	trayDone := make(chan struct{})
	trayEnd := make(chan error, 1)
	if !quiet {
		go func() { trayEnd <- desktop(url, trayDone, cancel) }()
		go func() {
			if err := browser.OpenURL(url); err != nil {
				fmt.Fprintln(os.Stderr, "请打开本地地址：", url)
			}
		}()
	} else {
		trayEnd <- nil
	}
	select {
	case <-ctx.Done():
	case err = <-serveResult:
		cancel()
	case trayErr := <-trayEnd:
		if trayErr != nil {
			fmt.Fprintln(os.Stderr, "托盘未启动：", trayErr)
		}
		trayEnd = nil
		select {
		case <-ctx.Done():
		case err = <-serveResult:
			cancel()
		}
	}
	// Clear pending login and let already confirmed submissions reach a final log.
	drain, stop := context.WithTimeout(context.Background(), 33*time.Second)
	defer stop()
	if rosterErr := d.stopQQRosterAndWait(drain); rosterErr != nil {
		fmt.Fprintln(os.Stderr, "QQ群读取退出核对：", rosterErr)
	}
	if inboxErr := d.stopInboxSync(drain); inboxErr != nil {
		fmt.Fprintln(os.Stderr, "收信箱同步退出核对：", inboxErr)
	}
	if recoverErr := d.stopAuthRecovery(drain); recoverErr != nil {
		fmt.Fprintln(os.Stderr, "授权恢复退出核对：", recoverErr)
	}
	if taskErr := d.stopTasks(drain); taskErr != nil {
		fmt.Fprintln(os.Stderr, "任务退出核对：", taskErr)
	}
	drainErr := server.Shutdown(drain)
	if drainErr != nil {
		server.Close()
	}
	close(trayDone)
	if trayEnd != nil {
		select {
		case <-trayEnd:
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return drainErr
}
