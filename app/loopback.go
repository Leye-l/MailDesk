package main

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"strings"
)

const defaultBrowserPort = 23180

// Chrome/Edge reject some otherwise valid low TCP ports (e.g. 6697/10080).
// Windows can hand them out when its dynamic range was customized. Keep the
// browser workspace on a stable port above that blocklist and below the Windows
// dynamic range (49152-65535); SMTP's native sockets are unaffected.
func preferredBrowserPort() int {
	if raw := strings.TrimSpace(os.Getenv("MAILDESK_PORT")); raw != "" {
		if port, err := strconv.Atoi(raw); err == nil && port >= 20000 && port <= 65535 {
			return port
		}
	}
	return defaultBrowserPort
}

func browserListener() (net.Listener, error) {
	return browserListenerPrefer(net.Listen, preferredBrowserPort(), func() int { return 20000 + rand.IntN(45536) })
}

func browserListenerPrefer(listen func(string, string) (net.Listener, error), preferred int, next func() int) (net.Listener, error) {
	if preferred >= 20000 && preferred <= 65535 {
		if listener, err := listen("tcp4", fmt.Sprintf("127.0.0.1:%d", preferred)); err == nil {
			if local, ok := listener.Addr().(*net.TCPAddr); ok && local.Port == preferred && local.IP.Equal(net.ParseIP("127.0.0.1")) {
				return listener, nil
			}
			listener.Close()
		}
	}
	return browserListenerWith(listen, next)
}

func browserListenerWith(listen func(string, string) (net.Listener, error), next func() int) (net.Listener, error) {
	if listener, err := listen("tcp4", "127.0.0.1:0"); err == nil {
		if local, ok := listener.Addr().(*net.TCPAddr); ok && local.Port >= 20000 && local.Port <= 65535 && local.IP.Equal(net.ParseIP("127.0.0.1")) {
			return listener, nil
		}
		listener.Close()
	}
	for range 64 {
		port := next()
		if port < 20000 || port > 65535 {
			continue
		}
		listener, err := listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return listener, nil
		}
	}
	return nil, errors.New("未能创建本机浏览器工作区端口，请关闭重复实例后重试")
}
