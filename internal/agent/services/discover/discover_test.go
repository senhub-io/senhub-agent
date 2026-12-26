package discover

import (
	"reflect"
	"testing"
)

func testCatalog() Catalog {
	return NewCatalog([]CatalogEntry{
		{Type: "mysql", DefaultPorts: []uint32{3306}, NeedsCredentials: true},
		{Type: "redis", DefaultPorts: []uint32{6379}},
		{Type: "custom", DefaultPorts: []uint32{50000}},
	})
}

func TestClassify(t *testing.T) {
	cat := testCatalog()
	tests := []struct {
		name          string
		listeners     []Listener
		applied       []ProbeTarget
		wantStatus    Status
		wantReason    string
		wantProbeType string
		wantCount     int
	}{
		{
			name: "unknown when process hidden even if probe targets port",
			listeners: []Listener{
				{Port: 3306, Transport: "tcp", ProcessVisible: false},
			},
			applied:    []ProbeTarget{{Type: "mysql", Ports: []uint32{3306}}},
			wantStatus: StatusUnknown,
			wantReason: "process not visible, insufficient privilege to read it",
			wantCount:  0,
		},
		{
			name: "not in catalog not counted as uncovered",
			listeners: []Listener{
				{Program: "foo", Port: 12345, Transport: "tcp", ProcessVisible: true},
			},
			wantStatus: StatusNotInCatalog,
			wantReason: "no probe exists in the catalog for this service",
			wantCount:  0,
		},
		{
			name: "covered when applied probe targets port",
			listeners: []Listener{
				{Program: "mysqld", Port: 3306, Transport: "tcp", ProcessVisible: true},
			},
			applied:       []ProbeTarget{{Type: "mysql", Ports: []uint32{3306}}},
			wantStatus:    StatusCovered,
			wantReason:    "a probe targets this service",
			wantProbeType: "mysql",
			wantCount:     0,
		},
		{
			name: "uncovered needs credentials",
			listeners: []Listener{
				{Program: "mysqld", Port: 3306, Transport: "tcp", ProcessVisible: true},
			},
			wantStatus:    StatusUncovered,
			wantReason:    "not monitored, needs an account and password",
			wantProbeType: "mysql",
			wantCount:     1,
		},
		{
			name: "uncovered no probe configured",
			listeners: []Listener{
				{Program: "redis-server", Port: 6379, Transport: "tcp", ProcessVisible: true},
			},
			wantStatus:    StatusUncovered,
			wantReason:    "not monitored, no probe is configured",
			wantProbeType: "redis",
			wantCount:     1,
		},
		{
			name: "right type but wrong port does not cover",
			listeners: []Listener{
				{Program: "mysqld", Port: 3306, Transport: "tcp", ProcessVisible: true},
			},
			applied:       []ProbeTarget{{Type: "mysql", Ports: []uint32{3307}}},
			wantStatus:    StatusUncovered,
			wantReason:    "not monitored, needs an account and password",
			wantProbeType: "mysql",
			wantCount:     1,
		},
		{
			// A recognized service on a dynamic/high port (for example a named
			// SQL Server instance) must still count: the exclusion is by
			// catalog knowledge, not by port number.
			name: "recognized service on a dynamic port is counted",
			listeners: []Listener{
				{Program: "customd", Port: 50000, Transport: "tcp", ProcessVisible: true},
			},
			wantStatus:    StatusUncovered,
			wantReason:    "not monitored, no probe is configured",
			wantProbeType: "custom",
			wantCount:     1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rep := Classify(tt.listeners, tt.applied, cat, NewLocalHost("", "", nil))
			if len(rep.Verdicts) != 1 {
				t.Fatalf("got %d verdicts, want 1", len(rep.Verdicts))
			}
			v := rep.Verdicts[0]
			if v.Status != tt.wantStatus {
				t.Errorf("Status = %q, want %q", v.Status, tt.wantStatus)
			}
			if v.Reason != tt.wantReason {
				t.Errorf("Reason = %q, want %q", v.Reason, tt.wantReason)
			}
			if v.ProbeType != tt.wantProbeType {
				t.Errorf("ProbeType = %q, want %q", v.ProbeType, tt.wantProbeType)
			}
			if rep.UncoveredCount != tt.wantCount {
				t.Errorf("UncoveredCount = %d, want %d", rep.UncoveredCount, tt.wantCount)
			}
		})
	}
}

