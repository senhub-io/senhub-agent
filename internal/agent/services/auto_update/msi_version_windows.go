//go:build windows

package auto_update

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modMsi                   = windows.NewLazySystemDLL("msi.dll")
	procMsiOpenDatabaseW     = modMsi.NewProc("MsiOpenDatabaseW")
	procMsiDatabaseOpenViewW = modMsi.NewProc("MsiDatabaseOpenViewW")
	procMsiViewExecute       = modMsi.NewProc("MsiViewExecute")
	procMsiViewFetch         = modMsi.NewProc("MsiViewFetch")
	procMsiRecordGetStringW  = modMsi.NewProc("MsiRecordGetStringW")
	procMsiViewClose         = modMsi.NewProc("MsiViewClose")
	procMsiCloseHandle       = modMsi.NewProc("MsiCloseHandle")
)

const (
	msiErrorNoMoreItems = 259
	msiErrorMoreData    = 234
)

func msiProductVersion(path string) (string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", fmt.Errorf("msiProductVersion: bad path: %w", err)
	}

	var hDb uintptr
	if ret, _, _ := procMsiOpenDatabaseW.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&hDb))); ret != 0 {
		return "", fmt.Errorf("MsiOpenDatabaseW failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hDb) }()

	query, err := windows.UTF16PtrFromString("SELECT `Value` FROM `Property` WHERE `Property`='ProductVersion'")
	if err != nil {
		return "", fmt.Errorf("msiProductVersion: bad query: %w", err)
	}

	var hView uintptr
	if ret, _, _ := procMsiDatabaseOpenViewW.Call(hDb, uintptr(unsafe.Pointer(query)), uintptr(unsafe.Pointer(&hView))); ret != 0 {
		return "", fmt.Errorf("MsiDatabaseOpenViewW failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hView) }()
	defer func() { _, _, _ = procMsiViewClose.Call(hView) }()

	if ret, _, _ := procMsiViewExecute.Call(hView, 0); ret != 0 {
		return "", fmt.Errorf("MsiViewExecute failed with code %d", ret)
	}

	var hRec uintptr
	if ret, _, _ := procMsiViewFetch.Call(hView, uintptr(unsafe.Pointer(&hRec))); ret != 0 {
		if ret == msiErrorNoMoreItems {
			return "", fmt.Errorf("MSI has no ProductVersion")
		}
		return "", fmt.Errorf("MsiViewFetch failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hRec) }()

	size := uint32(64)
	for {
		buf := make([]uint16, size)
		got := size
		ret, _, _ := procMsiRecordGetStringW.Call(hRec, 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&got)))
		if ret == 0 {
			return windows.UTF16ToString(buf[:got]), nil
		}
		if ret != msiErrorMoreData {
			return "", fmt.Errorf("MsiRecordGetStringW failed with code %d", ret)
		}
		if got == 0 || got > 4096 {
			return "", fmt.Errorf("MsiRecordGetStringW returned implausible size %d", got)
		}
		size = got + 1
	}
}
