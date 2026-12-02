package snmppoll

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

func TestIfTableCollapsed(t *testing.T) {
	err := errors.New("walk failed")
	cases := []struct {
		name     string
		prev     int
		rows     int
		walkErr  error
		expected bool
	}{
		{"no previous, no rows", 0, 0, nil, false},
		{"tiny previous table", 3, 0, nil, false},
		{"half plus lost", 10, 4, nil, true},
		{"exactly half", 10, 5, nil, false},
		{"walk error", 10, 10, err, true},
		{"walk error, tiny previous", 2, 0, err, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ifTableCollapsed(tc.prev, tc.rows, tc.walkErr)
			if got != tc.expected {
				t.Fatalf("ifTableCollapsed(%d, %d, %v) = %v, want %v",
					tc.prev, tc.rows, tc.walkErr, got, tc.expected)
			}
		})
	}
}

func ifTableWalkResult(n int) map[string][]snmpRawBind {
	ifEntries := make([]snmpRawBind, n)
	for i := 0; i < n; i++ {
		ifEntries[i] = snmpRawBind{
			OID:   ifName + "." + itoa(i+1),
			Value: []byte("Gi0/" + itoa(i+1)),
		}
	}
	return map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
		ifName:         ifEntries,
	}
}

func countInterfaces(t *testing.T, s *snmpEntitySource) int {
	t.Helper()
	obs, _ := s.Observe()
	count := 0
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkInterface {
			count++
		}
	}
	return count
}

func TestMaybeSweep_HoldsACollapsedInterfaceTableOnce(t *testing.T) {
	fc := &fakeClient{walkRawResult: ifTableWalkResult(6)}
	truncated := &fakeClient{walkRawResult: ifTableWalkResult(1)}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }

	s.maybeSweep(fc, now)
	if got := countInterfaces(t, s); got != 6 {
		t.Fatalf("first sweep: got %d interfaces, want 6", got)
	}

	now = now.Add(10 * time.Minute)
	s.maybeSweep(truncated, now)
	if got := countInterfaces(t, s); got != 6 {
		t.Fatalf("after collapsed read: got %d interfaces, want 6", got)
	}
	if unobserved := s.Unobserved(); len(unobserved) != 0 {
		t.Fatalf("held sweep reported %d unobserved entities, want 0", len(unobserved))
	}

	now = now.Add(10 * time.Minute)
	s.maybeSweep(truncated, now)
	if got := countInterfaces(t, s); got != 1 {
		t.Fatalf("after repeated collapsed read: got %d interfaces, want 1", got)
	}
}

func TestMaybeSweep_HoldsAFailedInterfaceWalkOnce(t *testing.T) {
	fc := &fakeClient{walkRawResult: ifTableWalkResult(6)}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }

	s.maybeSweep(fc, now)
	if got := countInterfaces(t, s); got != 6 {
		t.Fatalf("first sweep: got %d interfaces, want 6", got)
	}

	now = now.Add(10 * time.Minute)
	s.maybeSweep(walkFailing{fakeClient: fc, base: ifName}, now)
	if got := countInterfaces(t, s); got != 6 {
		t.Fatalf("after failed walk: got %d interfaces, want 6", got)
	}
	if unobserved := s.Unobserved(); len(unobserved) != 0 {
		t.Fatalf("held sweep reported %d unobserved entities, want 0", len(unobserved))
	}

	now = now.Add(10 * time.Minute)
	s.maybeSweep(walkFailing{fakeClient: fc, base: ifName}, now)
	if got := countInterfaces(t, s); got != 0 {
		t.Fatalf("after repeated failed walk: got %d interfaces, want 0", got)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestRetainRecentlySeen_HoldsACollapsedInterfaceTableOnce(t *testing.T) {
	cfg := &config{Target: "192.0.2.10"}
	p := &snmppollProbe{cfg: cfg, entitySource: newEntitySource(cfg, testLogger(t))}
	withPorts := func(n int) entity.Observation {
		obs := entity.Observation{Entities: []entity.Entity{{Type: entityTypeNetworkDevice, ID: map[string]any{idKeyNetworkDevice: "name:sw2"}}}}
		for i := 1; i <= n; i++ {
			obs.Entities = append(obs.Entities, entity.Entity{Type: entityTypeNetworkInterface,
				ID: map[string]any{idKeyNetworkDevice: "name:sw2", idKeyInterfaceName: fmt.Sprintf("Gi0/%d", i)}})
		}
		return obs
	}
	ports := func(obs entity.Observation) int { return countInterfaceEntities(obs) }

	if got := ports(p.retainRecentlySeen(map[string]discoveredTopologyResult{"name:sw2": {obs: withPorts(8)}})); got != 8 {
		t.Fatalf("first run: %d ports, want 8", got)
	}
	if got := ports(p.retainRecentlySeen(map[string]discoveredTopologyResult{"name:sw2": {obs: withPorts(1)}})); got != 8 {
		t.Fatalf("a collapsed table must be held once: %d ports, want 8", got)
	}
	if got := ports(p.retainRecentlySeen(map[string]discoveredTopologyResult{"name:sw2": {obs: withPorts(1)}})); got != 1 {
		t.Fatalf("the same read twice is real: %d ports, want 1", got)
	}
}

// walkRecorder records the order of the table walks of a sweep.
type walkRecorder struct {
	*fakeClient
	order []string
}

func (w *walkRecorder) WalkRaw(base string) ([]snmpRawBind, error) {
	w.order = append(w.order, base)
	return w.fakeClient.WalkRaw(base)
}

// TestSweep_ReadsTheInventoryBeforeTheLargeTables checks the interface and
// address tables are read before LLDP, CDP and the routing table, so a
// sweep that spends its budget on a large table keeps the interfaces.
func TestSweep_ReadsTheInventoryBeforeTheLargeTables(t *testing.T) {
	rec := &walkRecorder{fakeClient: &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
		ifName:         {{OID: ifName + ".1", Value: []byte("Gi0/1")}},
	}}}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	s.sweep(rec, time.Unix(1780272000, 0))

	pos := func(base string) int {
		for i, b := range rec.order {
			if b == base {
				return i
			}
		}
		t.Fatalf("%s was not walked; order: %v", base, rec.order)
		return -1
	}
	for _, late := range []string{lldpLocBase, cdpCacheEntry, ipCidrRouteEntry} {
		if pos(ifName) > pos(late) {
			t.Errorf("ifName walked after %s; order: %v", late, rec.order)
		}
	}
	if pos(oidSysNameBase) > pos(ifName) {
		t.Errorf("a small read must come before the interface table; order: %v", rec.order)
	}
}
