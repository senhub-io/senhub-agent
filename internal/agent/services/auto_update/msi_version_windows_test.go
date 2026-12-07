//go:build windows

package auto_update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMsiProductVersionMissingFile(t *testing.T) {
	if _, err := msiProductVersion(filepath.Join(t.TempDir(), "missing.msi")); err == nil {
		t.Fatal("msiProductVersion on missing file returned no error")
	}
}

func TestMsiProductVersionNonMSI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notanmsi.msi")
	if err := os.WriteFile(path, make([]byte, 2048), 0o600); err != nil {
		t.Fatalf("writing fake MSI: %v", err)
	}
	if _, err := msiProductVersion(path); err == nil {
		t.Fatal("msiProductVersion on non-MSI file returned no error")
	}
}
