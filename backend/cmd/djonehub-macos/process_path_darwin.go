package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func darwinProcessPath(pid int) (string, error) {
	const (
		procPIDPathInfo     = 0xb
		procPIDPathInfoSize = 4096
		procCallNumberPID   = 0x2
	)
	buffer := make([]byte, procPIDPathInfoSize)
	_, _, errno := syscall.Syscall6(
		syscall.SYS_PROC_INFO,
		procCallNumberPID,
		uintptr(pid),
		procPIDPathInfo,
		0,
		uintptr(unsafe.Pointer(&buffer[0])),
		procPIDPathInfoSize,
	)
	if errno != 0 {
		return "", errno
	}
	if end := bytes.IndexByte(buffer, 0); end >= 0 {
		buffer = buffer[:end]
	}
	path := strings.TrimSpace(string(buffer))
	if !filepath.IsAbs(path) {
		return "", errors.New("进程路径不可用")
	}
	return filepath.Clean(path), nil
}
