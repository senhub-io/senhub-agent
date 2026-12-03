package entity

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newPermTestHold(t *testing.T) (*monitorsHold, *[]error) {
	t.Helper()
	dir := t.TempDir()
	EnableRekeyMarkers(filepath.Join(dir, "state"), nil)
	t.Cleanup(func() { EnableRekeyMarkers("", nil) })
	got := &[]error{}
	h := &monitorsHold{dir: RekeyMarkerDir(), records: map[string]*holdRecord{}, warn: func(err error) { *got = append(*got, err) }}
	h.records["k"] = &holdRecord{
		rel:       Relation{FromType: "a", FromID: map[string]any{"x": "1"}, ToType: "b", ToID: map[string]any{"y": "2"}},
		lastOK:    time.Unix(1780272000, 0).UTC(),
		announced: time.Minute,
	}
	h.dirty = true
	return h, got
}

func TestMonitorsHoldSave_FileIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, got := newPermTestHold(t)
	h.saveNow()
	path := filepath.Join(h.dir, monitorsHoldFileName)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat monitors hold file: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("monitors hold file perm = %o, want 0600", perm)
	}
	if len(*got) != 0 {
		t.Fatalf("unexpected warnings: %v", *got)
	}
}

func TestMonitorsHoldSave_CreatedDirIsNotWorldReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, _ := newPermTestHold(t)
	h.saveNow()
	fi, err := os.Stat(h.dir)
	if err != nil {
		t.Fatalf("stat state dir: %v", err)
	}
	perm := fi.Mode().Perm()
	if perm&0o007 != 0 || perm&0o700 != 0o700 {
		t.Fatalf("state dir perm = %o, want owner rwx and no world access", perm)
	}
}

func TestMonitorsHoldSave_FailedRenameIsReportedAndCleaned(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, got := newPermTestHold(t)
	target := filepath.Join(h.dir, monitorsHoldFileName)
	if err := os.MkdirAll(target, 0o750); err != nil {
		t.Fatalf("mkdir target directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(target, "inside"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write inside target directory: %v", err)
	}
	h.saveNow()
	if len(*got) != 1 {
		t.Fatalf("warnings = %d, want exactly 1: %v", len(*got), *got)
	}
	if !h.dirty {
		t.Fatalf("dirty = false, want true after failed save")
	}
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		t.Fatalf("read state dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), monitorsHoldFileName+".") {
			t.Fatalf("leftover temp file %q after failed rename", entry.Name())
		}
	}
}

func TestMonitorsHoldDiscard_ReportsRemoveFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, got := newPermTestHold(t)
	base := errors.New("base failure")
	p := filepath.Join(t.TempDir(), "nonempty")
	if err := os.Mkdir(p, 0o750); err != nil {
		t.Fatalf("mkdir nonempty dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(p, "inside"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write inside nonempty dir: %v", err)
	}
	h.discard(nil, p, base)
	if len(*got) != 1 {
		t.Fatalf("warnings = %d, want exactly 1: %v", len(*got), *got)
	}
	if !errors.Is((*got)[0], base) {
		t.Fatalf("warning %v does not wrap base %v", (*got)[0], base)
	}
	if !strings.Contains((*got)[0].Error(), "removing") {
		t.Fatalf("warning %q does not mention removing", (*got)[0].Error())
	}
}

func TestMonitorsHoldDiscard_MissingFileIsNotAFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, got := newPermTestHold(t)
	base := errors.New("base failure")
	p := filepath.Join(t.TempDir(), "missing")
	h.discard(nil, p, base)
	if len(*got) != 1 {
		t.Fatalf("warnings = %d, want exactly 1: %v", len(*got), *got)
	}
	if !errors.Is((*got)[0], base) {
		t.Fatalf("warning %v does not wrap base %v", (*got)[0], base)
	}
	if strings.Contains((*got)[0].Error(), "removing") {
		t.Fatalf("warning %q unexpectedly mentions removing", (*got)[0].Error())
	}
}

func TestMonitorsHoldDiscard_ClosesTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes do not apply on windows")
	}
	h, got := newPermTestHold(t)
	base := errors.New("base failure")
	f, err := os.CreateTemp(t.TempDir(), "hold-*")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	name := f.Name()
	h.discard(f, name, base)
	if err := f.Close(); err == nil {
		t.Fatalf("second close succeeded, want already-closed error")
	}
	if _, err := os.Stat(name); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("discarded file still exists: stat err = %v", err)
	}
	if len(*got) != 1 || !errors.Is((*got)[0], base) {
		t.Fatalf("warnings = %v, want exactly one wrapping %v", *got, base)
	}
}
