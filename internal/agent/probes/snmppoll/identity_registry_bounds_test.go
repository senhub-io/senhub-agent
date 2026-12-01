package snmppoll

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPublishedExpiredEvicted(t *testing.T) {
	r := newPolledRegistry()
	now := time.Now()
	r.recordPublished("id1", "target1", now)
	later := now.Add(publishedRetention + time.Second)
	// A later write on another id triggers the eviction sweep.
	r.recordPublished("id2", "target2", later)
	if got := r.publishers("id1", later); len(got) != 0 {
		t.Fatalf("publishers(id1) = %v, want none after expiry", got)
	}
	r.mu.Lock()
	_, ok := r.published["id1"]
	r.mu.Unlock()
	if ok {
		t.Fatal("expired published entry still present in r.published")
	}
}

func TestPublishedFreshSorted(t *testing.T) {
	r := newPolledRegistry()
	now := time.Now()
	r.recordPublished("id1", "targetB", now)
	r.recordPublished("id1", "targetA", now)
	got := r.publishers("id1", now)
	if len(got) != 2 || got[0] != "targetA" || got[1] != "targetB" {
		t.Fatalf("publishers(id1) = %v, want [targetA targetB]", got)
	}
}

func TestLoadErrOnceUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	// A directory at the file's name makes the read fail with something
	// other than fs.ErrNotExist.
	if err := os.Mkdir(filepath.Join(dir, ambiguousIDsFile), 0o750); err != nil {
		t.Fatal(err)
	}
	r := newPolledRegistry()
	r.stateDir = func() string { return dir }
	r.isAmbiguous("x") // triggers the lazy load
	if err := r.loadErrOnce(); err == nil {
		t.Fatal("loadErrOnce() = nil, want an error")
	}
	if err := r.loadErrOnce(); err != nil {
		t.Fatalf("second loadErrOnce() = %v, want nil", err)
	}
}

func TestLoadErrOnceMissingFile(t *testing.T) {
	dir := t.TempDir()
	r := newPolledRegistry()
	r.stateDir = func() string { return dir }
	r.isAmbiguous("x") // triggers the lazy load
	if err := r.loadErrOnce(); err != nil {
		t.Fatalf("loadErrOnce() = %v, want nil for a missing file", err)
	}
}

// A target publishes once per entity cycle (minutes): it must still count
// as a publisher well past one cycle, or a migration turns into nothing.
func TestPublishedOutlastsEntityCycles(t *testing.T) {
	r := newPolledRegistry()
	now := time.Now()
	r.recordPublished("id1", "target1", now)
	if got := r.publishers("id1", now.Add(15*time.Minute)); len(got) != 1 {
		t.Fatalf("publishers(id1) 15 min later = %v, want [target1]", got)
	}
}
