package hostsw

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeRead struct {
	calls   int
	results []func() ([]pkg, error)
}

func (f *fakeRead) read(context.Context) ([]pkg, error) {
	i := f.calls
	if i >= len(f.results) {
		i = len(f.results) - 1
	}
	f.calls++
	return f.results[i]()
}

func succeed(pkgs ...pkg) func() ([]pkg, error) {
	return func() ([]pkg, error) { return pkgs, nil }
}

func fail(err error) func() ([]pkg, error) {
	return func() ([]pkg, error) { return nil, err }
}

// waitIdle busy-waits until the source finishes its current read.
func waitIdle(t *testing.T, s *Source) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		reading := s.reading
		s.mu.Unlock()
		if !reading {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("read did not finish in time")
		}
		time.Sleep(time.Millisecond)
	}
}

func trigger(t *testing.T, s *Source) {
	t.Helper()
	_, _ = s.Observe()
	waitIdle(t, s)
}

var testPkgs = []pkg{
	{
		Type: "deb", ID: "bash", Name: "GNU Bash", Version: "5.1-6",
		Arch: "amd64", Vendor: "Debian", InstallTime: 1700000000,
		PURL: "pkg:deb/debian/bash@5.1-6",
	},
	{
		Type: "rpm", ID: "zsh", Name: "Zsh", Version: "5.8",
	},
}

func TestBeforeFirstSuccess(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fr := &fakeRead{results: []func() ([]pkg, error){fail(errors.New("boom"))}}
	var warns int
	s := &Source{
		hostID:   func() string { return "h1" },
		interval: time.Hour,
		read:     fr.read,
		now:      func() time.Time { return base },
		warn:     func(err error) { warns++ },
	}
	if _, ok := s.Observe(); ok {
		t.Fatal("expected ok=false before first success")
	}
	waitIdle(t, s)
	if _, ok := s.Observe(); ok {
		t.Fatal("expected ok=false after a failed read")
	}
	if warns != 1 {
		t.Fatalf("warn calls = %d, want 1", warns)
	}
}

func TestSuccessThenFailure(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := base
	t2 := base.Add(time.Hour)
	fr := &fakeRead{results: []func() ([]pkg, error){
		succeed(testPkgs...),
		fail(errors.New("boom")),
		fail(errors.New("boom2")),
	}}
	var warns int
	s := &Source{
		hostID:   func() string { return "h1" },
		interval: time.Hour,
		read:     fr.read,
		now:      func() time.Time { return t1 },
		warn:     func(err error) { warns++ },
	}
	trigger(t, s)
	obs, ok := s.Observe()
	if !ok {
		t.Fatal("expected ok=true after success")
	}
	if len(obs.Entities) != 2 {
		t.Fatalf("entities = %d, want 2", len(obs.Entities))
	}
	if len(obs.Relations) != 2 {
		t.Fatalf("relations = %d, want 2", len(obs.Relations))
	}

	bash := obs.Entities[0]
	if bash.Type != "host.software" {
		t.Errorf("type = %q", bash.Type)
	}
	wantID := map[string]any{
		"host.id": "h1", "artifact.type": "deb", "senhub.software.id": "bash",
	}
	if len(bash.ID) != len(wantID) {
		t.Errorf("ID = %v", bash.ID)
	}
	for k, v := range wantID {
		if bash.ID[k] != v {
			t.Errorf("ID[%q] = %v, want %v", k, bash.ID[k], v)
		}
	}
	attrs := map[string]any{
		"artifact.name":                "GNU Bash",
		"artifact.version":             "5.1-6",
		"senhub.software.arch":         "amd64",
		"senhub.software.vendor":       "Debian",
		"artifact.purl":                "pkg:deb/debian/bash@5.1-6",
		"senhub.software.install_time": int64(1700000000),
	}
	for k, v := range attrs {
		if bash.Attributes[k] != v {
			t.Errorf("attr %q = %v, want %v", k, bash.Attributes[k], v)
		}
	}
	if _, has := bash.Attributes["nonexistent"]; has {
		t.Error("unexpected attribute")
	}
	if bash.ObservedAt != t1 {
		t.Errorf("ObservedAt = %v, want %v", bash.ObservedAt, t1)
	}
	if bash.Cadence != 24*time.Hour {
		t.Errorf("Cadence = %v", bash.Cadence)
	}
	if bash.ConfirmEvery != 6*time.Hour {
		t.Errorf("ConfirmEvery = %v", bash.ConfirmEvery)
	}
	if bash.Scope != "senhub-agent/host-software" {
		t.Errorf("Scope = %q", bash.Scope)
	}

	// zsh: optional attributes must be absent.
	zsh := obs.Entities[1]
	for _, k := range []string{"senhub.software.arch", "senhub.software.vendor", "artifact.purl", "senhub.software.install_time"} {
		if _, has := zsh.Attributes[k]; has {
			t.Errorf("zsh has unexpected attr %q", k)
		}
	}

	rel := obs.Relations[0]
	if rel.Type != "installed_on" || rel.FromType != "host.software" || rel.ToType != "host" {
		t.Errorf("relation = %+v", rel)
	}
	if rel.ToID["host.id"] != "h1" {
		t.Errorf("relation target = %v", rel.ToID)
	}

	// First failure: previous view is kept, old ObservedAt, warn fires once.
	s.now = func() time.Time { return t2 }
	trigger(t, s)
	obs2, ok := s.Observe()
	if !ok {
		t.Fatal("expected ok=true after failed read")
	}
	if len(obs2.Entities) != 2 {
		t.Fatalf("entities after failure = %d, want 2", len(obs2.Entities))
	}
	if obs2.Entities[0].ObservedAt != t1 {
		t.Errorf("ObservedAt after failure = %v, want %v", obs2.Entities[0].ObservedAt, t1)
	}
	if warns != 1 {
		t.Fatalf("warn calls = %d, want 1", warns)
	}

	// Second consecutive failure: warn not called again. A zero interval
	// lets each trigger read again without moving the clock.
	s.interval = 0
	s.nextRead = time.Time{}
	trigger(t, s)
	if warns != 1 {
		t.Fatalf("warn calls after second failure = %d, want 1", warns)
	}

	// Success resets the streak, then a failure warns again.
	fr.results = []func() ([]pkg, error){succeed(testPkgs...), fail(errors.New("boom3"))}
	fr.calls = 0
	trigger(t, s)
	trigger(t, s)
	if warns != 2 {
		t.Fatalf("warn calls = %d, want 2", warns)
	}
}

