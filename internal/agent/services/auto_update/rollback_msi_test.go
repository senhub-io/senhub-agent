package auto_update

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newMsiRollbackEnv(t *testing.T, stateDir, version string, now func() time.Time) rollbackEnv {
	t.Helper()
	env := newTestRollbackEnv(t, osRollbackFS{}, "/agent/bin/agent", stateDir, version, false, now)
	env.msi = true
	return env
}

func writeMsiMarker(t *testing.T, stateDir string, attempts int, swappedAt time.Time) {
	t.Helper()
	data, err := json.Marshal(pendingUpdate{
		FromVersion:  "0.7.1",
		ToVersion:    "0.7.2",
		SwappedAt:    swappedAt,
		BootAttempts: attempts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath(stateDir), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func msiRecord(t *testing.T, stateDir string) *RolledBackRecord {
	t.Helper()
	rec, err := readRolledBack(osRollbackFS{}, stateDir)
	if err != nil {
		t.Fatalf("read rolled-back record: %v", err)
	}
	return rec
}

// T6: the third boot of a failed update launches the previous MSI, records
// the request and keeps the marker; the guard is not RolledBack.
func TestMsiRollback_ThirdBootLaunches(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	var calls []string
	env.msiRollback = func(v string) error { calls = append(calls, v); return nil }
	writeMsiMarker(t, stateDir, 2, now)

	act := env.boot()
	if act != bootRollbackLaunched {
		t.Fatalf("boot action = %v, want bootRollbackLaunched", act)
	}
	if len(calls) != 1 || calls[0] != "0.7.1" {
		t.Errorf("msiRollback calls = %v, want [0.7.1]", calls)
	}
	rec := msiRecord(t, stateDir)
	if rec == nil || rec.Outcome != OutcomeRequested {
		t.Errorf("record = %+v, want outcome requested", rec)
	}
	if !markerExists(stateDir) {
		t.Error("marker removed after launching the rollback")
	}
	if (&BootGuard{env: env, action: act}).RolledBack() {
		t.Error("bootRollbackLaunched reports RolledBack() true, want false")
	}
}

// T7: a requested rollback younger than the pending window is not relaunched.
func TestMsiRollback_RequestedWithinWindowNotRelaunched(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	var calls int
	env.msiRollback = func(string) error { calls++; return nil }
	writeMsiMarker(t, stateDir, 3, now)
	if err := env.writeRolledBackRecord(RolledBackRecord{
		FailedVersion: "0.7.2", RestoredVersion: "0.7.1",
		RolledBackAt: now.Add(-5 * time.Minute), Outcome: OutcomeRequested,
	}); err != nil {
		t.Fatal(err)
	}

	if act := env.boot(); act != bootRollbackLaunched {
		t.Fatalf("boot action = %v, want bootRollbackLaunched", act)
	}
	if calls != 0 {
		t.Errorf("msiRollback called %d times, want 0", calls)
	}
	if !markerExists(stateDir) {
		t.Error("marker removed while the rollback is pending")
	}
}

// T8: a requested rollback older than the pending window is relaunched.
func TestMsiRollback_RequestedPastWindowRelaunched(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	var calls int
	env.msiRollback = func(string) error { calls++; return nil }
	writeMsiMarker(t, stateDir, 3, now.Add(-time.Minute))
	if err := env.writeRolledBackRecord(RolledBackRecord{
		FailedVersion: "0.7.2", RestoredVersion: "0.7.1",
		RolledBackAt: now.Add(-16 * time.Minute), Outcome: OutcomeRequested,
	}); err != nil {
		t.Fatal(err)
	}

	if act := env.boot(); act != bootRollbackLaunched {
		t.Fatalf("boot action = %v, want bootRollbackLaunched", act)
	}
	if calls != 1 {
		t.Errorf("msiRollback called %d times, want 1", calls)
	}
}

// T9: a launch error leaves a not-performed record and no marker.
func TestMsiRollback_LaunchErrorNotPerformed(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	env.msiRollback = func(string) error { return errors.New("msiexec refused") }
	writeMsiMarker(t, stateDir, 2, now)

	if act := env.boot(); act != bootRollbackNotPerformed {
		t.Fatalf("boot action = %v, want bootRollbackNotPerformed", act)
	}
	rec := msiRecord(t, stateDir)
	if rec == nil || rec.Outcome != OutcomeNotPerformed {
		t.Errorf("record = %+v, want outcome not_performed", rec)
	}
	if markerExists(stateDir) {
		t.Error("marker kept after a rollback that was not performed")
	}
}

// T10: no launcher registered behaves like a failed launch.
func TestMsiRollback_NoLauncherNotPerformed(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	env.msiRollback = nil
	writeMsiMarker(t, stateDir, 2, now)

	if act := env.boot(); act != bootRollbackNotPerformed {
		t.Fatalf("boot action = %v, want bootRollbackNotPerformed", act)
	}
	rec := msiRecord(t, stateDir)
	if rec == nil || rec.Outcome != OutcomeNotPerformed {
		t.Errorf("record = %+v, want outcome not_performed", rec)
	}
	if markerExists(stateDir) {
		t.Error("marker kept after a rollback that was not performed")
	}
}

// T11: the version to return to already failed on this host: nothing is
// launched.
func TestMsiRollback_PreviousVersionFailedToo(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
	var calls int
	env.msiRollback = func(string) error { calls++; return nil }
	writeMsiMarker(t, stateDir, 2, now)
	if err := env.writeRolledBackRecord(RolledBackRecord{
		FailedVersion: "0.7.1", RestoredVersion: "0.7.0",
		RolledBackAt: now.Add(-time.Hour), Outcome: OutcomeRestored,
	}); err != nil {
		t.Fatal(err)
	}

	if act := env.boot(); act != bootRollbackNotPerformed {
		t.Fatalf("boot action = %v, want bootRollbackNotPerformed", act)
	}
	if calls != 0 {
		t.Errorf("msiRollback called %d times, want 0", calls)
	}
	rec := msiRecord(t, stateDir)
	if rec == nil || rec.Outcome != OutcomeNotPerformed {
		t.Errorf("record = %+v, want outcome not_performed", rec)
	}
}

// T12: the previous version booting completes the rollback: the record
// becomes restored, the marker goes, and the failed version is skipped.
func TestMsiRollback_PreviousVersionBootCompletes(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Now()
	env := newMsiRollbackEnv(t, stateDir, "0.7.1", func() time.Time { return now })
	writeMsiMarker(t, stateDir, 3, now)
	if err := env.writeRolledBackRecord(RolledBackRecord{
		FailedVersion: "0.7.2", RestoredVersion: "0.7.1",
		RolledBackAt: now.Add(-time.Minute), Outcome: OutcomeRequested,
	}); err != nil {
		t.Fatal(err)
	}

	if act := env.boot(); act != bootNone {
		t.Fatalf("boot action = %v, want bootNone", act)
	}
	rec := msiRecord(t, stateDir)
	if rec == nil || rec.Outcome != OutcomeRestored {
		t.Errorf("record = %+v, want outcome restored", rec)
	}
	if markerExists(stateDir) {
		t.Error("stale marker not removed")
	}
	if skip, _ := env.skipsVersion("0.7.2"); !skip {
		t.Error("skipsVersion(0.7.2) = false, want true after a completed rollback")
	}
}

// T13: a non-MSI environment keeps the binary swap-back behaviour.
func TestMsiRollback_NonMsiKeepsBinarySwap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "agent")
	stateDir := t.TempDir()
	now := time.Now()
	if err := os.WriteFile(binary, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary+".previous", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := newTestRollbackEnv(t, osRollbackFS{}, binary, stateDir, "0.7.2", true, func() time.Time { return now })
	env.msi = false
	env.msiRollback = func(string) error {
		t.Error("msiRollback called on a non-MSI environment")
		return nil
	}
	writeMsiMarker(t, stateDir, 2, now)

	if act := env.boot(); act != bootRolledBack {
		t.Fatalf("boot action = %v, want bootRolledBack", act)
	}
	data, err := os.ReadFile(filepath.Clean(binary))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old" {
		t.Errorf("binary content = %q, want the previous binary", data)
	}
}

// T14: the first two boots of a failed update are tracked, not rolled back.
func TestMsiRollback_FirstBootsTrack(t *testing.T) {
	for _, attempts := range []int{0, 1} {
		stateDir := t.TempDir()
		now := time.Now()
		env := newMsiRollbackEnv(t, stateDir, "0.7.2", func() time.Time { return now })
		env.msiRollback = func(string) error {
			t.Errorf("msiRollback called with %d prior attempts", attempts)
			return nil
		}
		writeMsiMarker(t, stateDir, attempts, now)

		if act := env.boot(); act != bootTracking {
			t.Errorf("attempts %d: boot action = %v, want bootTracking", attempts, act)
		}
	}
}
