package hostsw

import (
	"testing"
	"time"
)

func TestWindowsPackages(t *testing.T) {
	base := uninstallEntry{
		View: "HKLM64",
		Key:  "Demo Tools",
	}
	entries := []uninstallEntry{
		// No DisplayName: ignored.
		{View: "HKLM64", Key: "NoName", Publisher: "Example Vendor"},
		// SystemComponent == 1: ignored.
		func() uninstallEntry {
			e := base
			e.Key = "Hidden"
			e.DisplayName = "Hidden Component"
			e.SystemComponent = 1
			return e
		}(),
		// ParentKeyName set: ignored.
		func() uninstallEntry {
			e := base
			e.Key = "Update"
			e.DisplayName = "Demo Tools Update"
			e.ParentKeyName = "Demo Tools"
			return e
		}(),
		// MSI entry with install date.
		func() uninstallEntry {
			e := base
			e.DisplayName = "Demo Suite"
			e.DisplayVersion = "3.1.4"
			e.Publisher = "Example Vendor"
			e.InstallDate = "20260115"
			e.WindowsInstaller = 1
			return e
		}(),
		// Same subkey name in the 32-bit view: distinct ID.
		func() uninstallEntry {
			e := base
			e.View = "HKLM32"
			e.DisplayName = "Demo Tools"
			e.DisplayVersion = "1.0"
			e.Publisher = "Example Vendor"
			return e
		}(),
	}

	pkgs := windowsPackages(entries)
	if len(pkgs) != 2 {
		t.Fatalf("got %d packages, want 2", len(pkgs))
	}

	msi := pkgs[0]
	if msi.Type != "msi" || msi.ID != `HKLM64\Demo Tools` || msi.Name != "Demo Suite" ||
		msi.Version != "3.1.4" || msi.Vendor != "Example Vendor" || msi.Arch != "x64" {
		t.Fatalf("unexpected package: %+v", msi)
	}
	want := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC).Unix()
	if msi.InstallTime != want {
		t.Fatalf("got install time %d, want %d", msi.InstallTime, want)
	}

	exe := pkgs[1]
	if exe.Type != "exe" || exe.ID != `HKLM32\Demo Tools` || exe.Arch != "x86" {
		t.Fatalf("unexpected package: %+v", exe)
	}
	if exe.InstallTime != 0 {
		t.Fatalf("unexpected install time: %d", exe.InstallTime)
	}
}
