package entity

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// Delete reasons (#806). The tracker only ever sees absence; the detector is
// the level that knows whether a source answered, went quiet or stopped
// existing. Each test below drives one of those paths end to end and asserts
// the reason that reaches the event stream — or that nothing reaches it at
// all, which is the contract for a silent producer: the agent stops
// re-asserting the entities and the consumer expires them at the announced
// interval, because calling silence "terminated" is what turns a network blip
// into an incident.

// fakeSource is a Source whose observation and trustworthiness are settable
// between reconcile cycles.
type fakeSource struct {
	mu  sync.Mutex
	obs Observation
	ok  bool
}

func (f *fakeSource) Observe() (Observation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.obs, f.ok
}

func (f *fakeSource) set(o Observation, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.obs, f.ok = o, ok
}

// dbTarget is a probe-monitored target. Sources report flat entities and flat
// relations; the detector folds the relation onto the entity, which is what
// anchors it past the unanchored-node guard and onto the wire.
var dbTargetID = map[string]any{"db.instance.id": "postgresql:5432@h-001"}

func dbTarget() Entity {
	return Entity{Type: "db", ID: dbTargetID}
}

// monitoredDB is the healthy view: the db plus its runs_on edge to the host.
func monitoredDB() Observation {
	return Observation{
		Entities: []Entity{dbTarget()},
		Relations: []Relation{{
			Type:     "runs_on",
			FromType: "db",
			FromID:   dbTargetID,
			ToType:   "host",
			ToID:     map[string]any{"host.id": "h-001"},
		}},
	}
}

func newReasonDetector() *Detector {
	return NewDetector(
		func() (HostIdentity, error) {
			return HostIdentity{ID: "h-001", Name: "web-1", OSType: "linux"}, nil
		},
		func() AgentIdentity {
			return AgentIdentity{InstanceID: "agent-7f3a", ServiceName: "senhub-agent", ServiceVersion: "1.0.0"}
		},
		time.Minute,
	)
}

// collectDeletes drives two cycles and returns the delete events from the
// second, keyed by entity type.
func deletesByType(events []Event) map[string]Event {
	out := map[string]Event{}
	for _, ev := range events {
		if ev.Kind == EntityDelete && ev.Entity != nil {
			out[ev.Entity.Type] = ev
		}
	}
	return out
}

func TestDeleteReason_SourceAnswersAndDropsIt_Terminated(t *testing.T) {
	src := &fakeSource{obs: monitoredDB(), ok: true}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	// The source is healthy and now reports nothing: the legitimate way to say
	// everything it watched is gone.
	src.set(Observation{}, true)
	got = nil
	d.reconcile(tr, t0.Add(time.Minute))

	del, ok := deletesByType(got)["db"]
	if !ok {
		t.Fatalf("no delete for the db entity; got %d events", len(got))
	}
	if del.DeleteReason != ReasonTerminated {
		t.Errorf("DeleteReason = %q, want %q", del.DeleteReason, ReasonTerminated)
	}
}

// A source that stops answering says nothing about the resource. Past
// lastGoodTTL the cached view is no longer served and the entities vanish
// from the snapshot — but silently: no delete is published, the consumer
// expires them at the announced interval, and a later cycle publishes
// nothing for them either.
func TestDeleteReason_SourceFailingBeyondTTL_ForgottenWithoutDelete(t *testing.T) {
	src := &fakeSource{obs: monitoredDB(), ok: true}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	src.set(Observation{}, false)
	got = nil
	d.reconcile(tr, t0.Add(lastGoodTTL+time.Minute))
	if _, ok := deletesByType(got)["db"]; ok {
		t.Fatal("a delete was emitted for the db of a silent source")
	}

	// One more cycle: still nothing for it — neither a delete nor a state.
	got = nil
	d.reconcile(tr, t0.Add(lastGoodTTL+2*time.Minute))
	for _, ev := range got {
		if ev.Entity != nil && ev.Entity.Type == "db" {
			t.Fatalf("event published for the forgotten db: kind %v", ev.Kind)
		}
	}
}

