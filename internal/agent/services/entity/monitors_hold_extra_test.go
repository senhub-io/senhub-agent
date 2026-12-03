package entity

import (
	"testing"
	"time"
)

func TestMonitorsHold_CleanShutdownKeepsTheSavedClock(t *testing.T) {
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
	a.reconcile(trA, t0.Add(time.Minute))
	a.saveMonitorsHold() // clean save: lastOK = t0+1m
	unA()

	logB := &eventLog{}
	trB := NewTracker(logB.add, 0)
	b := newReasonDetector()
	srcB := &fakeSource{obs: Observation{}, ok: true}
	unB := RegisterSource(srcB)
	defer unB()
	start := t0.Add(5 * time.Minute)

	b.reconcile(trB, start.Add(2*time.Minute)) // t0+7m
	svc := findEntity(logB.take(), TypeServiceInstance)
	if svc == nil {
		t.Fatal("t0+7m: service.instance not published")
	}
	if !hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("t0+7m: monitors edge not listed before the saved deadline")
	}

	b.reconcile(trB, start.Add(3*time.Minute)) // t0+8m = deadline
	svc = findEntity(logB.take(), TypeServiceInstance)
	if svc == nil {
		t.Fatal("t0+8m: service.instance not published")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("t0+8m: monitors edge still listed at the saved deadline (clock was re-anchored)")
	}
}

func TestMonitorsHold_CrashBoundsTheClockFromTheRestart(t *testing.T) {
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
	a.reconcile(trA, t0.Add(time.Minute))
	// No shutdown save: only the structural write at the add, lastOK = t0.
	unA()

	logB := &eventLog{}
	trB := NewTracker(logB.add, 0)
	b := newReasonDetector()
	srcB := &fakeSource{obs: Observation{}, ok: true}
	unB := RegisterSource(srcB)
	defer unB()
	start := t0.Add(5 * time.Minute)

	b.reconcile(trB, start) // the restart: the clock is re-anchored here
	logB.take()
	b.reconcile(trB, start.Add(6*time.Minute)) // t0+11m
	svc := findEntity(logB.take(), TypeServiceInstance)
	if svc == nil {
		t.Fatal("t0+11m: service.instance not published")
	}
	if !hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("t0+11m: monitors edge not listed before the re-anchored deadline")
	}

	b.reconcile(trB, start.Add(7*time.Minute)) // t0+12m = deadline
	svc = findEntity(logB.take(), TypeServiceInstance)
	if svc == nil {
		t.Fatal("t0+12m: service.instance not published")
	}
	if hasRelationship(svc, RelMonitors, "db") {
		t.Fatal("t0+12m: monitors edge still listed at the re-anchored deadline")
	}
}

func TestMonitorsHold_AnotherSourceListingTheTargetDoesNotCutTheHold(t *testing.T) {
	log := &eventLog{}
	tr := NewTracker(log.add, 0)
	d := newReasonDetector()
	srcA := &unobservingSource{fakeSource: fakeSource{obs: monitoredByAgent(), ok: true}}
	unA := RegisterSource(srcA)
	defer unA()
	srcB := &fakeSource{obs: monitoredDB(), ok: true}
	unB := RegisterSource(srcB)
	defer unB()
	t0 := time.Unix(1780272000, 0).UTC()

	d.reconcile(tr, t0)
	log.take()

	srcA.set(Observation{}, true)
	srcA.unobserved = []Entity{dbTarget()}

	for i := 1; i <= 6; i++ {
		d.reconcile(tr, t0.Add(time.Duration(i)*time.Minute))
		svc := findEntity(log.take(), TypeServiceInstance)
		if svc == nil {
			t.Fatalf("t0+%dm: service.instance not published", i)
		}
		if !hasRelationship(svc, RelMonitors, "db") {
			t.Fatalf("t0+%dm: monitors edge not held although another source still lists the target", i)
		}
	}
}

func TestMonitorsHold_ReturnFromHoldIsWritten(t *testing.T) {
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

	d.reconcile(tr, t0) // listed: only the structural write
	log.take()
	if d.hold.writes != 1 {
		t.Fatalf("writes = %d after the add, want 1", d.hold.writes)
	}

	src.set(Observation{}, true)
	src.unobserved = []Entity{dbTarget()}
	d.reconcile(tr, t0.Add(time.Minute)) // silence: held, persisted
	log.take()
	if d.hold.writes != 2 {
		t.Fatalf("writes = %d after the hold transition, want 2", d.hold.writes)
	}

	src.set(monitoredByAgent(), true)
	d.reconcile(tr, t0.Add(2*time.Minute)) // return: held -> live, persisted
	log.take()
	if d.hold.writes != 3 {
		t.Fatalf("writes = %d after the return, want 3", d.hold.writes)
	}

	d.reconcile(tr, t0.Add(3*time.Minute))
	log.take()
	if d.hold.writes != 3 {
		t.Fatalf("writes = %d after a live cycle, want 3", d.hold.writes)
	}
}
