//go:build windows

package main

import (
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL         = windows.NewLazySystemDLL("kernel32.dll")
	multiByteToWideChar = kernel32DLL.NewProc("MultiByteToWideChar")
)

func decodeCharsetBytes(charset string, data []byte) (string, bool) {
	if len(data) == 0 {
		return "", true
	}
	var cp uint32
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "gbk", "gb2312", "gb_2312", "gb_2312-80", "csgb2312", "cp936", "ms936", "x-gbk":
		cp = 936
	case "gb18030":
		cp = 54936
	case "big5", "big5-hkscs", "cp950":
		cp = 950
	case "windows-1252", "cp1252":
		cp = 1252
	case "shift_jis", "shift-jis", "sjis", "cp932":
		cp = 932
	case "euc-kr", "ks_c_5601-1987", "cp949":
		cp = 949
	default:
		return "", false
	}
	n, _, _ := multiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		0,
		0,
	)
	if n == 0 || n > 4<<20 {
		return "", false
	}
	buf := make([]uint16, n)
	r, _, _ := multiByteToWideChar.Call(
		uintptr(cp),
		0,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&buf[0])),
		n,
	)
	if r == 0 {
		return "", false
	}
	return string(utf16.Decode(buf[:r])), true
}
