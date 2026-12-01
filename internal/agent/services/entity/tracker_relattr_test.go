package entity

import (
	"testing"
	"time"
)

// A change confined to a relationship's own attributes (here the basis of a
// same_as edge) must be emitted at once, not held until the next heartbeat:
// stateHash has to fold Relationship.Attributes into the fingerprint.
func TestTracker_RelationshipAttributeChangeIsEmitted(t *testing.T) {
	var got []Event
	tr := NewTracker(func(ev Event) { got = append(got, ev) }, 15*time.Minute)

	t1 := time.Unix(1000, 0).UTC()

	device := func(basis string, attrs map[string]any) Event {
		return Event{Kind: EntityState, Time: t1, Entity: &Entity{
			Type: "network.device",
			ID:   map[string]any{"network.device.id": "engine:200"},
			Relationships: []Relationship{{
				Type:       "same_as",
				TargetType: "network.device",
				TargetID:   map[string]any{"network.device.id": "mac:AA-BB-CC-00-02-00"},
				Attributes: attrs,
			}},
		}}
	}

	// Cycle 1: basis lldp_chassis → one state emitted.
	got = nil
	tr.Reconcile([]Event{device("lldp_chassis", map[string]any{"basis": "lldp_chassis", "confidence": 1.0})}, t1, nil)
	if len(got) != 1 || got[0].Kind != EntityState {
		t.Fatalf("cycle 1 published %d events, want 1 state: %v", len(got), got)
	}

	// Cycle 2: only the edge's basis changes (lldp_chassis → rekey) → exactly
	// one state emitted, carrying the new basis.
	got = nil
	tr.Reconcile([]Event{device("rekey", map[string]any{"basis": "rekey", "confidence": 1.0})}, t1.Add(60*time.Second), nil)
	if len(got) != 1 || got[0].Kind != EntityState {
		t.Fatalf("cycle 2 published %d events, want exactly 1 state: %v", len(got), got)
	}
	basis := got[0].Entity.Relationships[0].Attributes["basis"]
	if basis != "rekey" {
		t.Errorf("cycle 2 state carries basis %v, want \"rekey\"", basis)
	}

	// Cycle 3: identical to cycle 2 → no emission (steady state, before the
	// 15 min heartbeat grid).
	got = nil
	tr.Reconcile([]Event{device("rekey", map[string]any{"basis": "rekey", "confidence": 1.0})}, t1.Add(120*time.Second), nil)
	if len(got) != 0 {
		t.Fatalf("cycle 3 published %d events, want 0: %v", len(got), got)
	}

	// Cycle 4: same content, attributes map rebuilt with keys in the other
	// order → still no emission (the fingerprint is canonical).
	got = nil
	tr.Reconcile([]Event{device("rekey", map[string]any{"confidence": 1.0, "basis": "rekey"})}, t1.Add(180*time.Second), nil)
	if len(got) != 0 {
		t.Fatalf("cycle 4 published %d events, want 0 (canonical hash): %v", len(got), got)
	}
}
