//go:build linux

package auto_update

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateUnitDropInAcceptsBuiltIn(t *testing.T) {
	if err := ValidateUnitDropIn([]byte(UnitDropIn())); err != nil {
		t.Fatalf("built-in drop-in rejected: %v", err)
	}
}

func TestValidateUnitDropInRefusals(t *testing.T) {
	cases := map[string]string{
		"exec directive":    "[Service]\nExecStartPre=/bin/true\n",
		"forbidden cap":     "[Service]\nAmbientCapabilities=CAP_SYS_ADMIN\n",
		"empty value":       "[Service]\nAmbientCapabilities=\n",
		"directive first":   "AmbientCapabilities=CAP_NET_RAW\n[Service]\n",
		"two sections":      "[Service]\n[Service]\nAmbientCapabilities=CAP_NET_RAW\n",
		"line continuation": "[Service]\nAmbientCapabilities=CAP_NET_RAW \\\n# ExecStartPre=/bin/sh\n",
		"no section":        "AmbientCapabilities=CAP_NET_RAW\n",
		"over size limit":   "[Service]\n#" + strings.Repeat("x", 4100) + "\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if err := ValidateUnitDropIn([]byte(content)); err == nil {
				t.Fatalf("accepted %q", content)
			}
		})
	}
}

func TestSyncUnitDropIn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	previous, hadPrevious, changed, err := syncUnitDropIn(dir, func() ([]byte, error) {
		return []byte(UnitDropIn()), nil
	})
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if !changed || hadPrevious || previous != nil {
		t.Fatalf("first sync: changed=%v hadPrevious=%v previous=%q", changed, hadPrevious, previous)
	}
	got, err := os.ReadFile(filepath.Join(dir, UnitDropInName))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != UnitDropIn() {
		t.Fatalf("content = %q", got)
	}

	previous, hadPrevious, changed, err = syncUnitDropIn(dir, func() ([]byte, error) {
		return []byte(UnitDropIn()), nil
	})
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if changed {
		t.Fatal("second sync reported a change")
	}
	if !hadPrevious || string(previous) != UnitDropIn() {
		t.Fatalf("second sync: hadPrevious=%v previous=%q", hadPrevious, previous)
	}

	newContent := "[Service]\nAmbientCapabilities=CAP_NET_BIND_SERVICE\n"
	previous, _, changed, err = syncUnitDropIn(dir, func() ([]byte, error) {
		return []byte(newContent), nil
	})
	if err != nil {
		t.Fatalf("third sync: %v", err)
	}
	if !changed || string(previous) != UnitDropIn() {
		t.Fatalf("third sync: changed=%v previous=%q", changed, previous)
	}
}

func TestSyncUnitDropInInvalidKeepsPrevious(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, UnitDropInName), []byte(UnitDropIn()), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	_, _, changed, err := syncUnitDropIn(dir, func() ([]byte, error) {
		return []byte("[Service]\nExecStartPre=/bin/sh\n"), nil
	})
	if err == nil {
		t.Fatal("invalid content accepted")
	}
	if changed {
		t.Fatal("invalid content reported a change")
	}
	got, readErr := os.ReadFile(filepath.Join(dir, UnitDropInName))
	if readErr != nil {
		t.Fatalf("read: %v", readErr)
	}
	if string(got) != UnitDropIn() {
		t.Fatalf("previous file was modified: %q", got)
	}
}

func TestSyncUnitDropInProduceError(t *testing.T) {
	dir := t.TempDir()
	_, _, _, err := syncUnitDropIn(dir, func() ([]byte, error) {
		return nil, errors.New("boom")
	})
	if err == nil {
		t.Fatal("produce error swallowed")
	}
}

func TestRestoreUnitDropIn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, UnitDropInName)

	if err := os.WriteFile(path, []byte(UnitDropIn()), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := restoreUnitDropIn(dir, nil, false); err != nil {
		t.Fatalf("restore to absent: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still present: %v", err)
	}
	if err := restoreUnitDropIn(dir, nil, false); err != nil {
		t.Fatalf("restore to absent again: %v", err)
	}

	old := "[Service]\nAmbientCapabilities=CAP_NET_BIND_SERVICE\n"
	if err := os.WriteFile(path, []byte(UnitDropIn()), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := restoreUnitDropIn(dir, []byte(old), true); err != nil {
		t.Fatalf("restore previous: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != old {
		t.Fatalf("content = %q, want %q", got, old)
	}
}
