//go:build windows

package hostsw

import (
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// uninstallRoot is the Uninstall key under LOCAL_MACHINE.
const uninstallRoot = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`

// readUninstallEntries reads the Uninstall key in both registry views. The
// read succeeds only if both views were opened and enumerated.
func readUninstallEntries() ([]uninstallEntry, error) {
	views := []struct {
		view uint32
		name string
	}{
		{registry.WOW64_64KEY, "HKLM64"},
		{registry.WOW64_32KEY, "HKLM32"},
	}
	var entries []uninstallEntry
	for _, v := range views {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallRoot,
			registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE|v.view)
		if err != nil {
			return nil, fmt.Errorf("opening uninstall key (%s): %w", v.name, err)
		}
		subKeys, err := k.ReadSubKeyNames(-1)
		if err != nil {
			k.Close()
			return nil, fmt.Errorf("enumerating uninstall key (%s): %w", v.name, err)
		}
		for _, name := range subKeys {
			sk, err := registry.OpenKey(registry.LOCAL_MACHINE,
				uninstallRoot+"\\"+name, registry.QUERY_VALUE|v.view)
			if err != nil {
				// A subkey that does not open is ignored.
				continue
			}
			entries = append(entries, readUninstallEntry(v.name, name, sk))
			sk.Close()
		}
		k.Close()
	}
	return entries, nil
}

// readUninstallEntry reads the values of one Uninstall subkey. A missing
// value yields the zero value and is not an error.
func readUninstallEntry(view, name string, k registry.Key) uninstallEntry {
	e := uninstallEntry{
		View:             view,
		Key:              name,
		DisplayName:      readStringValue(k, "DisplayName"),
		DisplayVersion:   readStringValue(k, "DisplayVersion"),
		Publisher:        readStringValue(k, "Publisher"),
		InstallDate:      readStringValue(k, "InstallDate"),
		SystemComponent:  readUint64Value(k, "SystemComponent"),
		ParentKeyName:    readStringValue(k, "ParentKeyName"),
		WindowsInstaller: readUint64Value(k, "WindowsInstaller"),
	}
	return e
}

// readStringValue reads a string value, "" when absent.
func readStringValue(k registry.Key, name string) string {
	s, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return s
}

// readUint64Value reads an integer value, 0 when absent.
func readUint64Value(k registry.Key, name string) uint64 {
	if v, _, err := k.GetIntegerValue(name); err == nil {
		return v
	}
	// Some installers write these flags as a string ("1").
	if sv, _, err := k.GetStringValue(name); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(sv), 10, 64); err == nil {
			return v
		}
	}
	return 0
}
