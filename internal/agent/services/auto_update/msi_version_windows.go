//go:build windows

package auto_update

import (
	"errors"
	"fmt"
	"os"
	"strings"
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
	procMsiRecordReadStream  = modMsi.NewProc("MsiRecordReadStream")
	procMsiViewClose         = modMsi.NewProc("MsiViewClose")
	procMsiCloseHandle       = modMsi.NewProc("MsiCloseHandle")
)

const (
	msiErrorNoMoreItems = 259
	msiErrorMoreData    = 234
)

var errMsiNoRow = errors.New("the MSI query returned no row")

func msiFirstRow(path, query string, read func(record uintptr) error) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("bad MSI path: %w", err)
	}

	var hDb uintptr
	if ret, _, _ := procMsiOpenDatabaseW.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&hDb))); ret != 0 {
		return fmt.Errorf("MsiOpenDatabaseW failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hDb) }()

	q, err := windows.UTF16PtrFromString(query)
	if err != nil {
		return fmt.Errorf("bad MSI query: %w", err)
	}

	var hView uintptr
	if ret, _, _ := procMsiDatabaseOpenViewW.Call(hDb, uintptr(unsafe.Pointer(q)), uintptr(unsafe.Pointer(&hView))); ret != 0 {
		return fmt.Errorf("MsiDatabaseOpenViewW failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hView) }()
	defer func() { _, _, _ = procMsiViewClose.Call(hView) }()

	if ret, _, _ := procMsiViewExecute.Call(hView, 0); ret != 0 {
		return fmt.Errorf("MsiViewExecute failed with code %d", ret)
	}

	var hRec uintptr
	if ret, _, _ := procMsiViewFetch.Call(hView, uintptr(unsafe.Pointer(&hRec))); ret != 0 {
		if ret == msiErrorNoMoreItems {
			return errMsiNoRow
		}
		return fmt.Errorf("MsiViewFetch failed with code %d", ret)
	}
	defer func() { _, _, _ = procMsiCloseHandle.Call(hRec) }()

	return read(hRec)
}

func msiRecordString(record uintptr, field uint32) (string, error) {
	size := uint32(64)
	for {
		buf := make([]uint16, size)
		got := size
		ret, _, _ := procMsiRecordGetStringW.Call(record, uintptr(field), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&got)))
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

func msiFirstString(path, query string) (string, error) {
	var value string
	err := msiFirstRow(path, query, func(record uintptr) error {
		var err error
		value, err = msiRecordString(record, 1)
		return err
	})
	if err != nil {
		return "", err
	}
	return value, nil
}

func msiProductVersion(path string) (string, error) {
	version, err := msiFirstString(path, "SELECT `Value` FROM `Property` WHERE `Property`='ProductVersion'")
	if errors.Is(err, errMsiNoRow) {
		return "", errors.New("MSI has no ProductVersion")
	}
	if err != nil {
		return "", err
	}
	return version, nil
}

func msiSaveStream(path, name, dest string) (err error) {
	if strings.Contains(name, "'") {
		return fmt.Errorf("msiSaveStream: stream name %q contains a single quote", name)
	}

	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 - dest is in the private staging directory
	if err != nil {
		return fmt.Errorf("create MSI stream destination: %w", err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close MSI stream destination: %w", closeErr)
		}
	}()

	query := fmt.Sprintf("SELECT `Data` FROM `_Streams` WHERE `Name`='%s'", name)
	err = msiFirstRow(path, query, func(record uintptr) error {
		buf := make([]byte, 1<<20)
		for {
			size := uint32(len(buf)) // #nosec G115 - 1 MiB, set above
			ret, _, _ := procMsiRecordReadStream.Call(record, 1, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
			if ret != 0 && ret != msiErrorMoreData {
				return fmt.Errorf("MsiRecordReadStream failed with code %d", ret)
			}
			if size == 0 {
				return nil
			}
			if size > uint32(len(buf)) { // #nosec G115 - 1 MiB, set above
				return fmt.Errorf("MsiRecordReadStream returned implausible size %d", size)
			}
			if _, err := f.Write(buf[:size]); err != nil {
				return fmt.Errorf("write MSI stream: %w", err)
			}
		}
	})
	if err != nil {
		return fmt.Errorf("save MSI stream %q: %w", name, err)
	}
	return nil
}
