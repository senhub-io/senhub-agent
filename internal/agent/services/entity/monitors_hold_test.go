package entity

import (
	"testing"
	"time"
)

// Monitors-edge hold. A target going silent must not read, on the consumer,
// as the agent no longer monitoring it: the monitors edge stays listed on
// the agent's service.instance until the consumer has expired the target
// itself, then it disappears silently. Each test drives one path.

// unobservingSource is a fakeSource that can report entities it stopped
// being able to observe, once, like UnobservedSource sources do.
type unobservingSource struct {
	fakeSource
	unobserved []Entity
}

func (u *unobservingSource) Unobserved() []Entity {
	e := u.unobserved
	u.unobserved = nil
	return e
}

func monitorsEdgeKey() string {
	return edgeKey(Relation{
		FromType: TypeServiceInstance,
		FromID:   map[string]any{"service.instance.id": holdAgentID},
		ToType:   "db",
		ToID:     dbTargetID,
	})
}

func hasDBDelete(events []Event) bool {
	for _, ev := range events {
		if ev.Kind == EntityDelete && ev.Entity != nil && ev.Entity.Type == "db" {
			return true
		}
	}
	return false
}

func TestMonitorsHold_SilenceToExpiry(t *testing.T) {
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	src := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unregister := RegisterSource(src)
	defer unregister()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	all := log.take()
	svc := findEntity(all, TypeServiceInstance)
	if svc == nil || !hasRelationship(svc, RelMonitors, "db") {
		t.Fatalf("t0: monitors edge not listed (svc=%+v)", svc)
	}

	// The source goes silent on the db: ok=true, db absent, reported
	// unobserved once.
	src.set(Observation{}, true)
	src.unobserved = []Entity{dbTarget()}

	// announced = 6m (1m tick x livenessSlackFactor 6), deadline = t0+7m.
	for i := 1; i <= 6; i++ {
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		events := log.take()
		all = append(all, events...)
		svc := findEntity(events, TypeServiceInstance)
		if svc == nil {
			t.Fatalf("t0+%dm: service.instance not published", i)
		}
		if !hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("t0+%dm: monitors edge dropped before the deadline", i)
		}
	}
	d.reconcile(tr, t0.Add(7*time.Minute))
	events := log.take()
	all = append(all, events...)
	svc = findEntity(events, TypeServiceInstance)
	if svc == nil {
		t.Fatal("service.instance not published after the deadline")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("monitors edge still listed on the deadline cycle")
	}
	if hasDBDelete(all) {
		t.Fatal("an EntityDelete was published for the silently-expired db")
	}
}

func TestMonitorsHold_ReturnBeforeDeadline(t *testing.T) {
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	src := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unregister := RegisterSource(src)
	defer unregister()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	src.set(Observation{}, true)
	src.unobserved = []Entity{dbTarget()}
	for i := 1; i <= 3; i++ {
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		svc := findEntity(log.take(), TypeServiceInstance)
		if svc == nil || !hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("t0+%dm: monitors edge not held during the silence", i)
		}
	}

	src.set(monitoredByAgent(), true)
	d.reconcile(tr, t0.Add(4*time.Minute))
	svc := findEntity(log.take(), TypeServiceInstance)
	if svc == nil || !hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("monitors edge lost on the target's return")
	}
	rec := d.hold.records[monitorsEdgeKey()]
	if rec == nil {
		t.Fatal("hold record dropped on the target's return")
	}
	if rec.held {
		t.Fatal("record still held after the target answered again")
	}
}

func TestMonitorsHold_UnregisteredSourceIsNotHeld(t *testing.T) {
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	src := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unregister := RegisterSource(src)
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	log.take()
	unregister()

	d.reconcile(tr, t0.Add(time.Minute))
	events := log.take()
	svc := findEntity(events, TypeServiceInstance)
	if svc == nil {
		t.Fatal("service.instance not published")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("monitors edge held after the source was unregistered")
	}
	if !hasDBDelete(events) {
		t.Fatal("the db did not retire as unmonitored (no delete)")
	}
}

func TestMonitorsHold_TerminatedTargetIsNotHeld(t *testing.T) {
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	src := &fakeSource{obs: monitoredByAgent(), ok: true}
	unregister := RegisterSource(src)
	defer unregister()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	log.take()
	// The source answers ok=true and simply no longer lists the db.
	src.set(Observation{}, true)
	d.reconcile(tr, t0.Add(time.Minute))
	events := log.take()
	svc := findEntity(events, TypeServiceInstance)
	if svc == nil {
		t.Fatal("service.instance not published")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("monitors edge held although the source dropped the target")
	}
	if !hasDBDelete(events) {
		t.Fatal("the db was not deleted as terminated")
	}
}

