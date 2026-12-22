package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser = 0x80000001
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1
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

	var dataLen uint32
	r1, _, _ = procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&dataLen)),
	)
	return r1 == 0 && dataLen > 0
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
