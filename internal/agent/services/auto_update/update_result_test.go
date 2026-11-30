package auto_update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadUpdateResultNoFile(t *testing.T) {
	r, err := ReadUpdateResult(t.TempDir())
	if err != nil {
		t.Fatalf("ReadUpdateResult on an empty directory failed: %v", err)
	}
	if r != nil {
		t.Errorf("ReadUpdateResult on an empty directory = %+v, want nil", r)
	}
}

func TestReadUpdateResultValid(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
	want := UpdateResult{Version: "0.7.2", Outcome: ResultRefused, Reason: ReasonRateLimited, At: at}
	data, err := json.Marshal(&want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, updateResultFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := ReadUpdateResult(dir)
	if err != nil {
		t.Fatalf("ReadUpdateResult failed: %v", err)
	}
	if r == nil {
		t.Fatal("ReadUpdateResult returned nil, want the parsed result")
	}
	if r.Version != want.Version || r.Outcome != want.Outcome || r.Reason != want.Reason {
		t.Errorf("result = %+v, want %+v", *r, want)
	}
	if !r.At.Equal(at) {
		t.Errorf("result At = %v, want %v", r.At, at)
	}
}

func TestReadUpdateResultInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, updateResultFile), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadUpdateResult(dir); err == nil {
		t.Error("ReadUpdateResult on invalid JSON succeeded, want an error")
	}
}

func TestReadUpdateResultTruncatedLargeFile(t *testing.T) {
	dir := t.TempDir()
	// A valid JSON document with its closing fields pushed past the
	// 4096-byte read limit: the truncated read cannot parse it.
	var b strings.Builder
	b.WriteString(`{"version": "0.7.2", "outcome": "refused",`)
	for b.Len() < 5000 {
		b.WriteString(" ")
	}
	b.WriteString(`"reason": "rate_limited", "at": "2024-01-01T00:00:00Z"}`)
	if err := os.WriteFile(filepath.Join(dir, updateResultFile), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadUpdateResult(dir); err == nil {
		t.Error("ReadUpdateResult on a file past the size limit succeeded, want a truncated-JSON error")
	}
}

func waitForStatus(t *testing.T, cond func(Status) bool) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond(CurrentStatus()) {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

func writeResult(t *testing.T, dir string, r UpdateResult) {
	t.Helper()
	data, err := json.Marshal(&r)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, updateResultFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func newResultWatcher(t *testing.T) (string, *autoUpdate, time.Time) {
	t.Helper()
	cleanUpdateState(t)
	dir := t.TempDir()
	fast := 5 * time.Millisecond
	u := &autoUpdate{stateDir: dir, resultPoll: &fast, logger: createTestModuleLogger()}
	return dir, u, time.Now()
}

func TestWatchRootResultRefused(t *testing.T) {
	dir, u, requestedAt := newResultWatcher(t)
	writeResult(t, dir, UpdateResult{
		Version: "0.7.2", Outcome: ResultRefused, Reason: ReasonRateLimited, At: requestedAt,
	})
	u.watchRootResult("0.7.2", requestedAt)
	if !waitForStatus(t, func(s Status) bool { return s.State == StateFailed && s.Reason == ReasonRateLimited }) {
		t.Fatalf("status never reached StateFailed/rate_limited; last = %+v", CurrentStatus())
	}
}

func TestWatchRootResultRolledBack(t *testing.T) {
	dir, u, requestedAt := newResultWatcher(t)
	writeResult(t, dir, UpdateResult{
		Version: "0.7.2", Outcome: ResultRolledBack, Reason: "boom", At: requestedAt,
	})
	u.watchRootResult("0.7.2", requestedAt)
	if !waitForStatus(t, func(s Status) bool { return s.State == StateFailed && s.Reason == "boom" }) {
		t.Fatalf("status never reached StateFailed/boom for a rolled_back result; last = %+v", CurrentStatus())
	}
}

func TestWatchRootResultIgnoresStaleResult(t *testing.T) {
	dir, u, requestedAt := newResultWatcher(t)
	writeResult(t, dir, UpdateResult{
		Version: "0.7.2", Outcome: ResultRefused, Reason: ReasonRateLimited, At: requestedAt.Add(-time.Minute),
	})
	u.watchRootResult("0.7.2", requestedAt)
	time.Sleep(100 * time.Millisecond)
	if s := CurrentStatus(); s.State == StateFailed {
		t.Errorf("a result dated before the request set the status to %q, want it ignored", s.State)
	}
	// The watcher kept polling past the ignored result: a matching one
	// written now is the one that settles the status.
	writeResult(t, dir, UpdateResult{Version: "0.7.2", Outcome: ResultRefused, Reason: "matching", At: requestedAt})
	if !waitForStatus(t, func(s Status) bool { return s.State == StateFailed && s.Reason == "matching" }) {
		t.Fatalf("the watcher stopped on the ignored result; last = %+v", CurrentStatus())
	}
}

func TestWatchRootResultIgnoresOtherVersion(t *testing.T) {
	dir, u, requestedAt := newResultWatcher(t)
	writeResult(t, dir, UpdateResult{
		Version: "0.7.1", Outcome: ResultRefused, Reason: ReasonRateLimited, At: requestedAt,
	})
	u.watchRootResult("0.7.2", requestedAt)
	time.Sleep(100 * time.Millisecond)
	if s := CurrentStatus(); s.State == StateFailed {
		t.Errorf("a result for another version set the status to %q, want it ignored", s.State)
	}
	// The watcher kept polling past the ignored result: a matching one
	// written now is the one that settles the status.
	writeResult(t, dir, UpdateResult{Version: "0.7.2", Outcome: ResultRefused, Reason: "matching", At: requestedAt})
	if !waitForStatus(t, func(s Status) bool { return s.State == StateFailed && s.Reason == "matching" }) {
		t.Fatalf("the watcher stopped on the ignored result; last = %+v", CurrentStatus())
	}
}