func TestNoReadBeforeDue(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fr := &fakeRead{results: []func() ([]pkg, error){succeed(testPkgs...)}}
	s := &Source{
		hostID:   func() string { return "h1" },
		interval: time.Hour,
		read:     fr.read,
		now:      func() time.Time { return base },
	}
	trigger(t, s)
	calls := fr.calls
	s.now = func() time.Time { return base.Add(30 * time.Minute) }
	s.Observe()
	if fr.calls != calls {
		t.Fatalf("read calls = %d, want %d (read before due time)", fr.calls, calls)
	}
}

func TestPackageDisappears(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fr := &fakeRead{results: []func() ([]pkg, error){
		succeed(testPkgs...),
		succeed(testPkgs[1]),
	}}
	s := &Source{
		hostID:   func() string { return "h1" },
		interval: time.Hour,
		read:     fr.read,
		now:      func() time.Time { return base },
	}
	trigger(t, s)
	s.now = func() time.Time { return base.Add(time.Hour) }
	trigger(t, s)
	obs, ok := s.Observe()
	if !ok {
		t.Fatal("expected ok=true")
	}
	if len(obs.Entities) != 1 {
		t.Fatalf("entities = %d, want 1", len(obs.Entities))
	}
	if obs.Entities[0].ID["senhub.software.id"] != "zsh" {
		t.Errorf("remaining entity = %v", obs.Entities[0].ID)
	}
}

func TestUnsupportedNoWarn(t *testing.T) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fr := &fakeRead{results: []func() ([]pkg, error){fail(errUnsupported)}}
	var warns int
	s := &Source{
		hostID:   func() string { return "h1" },
		interval: time.Hour,
		read:     fr.read,
		now:      func() time.Time { return base },
		warn:     func(err error) { warns++ },
	}
	trigger(t, s)
	if warns != 0 {
		t.Fatalf("warn calls = %d, want 0", warns)
	}
}

func TestEmptyHostID(t *testing.T) {
	s := New(func() string { return "" }, time.Hour, nil)
	if _, ok := s.Observe(); ok {
		t.Fatal("expected ok=false with empty host ID")
	}
}

func TestDedupAndSort(t *testing.T) {
	readAt := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	obs := build("h1", []pkg{
		{Type: "rpm", ID: "zsh", Name: "Zsh", Version: "5.8"},
		{Type: "deb", ID: "bash", Name: "GNU Bash", Version: "5.1-6"},
		{Type: "deb", ID: "bash", Name: "GNU Bash", Version: "5.1-6"},
	}, readAt)
	if len(obs.Entities) != 2 {
		t.Fatalf("entities = %d, want 2 (duplicate not dropped)", len(obs.Entities))
	}
	if obs.Entities[0].ID["senhub.software.id"] != "bash" {
		t.Errorf("first entity = %v, want deb/bash first", obs.Entities[0].ID)
	}
}