func TestClassifyOrdering(t *testing.T) {
	cat := testCatalog()
	listeners := []Listener{
		{Program: "zzd", Port: 6379, Transport: "tcp", ProcessVisible: true},
		{Program: "aad", Port: 6379, Transport: "tcp", ProcessVisible: true},
		{Program: "mid", Port: 6379, Transport: "udp", ProcessVisible: true},
		{Program: "low", Port: 3306, Transport: "tcp", ProcessVisible: true},
	}
	rep := Classify(listeners, nil, cat, NewLocalHost("", "", nil))
	got := make([]Verdict, len(rep.Verdicts))
	copy(got, rep.Verdicts)
	want := []Verdict{
		{Program: "low", Port: 3306, Transport: "tcp", Status: StatusUncovered, Reason: "not monitored, needs an account and password", ProbeType: "mysql"},
		{Program: "aad", Port: 6379, Transport: "tcp", Status: StatusUncovered, Reason: "not monitored, no probe is configured", ProbeType: "redis"},
		{Program: "zzd", Port: 6379, Transport: "tcp", Status: StatusUncovered, Reason: "not monitored, no probe is configured", ProbeType: "redis"},
		{Program: "mid", Port: 6379, Transport: "udp", Status: StatusUncovered, Reason: "not monitored, no probe is configured", ProbeType: "redis"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ordering mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestTypesForPort(t *testing.T) {
	cat := NewCatalog([]CatalogEntry{
		{Type: "b", DefaultPorts: []uint32{80}},
		{Type: "a", DefaultPorts: []uint32{80, 443}},
	})
	if got := cat.TypesForPort(80); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("TypesForPort(80) = %v, want [a b]", got)
	}
	if got := cat.TypesForPort(9999); len(got) != 0 {
		t.Errorf("TypesForPort(9999) = %v, want empty", got)
	}
}

func TestClassifyStatusOrder(t *testing.T) {
	cat := testCatalog()
	listeners := []Listener{
		{Program: "cov", Port: 3306, Transport: "tcp", ProcessVisible: true},
		{Program: "unk", Port: 6379, Transport: "tcp", ProcessVisible: false},
		{Program: "notcat", Port: 1, Transport: "tcp", ProcessVisible: true},
		{Program: "unc", Port: 6379, Transport: "udp", ProcessVisible: true},
	}
	applied := []ProbeTarget{{Type: "mysql", Ports: []uint32{3306}}}
	rep := Classify(listeners, applied, cat, NewLocalHost("", "", nil))
	var order []Status
	for _, v := range rep.Verdicts {
		order = append(order, v.Status)
	}
	want := []Status{StatusUncovered, StatusUnknown, StatusCovered, StatusNotInCatalog}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("status order = %v, want %v", order, want)
	}
}

// TestClassifyRemoteProbeLeavesLocalUncovered verifies that a mysql probe
// targeting a remote machine does not cover the local mysql listener.
// Regression test: the old code ignored the probe target and reported
// StatusCovered.
func TestClassifyRemoteProbeLeavesLocalUncovered(t *testing.T) {
	lh := NewLocalHost("testhost", "", []string{"192.168.0.2"})
	listeners := []Listener{{Port: 3306, Transport: "tcp", ProcessVisible: true}}
	applied := []ProbeTarget{{Type: "mysql", Hosts: []string{"203.0.113.9"}, TargetConfigured: true, Ports: []uint32{3306}}}

	rep := Classify(listeners, applied, testCatalog(), lh)

	if len(rep.Verdicts) != 1 {
		t.Fatalf("verdict count: got %d, want 1", len(rep.Verdicts))
	}
	if rep.Verdicts[0].Status == StatusCovered {
		t.Fatalf("status: got %v, want anything but %v (remote probe must not cover local listener)", StatusCovered, StatusCovered)
	}
	if rep.Verdicts[0].Status != StatusUncovered {
		t.Errorf("status: got %v, want %v", rep.Verdicts[0].Status, StatusUncovered)
	}
	if rep.UncoveredCount != 1 {
		t.Errorf("UncoveredCount: got %d, want 1", rep.UncoveredCount)
	}
}

// TestClassifyAppliedProbeOnNonDefaultPortCovers verifies that a locally
// applied mysql probe on a non-default port (3307) covers the service
// instead of falling back to not_in_catalog.
// Regression test: the old code ignored applied targets for ports missing
// from the catalog and returned StatusNotInCatalog.
func TestClassifyAppliedProbeOnNonDefaultPortCovers(t *testing.T) {
	lh := NewLocalHost("testhost", "", nil)
	listeners := []Listener{{Port: 3307, Transport: "tcp", ProcessVisible: true}}
	applied := []ProbeTarget{{Type: "mysql", Ports: []uint32{3307}}}

	rep := Classify(listeners, applied, testCatalog(), lh)

	if len(rep.Verdicts) != 1 {
		t.Fatalf("verdict count: got %d, want 1", len(rep.Verdicts))
	}
	if rep.Verdicts[0].Status != StatusCovered {
		t.Errorf("status: got %v, want %v", rep.Verdicts[0].Status, StatusCovered)
	}
	if rep.Verdicts[0].ProbeType != "mysql" {
		t.Errorf("probe type: got %q, want %q", rep.Verdicts[0].ProbeType, "mysql")
	}
	if rep.UncoveredCount != 0 {
		t.Errorf("UncoveredCount: got %d, want 0", rep.UncoveredCount)
	}
}

// TestClassifyCountsUnknown verifies that a socket whose owning process is
// not readable is counted as unknown, not as uncovered.
func TestClassifyCountsUnknown(t *testing.T) {
	listeners := []Listener{{Port: 3306, Transport: "tcp", ProcessVisible: false}}

	rep := Classify(listeners, nil, testCatalog(), NewLocalHost("", "", nil))

	if len(rep.Verdicts) != 1 {
		t.Fatalf("verdict count: got %d, want 1", len(rep.Verdicts))
	}
	if rep.Verdicts[0].Status != StatusUnknown {
		t.Errorf("status: got %v, want %v", rep.Verdicts[0].Status, StatusUnknown)
	}
	if rep.UnknownCount != 1 {
		t.Errorf("UnknownCount: got %d, want 1", rep.UnknownCount)
	}
	if rep.UncoveredCount != 0 {
		t.Errorf("UncoveredCount: got %d, want 0", rep.UncoveredCount)
	}
}

func TestClassifyUnparsableTargetIsUndecidedNotCovered(t *testing.T) {
	// A configured but unparsable target (no analyzable host) must never be
	// treated as local: it cannot be claimed to cover the local service.
	listeners := []Listener{{Port: 3306, Transport: "tcp", ProcessVisible: true}}
	applied := []ProbeTarget{{Type: "mysql", TargetConfigured: true, Hosts: nil, Ports: []uint32{3306}}}

	rep := Classify(listeners, applied, testCatalog(), NewLocalHost("testhost", "", nil))

	if len(rep.Verdicts) != 1 {
		t.Fatalf("expected 1 verdict, got %d", len(rep.Verdicts))
	}
	if rep.Verdicts[0].Status != StatusUncovered {
		t.Errorf("expected status %v, got %v", StatusUncovered, rep.Verdicts[0].Status)
	}
	if rep.UncoveredCount != 1 {
		t.Errorf("expected UncoveredCount 1, got %d", rep.UncoveredCount)
	}
}

func TestClassifyAllRemoteHostsNotCovered(t *testing.T) {
	// A probe whose configured hosts are ALL remote must not be reported as
	// covering the local service.
	lh := NewLocalHost("testhost", "", []string{"192.168.0.2"})
	listeners := []Listener{{Port: 3306, Transport: "tcp", ProcessVisible: true}}
	applied := []ProbeTarget{{Type: "mysql", TargetConfigured: true, Hosts: []string{"203.0.113.9", "198.51.100.7"}, Ports: []uint32{3306}}}

	rep := Classify(listeners, applied, testCatalog(), lh)

	if len(rep.Verdicts) != 1 {
		t.Fatalf("expected 1 verdict, got %d", len(rep.Verdicts))
	}
	if rep.Verdicts[0].Status != StatusUncovered {
		t.Errorf("expected status %v, got %v", StatusUncovered, rep.Verdicts[0].Status)
	}
	if rep.UncoveredCount != 1 {
		t.Errorf("expected UncoveredCount 1, got %d", rep.UncoveredCount)
	}
}
