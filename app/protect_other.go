//go:build !windows

package main

import "errors"

func winProtect([]byte, string, bool) ([]byte, error) {
	return nil, errors.New("MailDesk 本地数据库需要 Windows 当前用户的 DPAPI；不支持明文回退")
}