// TestDeleteReason_ProbeRemovedFromConfig_Unmonitored is the incident case.
// Someone edits probes.d/ and removes a probe; its targets vanish from the
// graph. A consumer reading that as "the database is gone" pages a team over a
// configuration change.
func TestDeleteReason_ProbeRemovedFromConfig_Unmonitored(t *testing.T) {
	src := &fakeSource{obs: monitoredDB(), ok: true}
	unregister := RegisterSource(src)

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	// The probe shuts down and unregisters its source.
	unregister()
	got = nil
	d.reconcile(tr, t0.Add(time.Minute))

	del, ok := deletesByType(got)["db"]
	if !ok {
		t.Fatalf("no delete for the db entity; got %d events", len(got))
	}
	if del.DeleteReason != ReasonUnmonitored {
		t.Errorf("DeleteReason = %q, want %q — removing a probe from the configuration must never read as the resource dying",
			del.DeleteReason, ReasonUnmonitored)
	}
	if del.DeleteReason == ReasonTerminated {
		t.Error("a configuration change reported as a termination (#806)")
	}
}

func TestDeleteReason_EntityLosesItsAnchor_ParentRemoved(t *testing.T) {
	src := &fakeSource{obs: monitoredDB(), ok: true}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	// Same entity, same identity, but the source no longer reports its
	// anchoring relation: the unanchored-node guard drops it before the wire.
	src.set(Observation{Entities: []Entity{dbTarget()}}, true)
	got = nil
	d.reconcile(tr, t0.Add(time.Minute))

	del, ok := deletesByType(got)["db"]
	if !ok {
		t.Fatalf("no delete for the db entity; got %d events", len(got))
	}
	if del.DeleteReason != ReasonParentRemoved {
		t.Errorf("DeleteReason = %q, want %q", del.DeleteReason, ReasonParentRemoved)
	}
}

// TestDeleteReason_NotSpelledCascade guards the vocabulary boundary: "cascade"
// belongs to the consumer's delete_source axis and means Toise retired an edge
// whose far end died. Spelling a producer reason that way would recreate one
// level down the ambiguity the two axes exist to remove.
func TestDeleteReason_NotSpelledCascade(t *testing.T) {
	for _, r := range []string{ReasonTerminated, ReasonParentRemoved, ReasonUnmonitored} {
		if r == "cascade" {
			t.Errorf("%q collides with the delete_source axis", r)
		}
	}
	if ReasonParentRemoved != "parent_removed" {
		t.Errorf("ReasonParentRemoved = %q, want parent_removed", ReasonParentRemoved)
	}
}

// unobservedFake is a source that drops part of its view because it can no
// longer read it, and says so through Unobserved.
type unobservedFake struct {
	fakeSource
	dropped []Entity
}

func (u *unobservedFake) Unobserved() []Entity {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := u.dropped
	u.dropped = nil
	return out
}

// A source still answering, which stops reporting a device it can no longer
// read, must not have that read as the device ending: the snmp_poll case of a
// switch cut off from the only agent that polled it. The device is forgotten
// without a delete — the consumer expires it at the announced interval.
func TestDeleteReason_UnobservedPartOfAnAnsweringSource_ForgottenWithoutDelete(t *testing.T) {
	for _, wrap := range []struct {
		name string
		fn   func(Source) Source
	}{
		{"bare", func(s Source) Source { return s }},
		{"with governance attributes", func(s Source) Source {
			return WithAttributes(s, map[string]any{"senhub.site": "lab"})
		}},
	} {
		t.Run(wrap.name, func(t *testing.T) {
			src := &unobservedFake{fakeSource: fakeSource{obs: monitoredDB(), ok: true}}
			unregister := RegisterSource(wrap.fn(src))
			defer unregister()

			var mu sync.Mutex
			var got []Event
			tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
			d := newReasonDetector()
			t0 := time.Unix(1780272000, 0).UTC()

			d.reconcile(tr, t0)
			src.mu.Lock()
			src.dropped = monitoredDB().Entities
			src.mu.Unlock()
			src.set(Observation{}, true)
			got = nil
			d.reconcile(tr, t0.Add(time.Minute))

			if _, ok := deletesByType(got)["db"]; ok {
				t.Fatal("a delete was emitted for the db the source can no longer read")
			}
		})
	}
}

