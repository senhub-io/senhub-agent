package auto_update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testConfirmDelay = 20 * time.Millisecond

func newTestGuard(t *testing.T) (*BootGuard, rollbackEnv, string) {
	t.Helper()
	stateDir := t.TempDir()
	env := newTestRollbackEnv(t, osRollbackFS{}, "/agent/bin/agent", stateDir, "0.7.2", true, time.Now)
	g := &BootGuard{env: env, action: bootTracking, confirmDelay: testConfirmDelay}
	return g, env, stateDir
}

func markerPath(stateDir string) string {
	return filepath.Join(stateDir, pendingFileName)
}

func putTrackedMarker(t *testing.T, env rollbackEnv, stateDir string, attempts int) {
	t.Helper()
	data, err := json.Marshal(pendingUpdate{
		FromVersion:  "0.7.1",
		ToVersion:    env.version,
		SwappedAt:    time.Now(),
		BootAttempts: attempts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(markerPath(stateDir), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readMarker(t *testing.T, stateDir string) pendingUpdate {
	t.Helper()
	data, err := os.ReadFile(markerPath(stateDir))
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var p pendingUpdate
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("parse marker: %v", err)
	}
	return p
}

func markerExists(stateDir string) bool {
	_, err := os.Stat(markerPath(stateDir))
	return err == nil
}

func waitForMarkerGone(stateDir string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !markerExists(stateDir) {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}

func TestBootGuardNilReceiver(t *testing.T) {
	var g *BootGuard
	if g.RolledBack() {
		t.Error("nil guard reports RolledBack() true, want false")
	}
	g.ConfirmWhenHealthy(context.Background()) // must not panic
	g.StoppedCleanly()                         // must not panic
}

func TestBootGuardRolledBack(t *testing.T) {
	g := &BootGuard{action: bootRolledBack}
	if !g.RolledBack() {
		t.Error("bootRolledBack guard reports RolledBack() false, want true")
	}
}

func TestConfirmWhenHealthyRemovesMarker(t *testing.T) {
	g, env, stateDir := newTestGuard(t)
	putTrackedMarker(t, env, stateDir, 0)

	g.ConfirmWhenHealthy(context.Background())

	if !waitForMarkerGone(stateDir) {
		p := readMarker(t, stateDir)
		t.Fatalf("marker still present after the confirmation delay; BootAttempts = %d", p.BootAttempts)
	}
}

func TestConfirmWhenHealthyCancelledContextKeepsMarker(t *testing.T) {
	g, env, stateDir := newTestGuard(t)
	putTrackedMarker(t, env, stateDir, 0)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g.ConfirmWhenHealthy(ctx)

	time.Sleep(100 * time.Millisecond)
	if !markerExists(stateDir) {
		t.Fatal("marker was removed although the context was cancelled before the delay")
	}
}

func TestStoppedCleanlyThenConfirmKeepsMarker(t *testing.T) {
	g, env, stateDir := newTestGuard(t)
	putTrackedMarker(t, env, stateDir, 2)

	g.StoppedCleanly()
	p := readMarker(t, stateDir)
	if p.BootAttempts != 1 {
		t.Fatalf("after StoppedCleanly, BootAttempts = %d, want 1", p.BootAttempts)
	}

	g.ConfirmWhenHealthy(context.Background())
	time.Sleep(200 * time.Millisecond)
	if !markerExists(stateDir) {
		t.Fatal("confirm removed the marker after a clean stop had already settled the guard")
	}
	p = readMarker(t, stateDir)
	if p.BootAttempts != 1 {
		t.Errorf("marker changed after clean stop: BootAttempts = %d, want 1", p.BootAttempts)
	}
}

func TestStoppedCleanlyTwiceDecrementsOnce(t *testing.T) {
	g, env, stateDir := newTestGuard(t)
	putTrackedMarker(t, env, stateDir, 3)

	g.StoppedCleanly()
	g.StoppedCleanly()

	p := readMarker(t, stateDir)
	if p.BootAttempts != 2 {
		t.Fatalf("after two clean stops, BootAttempts = %d, want 2 (decremented once)", p.BootAttempts)
	}
}

func TestBootGuardBootNoneLeavesMarkerAlone(t *testing.T) {
	stateDir := t.TempDir()
	env := newTestRollbackEnv(t, osRollbackFS{}, "/agent/bin/agent", stateDir, "0.7.2", true, time.Now)
	g := &BootGuard{env: env, action: bootNone, confirmDelay: testConfirmDelay}
	putTrackedMarker(t, env, stateDir, 0)

	g.ConfirmWhenHealthy(context.Background())
	g.StoppedCleanly()

	time.Sleep(100 * time.Millisecond)
	p := readMarker(t, stateDir)
	if p.BootAttempts != 0 {
		t.Errorf("bootNone guard changed the marker: BootAttempts = %d, want 0", p.BootAttempts)
	}
}
