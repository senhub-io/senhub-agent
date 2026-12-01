package entity

import (
	"testing"
)

func freshDecision(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if _, err := DecideIdentityMigrations(dir, false); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(ResetIdentityMigrations)
}

func testAnnouncer() *RekeyAnnouncer {
	return NewRekeyAnnouncerWithIDs(
		"service.instance",
		map[string]any{"service.instance.id": "old@host"},
		"service.instance",
		map[string]any{"service.instance.id": "new@host"},
	)
}

// A declared migration on a fresh install must stay silent: the old key was
// never emitted, so there is nothing to retire and no alias to draw.
func TestRekeyAnnouncerFreshInstallStaysSilent(t *testing.T) {
	freshDecision(t)

	a := testAnnouncer()
	if a == nil {
		t.Fatal("no announcer")
	}
	if _, ok := a.SameAs(); ok {
		t.Error("SameAs ok=true under a fresh decision, want false")
	}

	ch := SubscribeEvents(8)
	defer UnsubscribeEvents(ch)
	for i := 0; i < RekeyAnnounceCycles+2; i++ {
		a.Announce()
	}
	select {
	case ev := <-ch:
		t.Fatalf("published a %v under a fresh decision, want silence", ev.Kind)
	default:
	}
	if _, ok := a.SameAs(); ok {
		t.Error("SameAs ok=true after the window under a fresh decision, want false")
	}
}

// An observed identity change is exempt: the old key really was emitted.
func TestRekeyAnnouncerLiveExemptFromFreshDecision(t *testing.T) {
	freshDecision(t)

	a := testAnnouncer().Live()
	if a == nil {
		t.Fatal("Live() on a valid announcer returned nil")
	}
	if _, ok := a.SameAs(); !ok {
		t.Error("SameAs ok=false for a live announcer under a fresh decision, want true")
	}
}

// Under a "migrate" decision the declared migration is announced as before.
func TestRekeyAnnouncerMigrateDecisionAnnounces(t *testing.T) {
	dir := t.TempDir()
	if _, err := DecideIdentityMigrations(dir, true); err != nil {
		t.Fatalf("DecideIdentityMigrations: %v", err)
	}
	t.Cleanup(ResetIdentityMigrations)

	a := testAnnouncer()
	if _, ok := a.SameAs(); !ok {
		t.Error("SameAs ok=false under a migrate decision, want true")
	}
}
