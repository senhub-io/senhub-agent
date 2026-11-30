package snmppoll

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestWalkFailuresSnapshotListsEveryTable(t *testing.T) {
	var w walkFailures
	snap := w.snapshot()
	if len(snap) != len(walkTables) {
		t.Fatalf("snapshot has %d tables, want %d", len(snap), len(walkTables))
	}
	for _, table := range walkTables {
		if got, ok := snap[table]; !ok || got != 0 {
			t.Errorf("table %q: got (%d, %v), want (0, true)", table, got, ok)
		}
	}
}

func TestWalkFailuresCounts(t *testing.T) {
	var w walkFailures
	w.add("lldp")
	w.add("lldp")
	w.add("cdp")

	snap := w.snapshot()
	if got := snap["lldp"]; got != 2 {
		t.Errorf("lldp: got %d, want 2", got)
	}
	if got := snap["cdp"]; got != 1 {
		t.Errorf("cdp: got %d, want 1", got)
	}
	if got := snap["routes"]; got != 0 {
		t.Errorf("routes: got %d, want 0", got)
	}
}

func TestWalkFailuresConcurrent(t *testing.T) {
	var w walkFailures
	const goroutines = 50

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			w.add("arp")
		}()
	}
	wg.Wait()

	snap := w.snapshot()
	if got := snap["arp"]; got != goroutines {
		t.Errorf("arp: got %d, want %d", got, goroutines)
	}
}

func TestMaybeSweep_CountsAFailedCDPWalk(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
		ifName:         {{OID: ifName + ".1", Value: []byte("Gi0/1")}},
	}}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }

	s.maybeSweep(walkFailing{fakeClient: fc, base: cdpCacheEntry}, now)

	got := s.WalkFailures()
	if got["cdp"] != 1 {
		t.Fatalf("cdp walk failures = %d, want 1 (all: %v)", got["cdp"], got)
	}
	if got["lldp"] != 0 {
		t.Errorf("lldp walk failures = %d, want 0", got["lldp"])
	}
}

func TestMaybeSweep_CountsAFailedInterfaceWalkThatIsHeld(t *testing.T) {
	binds := []snmpRawBind{}
	for i := 1; i <= 6; i++ {
		binds = append(binds, snmpRawBind{OID: fmt.Sprintf("%s.%d", ifName, i), Value: []byte(fmt.Sprintf("Gi0/%d", i))})
	}
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
		ifName:         binds,
	}}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }
	s.maybeSweep(fc, now)
	now = now.Add(10 * time.Minute)
	s.maybeSweep(walkFailing{fakeClient: fc, base: ifName}, now)
	if got := s.WalkFailures()["ifmib"]; got != 1 {
		t.Fatalf("a failed interface walk that holds the sweep must be counted once, got %d", got)
	}
}
