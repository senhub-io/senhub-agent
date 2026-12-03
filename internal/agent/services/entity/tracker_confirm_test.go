package entity

import (
	"testing"
	"time"
)

func TestTrackerConfirmEverySpacesUnchangedStates(t *testing.T) {
	var got []Event
	publish := func(ev Event) { got = append(got, ev) }

	tr := NewTracker(publish, 5*time.Minute)

	newEvent := func(version string) Event {
		e := Entity{
			Type:         "host.software",
			ID:           map[string]any{"host.id": "h1", "senhub.software.id": "pkg:amd64"},
			Attributes:   map[string]any{"artifact.version": version},
			ConfirmEvery: 6 * time.Hour,
		}
		return Event{Kind: EntityState, Entity: &e, Interval: 24 * time.Hour}
	}

	t0 := time.Now()

	// t0: first publish.
	tr.Reconcile([]Event{newEvent("1.0")}, t0, nil)
	if len(got) != 1 {
		t.Fatalf("t0: got %d events, want 1", len(got))
	}

	// Unchanged through every grid slot until t0+5h55m: no re-emission.
	for m := 5; m <= 5*60+55; m += 5 {
		now := t0.Add(time.Duration(m) * time.Minute)
		tr.Reconcile([]Event{newEvent("1.0")}, now, nil)
		if len(got) != 1 {
			t.Fatalf("t0+%dmin: got %d events, want 1", m, len(got))
		}
	}

	// t0+6h: ConfirmEvery elapsed, re-published on the grid slot.
	now := t0.Add(6 * time.Hour)
	tr.Reconcile([]Event{newEvent("1.0")}, now, nil)
	if len(got) != 2 {
		t.Fatalf("t0+6h: got %d events, want 2", len(got))
	}

	// t0+6h05 with a change: published immediately.
	now = t0.Add(6*time.Hour + 5*time.Minute)
	tr.Reconcile([]Event{newEvent("1.1")}, now, nil)
	if len(got) != 3 {
		t.Fatalf("t0+6h05: got %d events, want 3", len(got))
	}
}

func TestTrackerWithoutConfirmEveryKeepsGridHeartbeat(t *testing.T) {
	var got []Event
	publish := func(ev Event) { got = append(got, ev) }

	tr := NewTracker(publish, 5*time.Minute)

	newEvent := func() Event {
		e := Entity{
			Type:       "host.software",
			ID:         map[string]any{"host.id": "h1", "senhub.software.id": "pkg:amd64"},
			Attributes: map[string]any{"artifact.version": "1.0"},
		}
		return Event{Kind: EntityState, Entity: &e, Interval: 24 * time.Hour}
	}

	t0 := time.Now()

	tr.Reconcile([]Event{newEvent()}, t0, nil)
	if len(got) != 1 {
		t.Fatalf("t0: got %d events, want 1", len(got))
	}

	want := 1
	for m := 5; m <= 30; m += 5 {
		now := t0.Add(time.Duration(m) * time.Minute)
		tr.Reconcile([]Event{newEvent()}, now, nil)
		want++
		if len(got) != want {
			t.Fatalf("t0+%dmin: got %d events, want %d", m, len(got), want)
		}
	}
}
