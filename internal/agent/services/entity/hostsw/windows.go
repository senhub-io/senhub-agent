package hostsw

import (
	"time"
)

// uninstallEntry is one subkey of an Uninstall registry key.
type uninstallEntry struct {
	View             string // "HKLM64" or "HKLM32"
	Key              string // subkey name
	DisplayName      string
	DisplayVersion   string
	Publisher        string
	InstallDate      string // YYYYMMDD, "" when absent
	SystemComponent  uint64
	ParentKeyName    string
	WindowsInstaller uint64
}

// windowsPackages converts uninstall entries to packages.
func windowsPackages(entries []uninstallEntry) []pkg {
	var pkgs []pkg
	for _, e := range entries {
		if e.DisplayName == "" {
			continue
		}
		if e.SystemComponent == 1 {
			continue
		}
		if e.ParentKeyName != "" {
			continue
		}
		p := pkg{
			Type:    "exe",
			ID:      e.View + "\\" + e.Key,
			Name:    e.DisplayName,
			Version: e.DisplayVersion,
			Vendor:  e.Publisher,
			PURL:    "",
		}
		if e.WindowsInstaller == 1 {
			p.Type = "msi"
		}
		switch e.View {
		case "HKLM64":
			p.Arch = "x64"
		case "HKLM32":
			p.Arch = "x86"
		}
		if e.InstallDate != "" {
			if t, err := time.Parse("20060102", e.InstallDate); err == nil {
				p.InstallTime = t.UTC().Unix()
			}
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}
