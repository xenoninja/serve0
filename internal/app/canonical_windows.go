//go:build windows

package app

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	windowsFileNameNormalized = 0x0
	windowsVolumeNameNone     = 0x4
)

var procGetFinalPathNameByHandleW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFinalPathNameByHandleW")

func verifySymlinkComponent(current *os.Root, part string, expected os.FileInfo) error {
	dir, err := current.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	return validateWindowsDirEntry(part, expected, entries, os.SameFile)
}

func verifyOpenedDir(next *os.Root, expected os.FileInfo) error {
	dir, err := next.Open(".")
	if err != nil {
		return fmt.Errorf("preview directory changed while opening page")
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !os.SameFile(expected, opened) {
		return fmt.Errorf("preview directory changed while opening page")
	}
	return verifyOpenedHandleName(dir)
}

func verifyOpenedFile(f *os.File, expected os.FileInfo) error {
	opened, err := f.Stat()
	if err != nil || !os.SameFile(expected, opened) {
		return fmt.Errorf("preview page changed while opening")
	}
	return verifyOpenedHandleName(f)
}

func verifyOpenedHandleName(f *os.File) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var finalPath string
	var queryErr error
	if err := raw.Control(func(fd uintptr) {
		finalPath, queryErr = finalPathByHandle(syscall.Handle(fd))
	}); err != nil {
		return err
	}
	if queryErr != nil {
		return queryErr
	}
	return validateWindowsFinalPath(finalPath)
}

func finalPathByHandle(h syscall.Handle) (string, error) {
	if err := procGetFinalPathNameByHandleW.Find(); err != nil {
		return "", err
	}
	return readWindowsFinalPath(func(buf []uint16) (uint32, error) {
		r0, _, e1 := procGetFinalPathNameByHandleW.Call(
			uintptr(h),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(windowsFileNameNormalized|windowsVolumeNameNone),
		)
		n := uint32(r0)
		if n == 0 {
			if errno, ok := e1.(syscall.Errno); ok && errno != 0 {
				return 0, errno
			}
			return 0, syscall.EINVAL
		}
		return n, nil
	})
}