// departureFake is a source reading a cache: what it stops listing aged
// out, not seen to leave.
type departureFake struct{ fakeSource }

func (*departureFake) DepartureReason(Entity) string { return ReasonAgedOut }

// A neighbour forgotten by the ARP cache must not read as having ended, also
// through the governance wrapper every probe source is registered with.
func TestDeleteReason_CacheSourceDropsAsAgedOut(t *testing.T) {
	for _, wrap := range []struct {
		name string
		fn   func(Source) Source
	}{
		{"bare", func(s Source) Source { return s }},
		{"with governance attributes", func(s Source) Source {
			return WithAttributes(s, map[string]any{"senhub.site": "lab"})
		}},
	} {
		t.Run(wrap.name, func(t *testing.T) {
			src := &departureFake{fakeSource{obs: monitoredDB(), ok: true}}
			unregister := RegisterSource(wrap.fn(src))
			defer unregister()

			var mu sync.Mutex
			var got []Event
			tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
			d := newReasonDetector()
			t0 := time.Unix(1780272000, 0).UTC()

			d.reconcile(tr, t0)
			src.set(Observation{}, true)
			got = nil
			d.reconcile(tr, t0.Add(time.Minute))

			del, ok := deletesByType(got)["db"]
			if !ok {
				t.Fatalf("no delete for the entity; got %d events", len(got))
			}
			if del.DeleteReason != ReasonAgedOut {
				t.Errorf("DeleteReason = %q, want %q", del.DeleteReason, ReasonAgedOut)
			}
		})
	}
}

// excludedFake is a source whose configuration stops reporting an entity it
// still observes, such as a route its probe filters.
type excludedFake struct{ fakeSource }

func (*excludedFake) DepartureReason(Entity) string { return ReasonExcludedByConfig }

// An entity the configuration stops reporting must not read as having ended.
func TestDeleteReason_ConfigExcludesIt_ExcludedByConfig(t *testing.T) {
	src := &excludedFake{fakeSource{obs: monitoredDB(), ok: true}}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	src.set(Observation{}, true)
	got = nil
	d.reconcile(tr, t0.Add(time.Minute))

	del, ok := deletesByType(got)["db"]
	if !ok {
		t.Fatalf("no delete for the entity; got %d events", len(got))
	}
	if del.DeleteReason != ReasonExcludedByConfig {
		t.Errorf("DeleteReason = %q, want %q", del.DeleteReason, ReasonExcludedByConfig)
	}
}

// silentDeviceView is the snmp_poll view of one monitored switch: the device,
// its six interfaces, one interface address, and the relations that anchor
// them (the agent's service.instance monitors the device; the device owns the
// interfaces; the address is bound to Et0/3).
func silentDeviceView() (Observation, []Entity) {
	devID := map[string]any{"network.device.id": "mac:AA-BB-CC-00-02-00"}
	entities := []Entity{{Type: "network.device", ID: devID}}
	relations := []Relation{{
		Type:     "monitors",
		FromType: "service.instance",
		FromID:   map[string]any{"service.instance.id": "agent-7f3a"},
		ToType:   "network.device",
		ToID:     devID,
	}}
	for i := 0; i < 6; i++ {
		ifID := map[string]any{
			"network.device.id":      devID["network.device.id"],
			"network.interface.name": fmt.Sprintf("Et0/%d", i),
		}
		entities = append(entities, Entity{Type: "network.interface", ID: ifID})
		relations = append(relations, Relation{
			Type:     "has_interface",
			FromType: "network.device",
			FromID:   devID,
			ToType:   "network.interface",
			ToID:     ifID,
		})
	}
	addrID := map[string]any{"network.address": "192.0.2.174"}
	et03ID := map[string]any{
		"network.device.id":      devID["network.device.id"],
		"network.interface.name": "Et0/3",
	}
	entities = append(entities, Entity{Type: "network.address", ID: addrID})
	relations = append(relations, Relation{
		Type:     "bound_to",
		FromType: "network.address",
		FromID:   addrID,
		ToType:   "network.interface",
		ToID:     et03ID,
	})
	return Observation{Entities: entities, Relations: relations}, entities
}

