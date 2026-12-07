package auto_update

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

func withMsiManaged(t *testing.T, on bool) {
	t.Helper()
	old := msiManaged
	msiManaged = func() bool { return on }
	t.Cleanup(func() { msiManaged = old })
}

func rejectedCount(t *testing.T, reason string) int64 {
	t.Helper()
	return int64(agentstate.GetUpdateRejectedByReason()[reason])
}

func newMsiPeriodicUpdater(t *testing.T) (*autoUpdate, *registryFake, *bool) {
	t.Helper()
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withMsiManaged(t, true)
	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
	u := f.updater(t, "windows", true)
	launched := false
	u.installMSI = func(_, _ string) error { launched = true; return nil }
	return u.autoUpdate, f, &launched
}

// T15: a version recorded as never installed, or as rolled back, is not
// relaunched by the periodic path.
func TestUpdateMsi_SkipsRecordedFailedVersion(t *testing.T) {
	for _, outcome := range []string{OutcomeInstallFailed, OutcomeRestored} {
		u, f, launched := newMsiPeriodicUpdater(t)
		env := u.rollbackEnvFor("")
		if err := env.writeRolledBackRecord(RolledBackRecord{
			FailedVersion: "0.7.2", RestoredVersion: "0.7.1", Outcome: outcome,
		}); err != nil {
			t.Fatal(err)
		}
		applied, err := u.Update("latest", f.srv.URL)
		if err != nil || applied {
			t.Fatalf("%s: Update = %v, %v", outcome, applied, err)
		}
		if *launched {
			t.Errorf("%s: MSI launched for a recorded failed version", outcome)
		}
	}
}

// T16: an MSI launched 20 minutes ago that never applied is marked, the
// marker is removed, the metric counts it, and the next cycle skips.
func TestUpdateMsi_StaleAttemptMarkedFailed(t *testing.T) {
	u, f, launched := newMsiPeriodicUpdater(t)
	agentstate.ResetUpdateRejectedForTest()
	t.Cleanup(agentstate.ResetUpdateRejectedForTest)

	fixed := time.Now()
	u.now = func() time.Time { return fixed }
	u.lastMsiAttempt.Store(&msiAttempt{
		version: "0.7.2", logPath: `C:\ProgramData\SenHub\update\x\senhub-agent-update.log`,
		at: fixed.Add(-20 * time.Minute),
	})
	env := u.rollbackEnvFor("")
	if err := env.writePendingMarker(pendingUpdate{FromVersion: "0.7.1", ToVersion: "0.7.2", SwappedAt: fixed}); err != nil {
		t.Fatal(err)
	}

	applied, err := u.Update("latest", f.srv.URL)
	if err != nil || applied {
		t.Fatalf("Update = %v, %v", applied, err)
	}
	if *launched {
		t.Error("MSI relaunched for an install that never applied")
	}
	rec, rerr := readRolledBack(osRollbackFS{}, u.rollbackEnvFor("").stateDir)
	if rerr != nil || rec == nil || rec.Outcome != OutcomeInstallFailed {
		t.Errorf("record = %v, %v; want outcome install_failed", rec, rerr)
	}
	if markerExists(u.rollbackEnvFor("").stateDir) {
		t.Error("pending marker not removed for an install that never applied")
	}
	if got := rejectedCount(t, "msi_install_unconfirmed"); got != 1 {
		t.Errorf("msi_install_unconfirmed = %d, want 1", got)
	}
	if u.lastMsiAttempt.Load() != nil {
		t.Error("lastMsiAttempt not cleared")
	}

	// The next cycle holds the version back through skipsVersion.
	if applied, err := u.Update("latest", f.srv.URL); err != nil || applied {
		t.Fatalf("second Update = %v, %v", applied, err)
	}
	if *launched {
		t.Error("second cycle launched the MSI")
	}
}

// T17: an MSI launched 5 minutes ago may still be running: nothing is
// written or launched.
func TestUpdateMsi_RecentAttemptWaits(t *testing.T) {
	u, f, launched := newMsiPeriodicUpdater(t)
	fixed := time.Now()
	u.now = func() time.Time { return fixed }
	u.lastMsiAttempt.Store(&msiAttempt{
		version: "0.7.2", logPath: "x.log", at: fixed.Add(-5 * time.Minute),
	})

	applied, err := u.Update("latest", f.srv.URL)
	if err != nil || applied {
		t.Fatalf("Update = %v, %v", applied, err)
	}
	if *launched {
		t.Error("MSI relaunched within the apply grace period")
	}
	if rec, _ := readRolledBack(osRollbackFS{}, u.rollbackEnvFor("").stateDir); rec != nil {
		t.Errorf("a record was written within the grace period: %+v", rec)
	}
}

// T18: a pending marker for the target on the fleet MSI path means msiexec
// owns the install, not that a binary awaits a restart: the installer runs.
func TestFleetUpdateMsi_StagedRefusalNotApplied(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindMSI)
	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
	u := f.updater(t, "windows", true)
	calls := 0
	u.installMSI = func(_, _ string) error { calls++; return nil }
	env := u.rollbackEnvFor("")
	if err := env.writePendingMarker(pendingUpdate{FromVersion: "0.7.1", ToVersion: "0.7.2", SwappedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	applied, err := u.updateForDirective(Directive{Auto: true, TargetVersion: "0.7.2"}, f.srv.URL)
	if err != nil || !applied {
		t.Fatalf("updateForDirective = %v, %v", applied, err)
	}
	if calls != 1 {
		t.Errorf("installer called %d times, want 1", calls)
	}
}

// T19: a stale MSI attempt on the fleet path is marked install_failed and
// refused with the rolled-back state.
func TestFleetUpdateMsi_StaleAttemptRefused(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindMSI)
	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
	u := f.updater(t, "windows", true)
	fixed := time.Now()
	u.now = func() time.Time { return fixed }
	u.lastMsiAttempt.Store(&msiAttempt{
		version: "0.7.2", logPath: "x.log", at: fixed.Add(-20 * time.Minute),
	})
	called := false
	u.installMSI = func(_, _ string) error { called = true; return nil }

	applied, err := u.updateForDirective(Directive{Auto: true, TargetVersion: "0.7.2"}, f.srv.URL)
	if err != nil || applied {
		t.Fatalf("updateForDirective = %v, %v", applied, err)
	}
	if called {
		t.Error("installer called for an install that never applied")
	}
	wantStatus(t, StateRolledBack, "0.7.2", "rolled_back:0.7.2")
	rec, rerr := readRolledBack(osRollbackFS{}, u.rollbackEnvFor("").stateDir)
	if rerr != nil || rec == nil || rec.Outcome != OutcomeInstallFailed {
		t.Errorf("record = %v, %v; want outcome install_failed", rec, rerr)
	}
}

// T20: BeginBoot checks the service restart policy unless the boot rolled
// the previous binary back.
func TestBeginBoot_EnsureServiceRecovery(t *testing.T) {
	calls := 0
	old := ensureServiceRecovery
	ensureServiceRecovery = func(*logger.ModuleLogger) { calls++ }
	t.Cleanup(func() { ensureServiceRecovery = old })

	t.Setenv("SENHUB_STATE_DIR", t.TempDir())
	_ = BeginBoot(createTestLogger())
	if calls != 1 {
		t.Errorf("ensureServiceRecovery called %d times, want 1", calls)
	}
}
