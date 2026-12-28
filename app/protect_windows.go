package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

// winProtect always uses the interactive user's profile, never LOCAL_MACHINE.
// Entropy is a public context binding, not another password or a stored secret.
func winProtect(data []byte, context string, decrypt bool) ([]byte, error) {
	if len(data) == 0 || len(data) > 256<<10 || context == "" {
		return nil, errors.New("本地正文保护数据无效")
	}
	entropy := []byte(context)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	scope := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(&in, nil, &scope, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(&in, nil, &scope, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		if decrypt {
			return nil, errors.New("无法解密本地数据，请使用创建数据库的 Windows 用户和原始配置文件")
		}
		return nil, errors.New("Windows DPAPI 加密失败，请检查当前用户配置文件")
	}
	if out.Data == nil {
		return nil, errors.New("Windows DPAPI 未返回数据")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if out.Size == 0 || out.Size > 256<<10 {
		return nil, errors.New("Windows DPAPI 返回的长度无效")
	}
	// The system owns this allocation until LocalFree; wipe plaintext first.
	buf := unsafe.Slice(out.Data, int(out.Size))
	defer clear(buf)
	return append([]byte(nil), buf...), nil
}