// isSilentDeviceType reports whether an entity belongs to the silent-device
// view's types.
func isSilentDeviceType(typ string) bool {
	return typ == "network.device" || typ == "network.interface" || typ == "network.address"
}

// silentDeviceKeys builds the identity-key set of the view's entities.
func silentDeviceKeys(entities []Entity) map[string]bool {
	keys := map[string]bool{}
	for _, e := range entities {
		keys[entityKey(e.Type, e.ID)] = true
	}
	return keys
}

// goSilent makes an unobservedFake answer ok=true with an empty view and
// report the view's entities as dropped — snmp_poll after three sweeps of a
// device that stopped answering.
func goSilent(src *unobservedFake, entities []Entity) {
	src.mu.Lock()
	src.dropped = entities
	src.mu.Unlock()
	src.set(Observation{}, true)
}

// TestSilentDeviceIsNotDeleted_S9 reproduces the measured scenario: a device
// that stops answering its poller must not be deleted from the consumer's
// graph. The agent stops re-asserting its entities and emits no delete; Toise
// expires them at the announced interval (silent-producer cause).
func TestSilentDeviceIsNotDeleted_S9(t *testing.T) {
	view, entities := silentDeviceView()
	src := &unobservedFake{fakeSource: fakeSource{obs: view, ok: true}}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	mu.Lock()
	states := 0
	for _, ev := range got {
		if ev.Kind == EntityState && ev.Entity != nil && isSilentDeviceType(ev.Entity.Type) {
			states++
		}
	}
	mu.Unlock()
	if states < 8 {
		t.Fatalf("only %d state events for the device tree at t0, want at least 8", states)
	}

	goSilent(src, entities)
	keys := silentDeviceKeys(entities)

	for i := 1; i <= 40; i++ {
		got = nil
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		mu.Lock()
		for _, ev := range got {
			if ev.Kind == EntityDelete && ev.Entity != nil && isSilentDeviceType(ev.Entity.Type) {
				mu.Unlock()
				t.Fatalf("EntityDelete for %s at t0+%dm: a silent device must not be deleted",
					ev.Entity.Type, i)
			}
			if ev.Kind == EntityState && ev.Entity != nil && keys[entityKey(ev.Entity.Type, ev.Entity.ID)] {
				mu.Unlock()
				t.Fatalf("state re-published for a silent device entity at t0+%dm", i)
			}
		}
		mu.Unlock()
	}
}

// TestSilentDeviceReturningIsPublishedAgain: once the device answers again,
// the tracker (which had forgotten it) publishes its full state again — no
// delete was ever emitted in between.
func TestSilentDeviceReturningIsPublishedAgain(t *testing.T) {
	view, entities := silentDeviceView()
	src := &unobservedFake{fakeSource: fakeSource{obs: view, ok: true}}
	unregister := RegisterSource(src)
	defer unregister()

	var mu sync.Mutex
	var got []Event
	tr := NewTracker(func(ev Event) { mu.Lock(); got = append(got, ev); mu.Unlock() }, 0)
	d := newReasonDetector()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	goSilent(src, entities)

	for i := 1; i <= 5; i++ {
		got = nil
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		mu.Lock()
		for _, ev := range got {
			if ev.Kind == EntityDelete && ev.Entity != nil && isSilentDeviceType(ev.Entity.Type) {
				mu.Unlock()
				t.Fatalf("EntityDelete for %s during the silent period (t0+%dm)",
					ev.Entity.Type, i)
			}
		}
		mu.Unlock()
	}

	// The device answers again: the full view comes back.
	src.set(view, true)
	got = nil
	d.reconcile(tr, t0.Add(6*time.Minute))
	mu.Lock()
	republished := false
	for _, ev := range got {
		if ev.Kind == EntityState && ev.Entity != nil && ev.Entity.Type == "network.device" {
			republished = true
		}
	}
	mu.Unlock()
	if !republished {
		t.Fatal("no state event for the returning device: the tracker must republish it in full")
	}
}
