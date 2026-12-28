package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func instanceLock(f *os.File) (func(), bool, error) {
	handle := windows.Handle(f.Fd())
	loc := &windows.Overlapped{Offset: 4096}
	err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, loc)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return func() { _ = windows.UnlockFileEx(handle, 0, 1, 0, loc) }, true, nil
}
