package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const restoreTestPreviousUnit = `[Unit]
Description=Senhub Agent

[Service]
ExecStart=/opt/senhub-agent/senhub-agent --config /etc/senhub-agent/agent.yaml
WorkingDirectory=/opt/senhub-agent
`

const restoreTestRefreshedUnit = `[Unit]
Description=Senhub Agent

[Service]
ExecStart=/usr/local/bin/senhub-agent --config /etc/senhub-agent/agent.yaml
`

const restoreTestDropIn = "[Service]\nEnvironment=KEEP=this\n"

func restoreUnitFixture(t *testing.T) (string, string) {
	t.Helper()
	unitPath := filepath.Join(t.TempDir(), "senhub-agent.service")
	if err := os.WriteFile(unitPath, []byte(restoreTestPreviousUnit), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(unitPath+".d", 0o750); err != nil {
		t.Fatal(err)
	}
	dropInPath := unitPath + ".d/custom.conf"
	if err := os.WriteFile(dropInPath, []byte(restoreTestDropIn), 0o600); err != nil {
		t.Fatal(err)
	}
	return unitPath, dropInPath
}

func restoreUnitRead(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path) // #nosec G304 - a file of the test directory
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestRestoreUnitChanged(t *testing.T) {
	unitPath, dropInPath := restoreUnitFixture(t)
	reloads := 0
	r := unitRefresher{
		unitPath: func() string { return unitPath },
		read:     os.ReadFile,
		run: func(string) ([]byte, error) {
			return nil, os.WriteFile(unitPath, []byte(restoreTestRefreshedUnit), 0o600)
		},
		reload:       func() error { reloads++; return nil },
		binaryExists: func(string) bool { return true },
	}
	if _, err := r.refresh("/new/senhub-agent"); err != nil {
		t.Fatal(err)
	}
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
	if reloads != 1 {
		t.Fatalf("got %d reloads, want 1", reloads)
	}
	if got := restoreUnitRead(t, unitPath); got != restoreTestPreviousUnit {
		t.Fatalf("restored unit:\n%s\nwant:\n%s", got, restoreTestPreviousUnit)
	}
	if got := restoreUnitRead(t, dropInPath); got != restoreTestDropIn {
		t.Fatalf("drop-in changed: %q", got)
	}
}

func TestRestoreUnitUnchanged(t *testing.T) {
	unitPath, _ := restoreUnitFixture(t)
	reloads := 0
	r := unitRefresher{
		unitPath:     func() string { return unitPath },
		read:         os.ReadFile,
		run:          func(string) ([]byte, error) { return nil, nil },
		reload:       func() error { reloads++; return nil },
		binaryExists: func(string) bool { return true },
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(unitPath, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.refresh("/new/senhub-agent"); err != nil {
		t.Fatal(err)
	}
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloads != 0 {
		t.Fatalf("got %d reloads, want none", reloads)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("unit modification time changed from %v to %v", before.ModTime(), after.ModTime())
	}
	if got := restoreUnitRead(t, unitPath); got != restoreTestPreviousUnit {
		t.Fatalf("unit changed: %q", got)
	}
}

func TestRestoreUnitAfterRefreshError(t *testing.T) {
	unitPath, dropInPath := restoreUnitFixture(t)
	reloads := 0
	r := unitRefresher{
		unitPath: func() string { return unitPath },
		read:     os.ReadFile,
		run: func(string) ([]byte, error) {
			if err := os.WriteFile(unitPath, []byte(restoreTestRefreshedUnit), 0o600); err != nil {
				return nil, err
			}
			return []byte("refresh failed"), errors.New("boom")
		},
		reload:       func() error { reloads++; return nil },
		binaryExists: func(string) bool { return true },
	}
	if _, err := r.refresh("/new/senhub-agent"); err == nil {
		t.Fatal("refresh succeeded, want error")
	}
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
	if got := restoreUnitRead(t, unitPath); got != restoreTestPreviousUnit {
		t.Fatalf("restored unit:\n%s\nwant:\n%s", got, restoreTestPreviousUnit)
	}
	if got := restoreUnitRead(t, dropInPath); got != restoreTestDropIn {
		t.Fatalf("drop-in changed: %q", got)
	}
	if reloads != 1 {
		t.Fatalf("got %d reloads, want 1", reloads)
	}
}

func TestRestoreUnitWithoutRefresh(t *testing.T) {
	var r unitRefresher
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreUnitPackageUnit(t *testing.T) {
	const packagePath = "/usr/lib/systemd/system/senhub-agent.service"
	runCalled := false
	reloads := 0
	r := unitRefresher{
		unitPath: func() string { return packagePath },
		read: func(string) ([]byte, error) {
			return []byte(restoreTestPreviousUnit), nil
		},
		run: func(string) ([]byte, error) {
			runCalled = true
			return nil, nil
		},
		reload: func() error { reloads++; return nil },
		binaryExists: func(string) bool {
			t.Fatal("binaryExists called for a package unit")
			return false
		},
	}
	if _, err := r.refresh("/new/senhub-agent"); err != nil {
		t.Fatal(err)
	}
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
	if runCalled {
		t.Fatal("run called for a package unit")
	}
	if reloads != 0 {
		t.Fatalf("got %d reloads, want none", reloads)
	}
}

func TestRestoreUnitReloadError(t *testing.T) {
	unitPath, _ := restoreUnitFixture(t)
	reloadErr := errors.New("reload failed")
	r := unitRefresher{
		unitPath: func() string { return unitPath },
		read:     os.ReadFile,
		run: func(string) ([]byte, error) {
			return nil, os.WriteFile(unitPath, []byte(restoreTestRefreshedUnit), 0o600)
		},
		reload:       func() error { return reloadErr },
		binaryExists: func(string) bool { return true },
	}
	if _, err := r.refresh("/new/senhub-agent"); err != nil {
		t.Fatal(err)
	}
	err := r.restore()
	if !errors.Is(err, reloadErr) {
		t.Fatalf("got %v, want reload error", err)
	}
	if !strings.Contains(err.Error(), "restoring the previous unit "+unitPath) {
		t.Fatalf("error lacks restore context: %v", err)
	}
}

func TestRestoreUnitWhenOnlyTheBinaryMoved(t *testing.T) {
	unitPath, _ := restoreUnitFixture(t)
	legacyUnit := strings.NewReplacer(
		"/opt/senhub-agent/senhub-agent", "/var/lib/senhub-agent/bin/senhub-agent",
		"WorkingDirectory=/opt/senhub-agent", "WorkingDirectory=/var/lib/senhub-agent/bin",
	).Replace(restoreTestPreviousUnit)
	if err := os.WriteFile(unitPath, []byte(legacyUnit), 0o600); err != nil {
		t.Fatal(err)
	}
	reloads := 0
	r := unitRefresher{
		unitPath: func() string { return unitPath },
		read:     os.ReadFile,
		run: func(string) ([]byte, error) {
			return []byte("refresh failed"), errors.New("boom")
		},
		reload:       func() error { reloads++; return nil },
		binaryExists: func(string) bool { return false },
	}
	if _, err := r.refresh("/new/senhub-agent"); err == nil {
		t.Fatal("refresh succeeded, want error")
	}
	if err := r.restore(); err != nil {
		t.Fatal(err)
	}
	got := restoreUnitRead(t, unitPath)
	if !strings.Contains(got, "ExecStart=/usr/local/bin/senhub-agent --config /etc/senhub-agent/agent.yaml\n") {
		t.Fatalf("restored unit has wrong ExecStart:\n%s", got)
	}
	if strings.Contains(got, "WorkingDirectory=") {
		t.Fatalf("restored unit still has WorkingDirectory:\n%s", got)
	}
	if reloads != 1 {
		t.Fatalf("got %d reloads, want 1", reloads)
	}
}

func TestRestorableUnit(t *testing.T) {
	previous := `[Unit]
Description=keep this

[Service]
ExecStart=/var/lib/senhub-agent/bin/senhub-agent --config /etc/senhub-agent/agent.yaml
WorkingDirectory=/var/lib/senhub-agent/bin
Environment=KEEP=this
`
	t.Run("binary present", func(t *testing.T) {
		var checkedPath string
		got := restorableUnit(previous, func(path string) bool {
			checkedPath = path
			return true
		})
		if got != previous {
			t.Fatalf("unit changed:\n%s", got)
		}
		if checkedPath != "/var/lib/senhub-agent/bin/senhub-agent" {
			t.Fatalf("checked path %q", checkedPath)
		}
	})
	t.Run("binary missing", func(t *testing.T) {
		got := restorableUnit(previous, func(string) bool { return false })
		want := `[Unit]
Description=keep this

[Service]
ExecStart=/usr/local/bin/senhub-agent --config /etc/senhub-agent/agent.yaml
Environment=KEEP=this
`
		if got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
		if strings.Contains(got, "WorkingDirectory=") {
			t.Fatalf("WorkingDirectory remains:\n%s", got)
		}
	})
	t.Run("another binary missing", func(t *testing.T) {
		got := restorableUnit(restoreTestPreviousUnit, func(string) bool { return false })
		if got != restoreTestPreviousUnit {
			t.Fatalf("unit changed:\n%s", got)
		}
	})
}
