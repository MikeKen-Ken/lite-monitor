package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1
	regExpandSZ     = 2
	runKeyPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName    = "LiteMonitor"
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = modAdvapi32.NewProc("RegDeleteValueW")
)

func parseAutoStartExePath(regVal string) string {
	s := strings.TrimSpace(regVal)
	if s == "" {
		return ""
	}
	if s[0] == '"' {
		end := strings.IndexByte(s[1:], '"')
		if end >= 0 {
			return strings.TrimSpace(s[1 : 1+end])
		}
		return strings.TrimSpace(s[1:])
	}
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func autoStartValueMatchesExe(regVal, curExe string) bool {
	regExe := parseAutoStartExePath(regVal)
	curExe = strings.TrimSpace(curExe)
	if regExe == "" || curExe == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(regExe), filepath.Clean(curExe))
}

func IsAutoStartEnabled() bool {
	keyPtr, err := syscall.UTF16PtrFromString(runKeyPath)
	if err != nil {
		return false
	}
	namePtr, err := syscall.UTF16PtrFromString(runValueName)
	if err != nil {
		return false
	}
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(keyPtr)),
		0,
		keyQueryValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r1 != 0 {
		return false
	}
	defer procRegCloseKey.Call(hKey)

	var dataType uint32
	var dataLen uint32
	r1, _, _ = procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&dataType)),
		0,
		uintptr(unsafe.Pointer(&dataLen)),
	)
	if r1 != 0 || dataLen < 2 || (dataType != regSZ && dataType != regExpandSZ) {
		return false
	}

	buf := make([]uint16, (dataLen+1)/2+1)
	readLen := uint32(len(buf) * 2)
	r1, _, _ = procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&dataType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&readLen)),
	)
	if r1 != 0 || readLen < 2 {
		return false
	}
	regVal := syscall.UTF16ToString(buf[:readLen/2])
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return autoStartValueMatchesExe(regVal, exe)
}

func SetAutoStart(enabled bool) error {
	keyPtr, err := syscall.UTF16PtrFromString(runKeyPath)
	if err != nil {
		return err
	}
	namePtr, err := syscall.UTF16PtrFromString(runValueName)
	if err != nil {
		return err
	}
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(keyPtr)),
		0,
		keySetValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r1 != 0 {
		return fmt.Errorf("RegOpenKeyExW failed: %d", r1)
	}
	defer procRegCloseKey.Call(hKey)

	if !enabled {
		r1, _, _ = procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(namePtr)))
		if r1 != 0 && r1 != 2 { // ERROR_FILE_NOT_FOUND
			return fmt.Errorf("RegDeleteValueW failed: %d", r1)
		}
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	val, err := syscall.UTF16FromString(`"` + exe + `"`)
	if err != nil {
		return err
	}
	r1, _, _ = procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&val[0])),
		uintptr(len(val)*2),
	)
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW failed: %d", r1)
	}
	return nil
}