func TestMonitorsHold_RestartWithinDeadline(t *testing.T) {
	dir := t.TempDir()
	EnableRekeyMarkers(dir, nil)
	t.Cleanup(func() { EnableRekeyMarkers("", nil) })
	t0 := time.Unix(1780272000, 0).UTC()

	logA := &eventLog{}
	trA := NewTracker(logA.add, 0)
	a := newReasonDetector()
	srcA := &fakeSource{obs: monitoredByAgent(), ok: true}
	unA := RegisterSource(srcA)
	a.reconcile(trA, t0)
	a.saveMonitorsHold()
	unA()

	logB := &eventLog{}
	trB := NewTracker(logB.add, 0)
	b := newReasonDetector()
	srcB := &fakeSource{obs: monitoredByAgent(), ok: false}
	unB := RegisterSource(srcB)
	defer unB()
	t1 := t0.Add(time.Minute)

	for i := 0; i <= 3; i++ {
		b.reconcile(trB, t1.Add(time.Duration(i)*time.Minute))
		svc := findEntity(logB.take(), TypeServiceInstance)
		if i < startupHoldTicks {
			if svc != nil {
				t.Fatalf("cycle %d: service.instance sent during the startup hold", i)
			}
			continue
		}
		if svc == nil {
			t.Fatalf("cycle %d: service.instance not sent after the startup hold", i)
		}
		if !hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("cycle %d: monitors edge not carried across the restart", i)
		}
	}
}

func TestMonitorsHold_RestartWithUnreachableTarget(t *testing.T) {
	dir := t.TempDir()
	EnableRekeyMarkers(dir, nil)
	t.Cleanup(func() { EnableRekeyMarkers("", nil) })
	t0 := time.Unix(1780272000, 0).UTC()

	logA := &eventLog{}
	trA := NewTracker(logA.add, 0)
	a := newReasonDetector()
	srcA := &fakeSource{obs: monitoredByAgent(), ok: true}
	unA := RegisterSource(srcA)
	a.reconcile(trA, t0)
	a.saveMonitorsHold()
	unA()

	logB := &eventLog{}
	trB := NewTracker(logB.add, 0)
	b := newReasonDetector()
	srcB := &fakeSource{obs: Observation{}, ok: true}
	unB := RegisterSource(srcB)
	defer unB()
	t1 := t0.Add(time.Minute)

	// A's clean shutdown saved lastOK = t0: the deadline is t0+6m+1m, not
	// re-anchored at B's start.
	for i := 0; i <= 5; i++ {
		b.reconcile(trB, t1.Add(time.Duration(i)*time.Minute))
		svc := findEntity(logB.take(), TypeServiceInstance)
		if svc == nil {
			t.Fatalf("cycle %d: service.instance not published", i)
		}
		if !hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("cycle %d: restored monitors edge dropped before its deadline", i)
		}
	}
	b.reconcile(trB, t1.Add(6*time.Minute))
	svc := findEntity(logB.take(), TypeServiceInstance)
	if svc == nil {
		t.Fatal("service.instance not published")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("restored monitors edge kept past its deadline")
	}
}

func TestMonitorsHold_RestartAfterDeadline(t *testing.T) {
	dir := t.TempDir()
	EnableRekeyMarkers(dir, nil)
	t.Cleanup(func() { EnableRekeyMarkers("", nil) })
	t0 := time.Unix(1780272000, 0).UTC()

	logA := &eventLog{}
	trA := NewTracker(logA.add, 0)
	a := newReasonDetector()
	srcA := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unA := RegisterSource(srcA)
	a.reconcile(trA, t0)
	srcA.set(Observation{}, true)
	srcA.unobserved = []Entity{dbTarget()}
	a.reconcile(trA, t0.Add(time.Minute)) // the record is held at save time
	a.saveMonitorsHold()
	unA()

	logB := &eventLog{}
	trB := NewTracker(logB.add, 0)
	b := newReasonDetector()
	srcB := &fakeSource{obs: Observation{}, ok: true}
	unB := RegisterSource(srcB)
	defer unB()
	ts := t0.Add(10 * time.Minute)

	for i := 0; i < 2; i++ {
		b.reconcile(trB, ts.Add(time.Duration(i)*time.Minute))
		svc := findEntity(logB.take(), TypeServiceInstance)
		if svc == nil {
			t.Fatalf("cycle %d: service.instance not published", i)
		}
		if hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("cycle %d: monitors edge listed although the deadline was past at load", i)
		}
	}
	if len(b.hold.records) != 0 {
		t.Fatalf("records loaded although past their deadline: %d", len(b.hold.records))
	}
}

func TestMonitorsHold_Footprint(t *testing.T) {
	dir := t.TempDir()
	EnableRekeyMarkers(dir, nil)
	t.Cleanup(func() { EnableRekeyMarkers("", nil) })
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	src := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unregister := RegisterSource(src)
	defer unregister()
	t0 := time.Unix(1780272000, 0).UTC()

	for i := 0; i < 10; i++ {
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		log.take()
	}
	if d.hold == nil || d.hold.writes != 1 {
		t.Fatalf("writes = %d after 10 live cycles, want 1 (only the add)", d.hold.writes)
	}

	src.set(Observation{}, true)
	src.unobserved = []Entity{dbTarget()}
	d.reconcile(tr, t0.Add(10*time.Minute))
	log.take()
	if d.hold.writes != 2 {
		t.Fatalf("writes = %d after the hold transition, want 2", d.hold.writes)
	}
}
