package snmppoll

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/governance"
)

// TestApplyGovernance_StampsSelfDevice verifies the governance wiring: the
// single-target governance block and a matching discovery rule both land on the
// polled network.device entity.
func TestApplyGovernance_StampsSelfDevice(t *testing.T) {
	self := deviceIdentity{Serial: "SN1", VendorPEN: "9", MgmtIP: "10.0.12.5", SysName: "sw-par-01"}
	selfID := resolveDeviceID(self)
	obs := buildObservation(self, lldpTopology{}, nil, nil, nil, exactLLDPResolver)

	rules, err := governance.ParseRules([]any{
		map[string]any{
			"match":      map[string]any{"cidr": "10.0.12.0/24"},
			"governance": map[string]any{"location": map[string]any{"rack": "R12"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config{
		Governance: governance.Governance{OwnerTeam: "net-ops", Criticality: "high"},
		Discovery:  &discoveryConfig{GovernanceRules: rules},
	}
	applyGovernance(obs, cfg, self, selfID)

	var attrs map[string]any
	for i := range obs.Entities {
		if obs.Entities[i].Type == entityTypeNetworkDevice && obs.Entities[i].ID[idKeyNetworkDevice] == selfID {
			attrs = obs.Entities[i].Attributes
		}
	}
	if attrs == nil {
		t.Fatalf("self device %q not found in %+v", selfID, obs.Entities)
	}
	if attrs["entity.owner.team"] != "net-ops" || attrs["service.criticality"] != "high" ||
		attrs["entity.location.rack"] != "R12" {
		t.Errorf("governance not stamped on the self device: %v", attrs)
	}
}

func TestObserve_EmptyBeforeSweep(t *testing.T) {
	s := newEntitySource(&config{Target: "192.0.2.10"}, testLogger(t))
	obs, ok := s.Observe()
	if ok {
		t.Error("before the first successful sweep the observation must report ok=false")
	}
	if len(obs.Entities) != 0 || len(obs.Relations) != 0 {
		t.Errorf("expected empty before sweep, got %+v", obs)
	}
}

func TestBuildObservation_ConnectedTo(t *testing.T) {
	self := deviceIdentity{Serial: "FOC1", VendorPEN: "9", SysName: "core-sw"}
	topo := lldpTopology{
		Local: lldpLocal{Ports: map[string]string{"5": "Gi1/0/5"}}, // local port name for port num 5
		Neighbors: []lldpNeighbor{{
			LocalPortNum:     "5",
			ChassisIdSubtype: subtypeMacAddress,
			ChassisId:        []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
			PortIdSubtype:    portSubtypeIfName,
			PortId:           []byte("Gi0/1"),
			SysName:          "neigh",
		}},
	}
	obs := buildObservation(self, topo, nil, nil, nil, exactLLDPResolver)

	// Only the self device: the neighbour device and its port are referenced
	// by the edge, not emitted here — the neighbour's own poll emits them.
	if len(obs.Entities) != 1 {
		t.Fatalf("want 1 entity, got %d (%+v)", len(obs.Entities), obs.Entities)
	}
	if obs.Entities[0].ID[idKeyNetworkDevice] != "serial:9:FOC1" {
		t.Errorf("self id = %v", obs.Entities[0].ID)
	}
	if len(obs.Relations) != 1 {
		t.Fatalf("want 1 relation, got %d", len(obs.Relations))
	}
	r := obs.Relations[0]
	if r.Type != relConnectedTo ||
		r.FromType != entityTypeNetworkInterface || r.ToType != entityTypeNetworkInterface {
		t.Errorf("relation type/endpoints wrong: %+v", r)
	}
	if r.FromID[idKeyNetworkDevice] != "serial:9:FOC1" || r.FromID[idKeyInterfaceName] != "Gi1/0/5" {
		t.Errorf("local port = %v, want serial:9:FOC1 / Gi1/0/5", r.FromID)
	}
	if r.ToID[idKeyNetworkDevice] != "mac:AA-BB-CC-DD-EE-FF" || r.ToID[idKeyInterfaceName] != "Gi0/1" {
		t.Errorf("remote port = %v, want mac:AA-BB-CC-DD-EE-FF / Gi0/1", r.ToID)
	}
	if len(r.Attributes) != 0 {
		t.Errorf("connected_to should be a bare edge, got attrs %v", r.Attributes)
	}
}

func TestBuildObservation_ConnectedTo_Gating(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9"}
	// ifaces give the local port name via ifIndex == lldpLocPortNum.
	ifaces := []ifaceRow{{Index: "1", Name: "Gi0/1", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		{ // remote port is MAC-only → no phantom port, skip the link (point 7)
			LocalPortNum: "1", ChassisIdSubtype: subtypeMacAddress, ChassisId: []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06},
			PortIdSubtype: 3 /* macAddress */, PortId: []byte{0x0a, 0x0b}, SysName: "n1",
		},
		{ // local port unknown (no ifIndex 9, no LLDP loc port) → cannot anchor, skip
			LocalPortNum: "9", ChassisIdSubtype: subtypeMacAddress, ChassisId: []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66},
			PortIdSubtype: portSubtypeIfName, PortId: []byte("Gi0/2"), SysName: "n2",
		},
	}}
	obs := buildObservation(self, topo, nil, ifaces, nil, exactLLDPResolver)

	for _, r := range obs.Relations {
		if r.Type == relConnectedTo {
			t.Errorf("no connected_to expected (MAC-only remote + unanchored local), got %+v", r)
		}
	}
	// Neighbours are not built as devices: nothing anchors them, and the
	// anti-orphan guard dropped them on every cycle (#992).
	var devs int
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkDevice {
			devs++
		}
	}
	if devs != 1 {
		t.Errorf("device entities = %d, want 1 (self only)", devs)
	}
}

func TestBuildObservation_NoNeighbors(t *testing.T) {
	obs := buildObservation(deviceIdentity{Serial: "X", VendorPEN: "9"}, lldpTopology{}, nil, nil, nil, exactLLDPResolver)
	if len(obs.Entities) != 1 || len(obs.Relations) != 0 {
		t.Errorf("self-only expected, got %+v", obs)
	}
}

func TestBuildObservation_NoIdentity(t *testing.T) {
	obs := buildObservation(deviceIdentity{}, lldpTopology{}, nil, nil, nil, exactLLDPResolver)
	if len(obs.Entities) != 0 || len(obs.Relations) != 0 {
		t.Errorf("expected nothing when device unidentifiable, got %+v", obs)
	}
}

func TestBuildObservation_SkipsSelfLoop(t *testing.T) {
	// Keyed by its SNMP identity MAC; its own LLDP table shows it under its
	// LLDP chassis MAC, a different value.
	self := deviceIdentity{
		IdentityMAC: []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x00},
		ChassisMAC:  []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55},
	}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		{ChassisIdSubtype: subtypeMacAddress, ChassisId: []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}},
	}}
	obs := buildObservation(self, topo, nil, nil, nil, exactLLDPResolver)
	if len(obs.Entities) != 1 {
		t.Errorf("self only expected, got %+v", obs)
	}
	for _, r := range obs.Relations {
		if r.Type != entity.RelSameAs {
			t.Errorf("self-loop should be skipped, got %+v", r)
		}
	}
}

func TestBuildObservation_NetworkRoute(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9", MgmtIP: "10.0.0.1"}
	routes := []routeRow{
		{Destination: "10.20.0.0/16", NextHop: "10.0.0.254", Type: routeTypeRemote, Metric: 10},
		{Destination: "10.20.0.0/16", NextHop: "10.0.0.2", Type: routeTypeRemote},   // same dest, other next hop (ECMP) → its own route
		{Destination: "10.20.0.0/16", NextHop: "10.0.0.254", Type: routeTypeRemote}, // exact repeat → dropped
		{Destination: "0.0.0.0/0", NextHop: "10.0.0.254", Type: routeTypeRemote},    // default route
		{Destination: "10.30.0.0/16", NextHop: "0.0.0.0", Type: routeTypeRemote},    // unspecified next-hop → skip
		{Destination: "10.40.0.0/16", NextHop: "10.0.0.1", Type: routeTypeRemote},   // == self mgmt → skip
		{Destination: "10.50.0.0/16", NextHop: "10.0.0.9", Type: 3},                 // connected → next hop 0.0.0.0
		{Destination: "", NextHop: "10.0.0.7", Type: routeTypeRemote},               // unparseable index → skip
	}
	obs := buildObservation(self, lldpTopology{}, routes, nil, nil, exactLLDPResolver)

	// self device + 4 routes (10.20.0.0/16 via .254 and via .2, 0.0.0.0/0,
	// connected 10.50.0.0/16); private gateways get no address node
	if len(obs.Entities) != 5 {
		t.Fatalf("entities = %d (%+v)", len(obs.Entities), obs.Entities)
	}
	var routeEnts, hasRoute int
	for _, e := range obs.Entities {
		if e.Type != entityTypeNetworkRoute {
			continue
		}
		routeEnts++
		if e.ID[idKeyNetworkDevice] != "serial:9:S1" {
			t.Errorf("route owner = %v, want serial:9:S1", e.ID[idKeyNetworkDevice])
		}
		if e.ID[idKeyRouteDestination] == "10.20.0.0/16" && e.ID[attrNextHopIP] == "10.0.0.254" {
			if e.Attributes[attrRouteMetric] != int64(10) {
				t.Errorf("route 10.20.0.0/16 via 10.0.0.254 attrs = %+v", e.Attributes)
			}
		}
		if _, isAttr := e.Attributes[attrNextHopIP]; isAttr {
			t.Errorf("next_hop.ip is identity now, not an attribute: %+v", e)
		}
	}
	for _, r := range obs.Relations {
		if r.Type != relHasRoute {
			continue
		}
		hasRoute++
		if r.FromType != entityTypeNetworkDevice || r.FromID[idKeyNetworkDevice] != "serial:9:S1" ||
			r.ToType != entityTypeNetworkRoute {
			t.Errorf("has_route wrong: %+v", r)
		}
		if len(r.Attributes) != 0 {
			t.Errorf("has_route should be a bare edge, got attrs %v", r.Attributes)
		}
	}
	if routeEnts != 4 || hasRoute != 4 {
		t.Fatalf("routeEnts=%d hasRoute=%d, want 4/4", routeEnts, hasRoute)
	}
}

// TestBuildObservation_NoRetiredEdgeRelations pins the topology-as-entities
// contract (#239): the retired device-to-device edges (adjacent_to, routes_via,
// forwards_to) are never emitted — their facts ride entities — and every
// emitted relation is bare (Toise's relationship descriptor drops edge
// attributes, so a fact on an edge would be silently lost).
func TestBuildObservation_RouteNextHopVia(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9", MgmtIP: "10.0.0.1"}
	routes := []routeRow{
		{Destination: "0.0.0.0/0", NextHop: "51.255.48.1", Type: routeTypeRemote},
		{Destination: "198.51.100.7/32", NextHop: "51.255.48.1", Type: routeTypeRemote},
		{Destination: "10.7.0.0/16", NextHop: "172.17.0.1", Type: routeTypeRemote},
		{Destination: "10.8.0.0/16", NextHop: "169.254.1.1", Type: routeTypeRemote},
		{Destination: "10.9.0.0/16", NextHop: "127.0.0.2", Type: routeTypeRemote},
		{Destination: "10.10.0.0/16", NextHop: "10.0.0.254", Type: routeTypeRemote},
		{Destination: "10.11.0.0/16", NextHop: "192.168.1.1", Type: routeTypeRemote},
		{Destination: "10.12.0.0/16", NextHop: "172.20.0.1", Type: routeTypeRemote},
		{Destination: "10.13.0.0/16", NextHop: "100.64.0.1", Type: routeTypeRemote},
	}
	obs := buildObservation(self, lldpTopology{}, routes, nil, nil, exactLLDPResolver)

	wantAddr := map[string]any{"network.address": "51.255.48.1"}
	var via int
	for _, r := range obs.Relations {
		if r.Type != "next_hop_via" {
			continue
		}
		via++
		if r.FromType != entityTypeNetworkRoute || r.ToType != entityTypeNetworkAddress ||
			!reflect.DeepEqual(r.ToID, wantAddr) {
			t.Errorf("next_hop_via wrong: %+v", r)
		}
	}
	if via != 2 {
		t.Errorf("next_hop_via edges = %d, want 2 (public gateway only)", via)
	}

	var addrs int
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkAddress {
			addrs++
			if !reflect.DeepEqual(e.ID, wantAddr) {
				t.Errorf("unexpected address entity %+v", e)
			}
		}
	}
	if addrs != 1 {
		t.Errorf("address entities = %d, want 1 shared node", addrs)
	}

	// The address is the target of an edge, so the anti-orphan guard keeps it.
	if via == 0 {
		t.Error("address entity emitted without an incoming edge")
	}
}

func TestBuildObservation_NoRetiredEdgeRelations(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9", MgmtIP: "10.0.0.1"}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi0/1", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{{
		LocalPortNum:     "1",
		ChassisIdSubtype: subtypeMacAddress,
		ChassisId:        []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		PortIdSubtype:    portSubtypeIfName,
		PortId:           []byte("Gi0/2"),
		SysName:          "neigh",
	}}}
	routes := []routeRow{{Destination: "10.20.0.0/16", NextHop: "10.0.0.254", Type: routeTypeRemote, Metric: 5}}
	addrs := []ipAddr{{IfIndex: "1", IP: "192.0.2.10"}}
	obs := buildObservation(self, topo, routes, ifaces, addrs, exactLLDPResolver)

	// The fixture exercises every relation family the source can emit.
	want := map[string]bool{relHasInterface: false, relConnectedTo: false, relHasRoute: false, relBoundTo: false}
	for _, r := range obs.Relations {
		switch r.Type {
		case relRetiredAdjacentTo, relRetiredRoutesVia, relRetiredForwardsTo:
			t.Errorf("retired relation type emitted: %+v", r)
		}
		if len(r.Attributes) != 0 {
			t.Errorf("relation %q must be bare (no edge attributes), got %v", r.Type, r.Attributes)
		}
		if _, ok := want[r.Type]; ok {
			want[r.Type] = true
		}
	}
	for typ, seen := range want {
		if !seen {
			t.Errorf("fixture did not exercise relation %q — retire-guard lost its coverage", typ)
		}
	}
}

func TestBuildObservation_NetworkInterface(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9"}
	ifaces := []ifaceRow{
		{Index: "1", Name: "Gi0/1", OperStatus: ifOperUp, SpeedMbps: 1000},
		{Index: "2", Name: "Gi0/2", OperStatus: ifOperDown},     // no speed → omitted
		{Index: "3", Name: "Gi0/1", OperStatus: ifOperUp},       // dup name → skip
		{Index: "4", Name: "", OperStatus: ifOperUp},            // unnamed → skip
		{Index: "5", Name: "Lo0", OperStatus: ifOperNotPresent}, // notPresent → skip
	}
	obs := buildObservation(self, lldpTopology{}, nil, ifaces, nil, exactLLDPResolver)

	// self device + 2 named present interfaces (Gi0/1, Gi0/2)
	if len(obs.Entities) != 3 {
		t.Fatalf("entities = %d (%+v)", len(obs.Entities), obs.Entities)
	}
	var portEnts, hasIface int
	for _, e := range obs.Entities {
		if e.Type != entityTypeNetworkInterface {
			continue
		}
		portEnts++
		if e.ID[idKeyNetworkDevice] != "serial:9:S1" {
			t.Errorf("port owner = %v, want serial:9:S1", e.ID[idKeyNetworkDevice])
		}
		switch e.ID[idKeyInterfaceName] {
		case "Gi0/1":
			if e.Attributes[attrOperState] != "up" || e.Attributes[attrSpeed] != int64(1_000_000_000) {
				t.Errorf("Gi0/1 attrs = %+v, want up/1e9 bit/s", e.Attributes)
			}
		case "Gi0/2":
			if e.Attributes[attrOperState] != "down" {
				t.Errorf("Gi0/2 oper.state = %v, want down", e.Attributes[attrOperState])
			}
			if _, ok := e.Attributes[attrSpeed]; ok {
				t.Errorf("Gi0/2 speed should be omitted (0), got %v", e.Attributes[attrSpeed])
			}
		}
	}
	for _, r := range obs.Relations {
		if r.Type != relHasInterface {
			continue
		}
		hasIface++
		if r.FromType != entityTypeNetworkDevice || r.FromID[idKeyNetworkDevice] != "serial:9:S1" ||
			r.ToType != entityTypeNetworkInterface {
			t.Errorf("has_interface wrong: %+v", r)
		}
		if len(r.Attributes) != 0 {
			t.Errorf("has_interface should be a bare edge, got attrs %v", r.Attributes)
		}
	}
	if portEnts != 2 || hasIface != 2 {
		t.Fatalf("portEnts=%d hasIface=%d, want 2/2", portEnts, hasIface)
	}
}

func TestBuildObservation_NetworkAddress(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9"}
	ifaces := []ifaceRow{
		{Index: "1", Name: "Gi0/1", OperStatus: ifOperUp},
		{Index: "2", Name: "docker0", OperStatus: ifOperUp},
		{Index: "3", Name: "br-dc4ddc994709", OperStatus: ifOperUp},
	}
	addrs := []ipAddr{
		{IP: "10.0.0.1", IfIndex: "1"},    // bound to Gi0/1 (also a host's gateway → the join)
		{IP: "10.0.0.1", IfIndex: "1"},    // dup IP → skip
		{IP: "192.168.9.9", IfIndex: "9"}, // ifIndex 9 not among ifaces → can't bind, skip
		{IP: "172.17.0.1", IfIndex: "2"},  // Docker default bridge (host-local IP) → skip
		{IP: "127.0.0.1", IfIndex: "2"},   // loopback (host-local) → skip
		{IP: "172.18.0.1", IfIndex: "3"},  // Docker user bridge on br-<hex> → skip by iface name
	}
	obs := buildObservation(self, lldpTopology{}, nil, ifaces, addrs, exactLLDPResolver)

	var addrEnts, boundTo int
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkAddress {
			addrEnts++
			if e.ID[idKeyNetworkAddress] != "10.0.0.1" {
				t.Errorf("address id = %v, want 10.0.0.1", e.ID[idKeyNetworkAddress])
			}
		}
	}
	for _, r := range obs.Relations {
		if r.Type != relBoundTo {
			continue
		}
		boundTo++
		if r.FromType != entityTypeNetworkAddress || r.FromID[idKeyNetworkAddress] != "10.0.0.1" {
			t.Errorf("bound_to source = %v, want network.address 10.0.0.1", r.FromID)
		}
		if r.ToType != entityTypeNetworkInterface ||
			r.ToID[idKeyNetworkDevice] != "serial:9:S1" || r.ToID[idKeyInterfaceName] != "Gi0/1" {
			t.Errorf("bound_to target = %v, want network.interface serial:9:S1/Gi0/1", r.ToID)
		}
		if len(r.Attributes) != 0 {
			t.Errorf("bound_to should be a bare edge, got attrs %v", r.Attributes)
		}
	}
	if addrEnts != 1 || boundTo != 1 {
		t.Fatalf("addrEnts=%d boundTo=%d, want 1/1 (dup + unbindable + host-local skipped)", addrEnts, boundTo)
	}
}

// TestConformanceFixture_CiscoSerial reproduces the Toise conformance fixture
// token serial:9:FOC2150X0AB (Cisco PEN 9), validating the frozen identity.
func TestConformanceFixture_CiscoSerial(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidEntPhysicalClass:     {{OID: oidEntPhysicalClass + ".1", Value: entPhysicalClassChassis}},
		oidEntPhysicalSerialNum: {{OID: oidEntPhysicalSerialNum + ".1", Value: []byte("FOC2150X0AB")}},
		oidSysObjectIDBase:      {{OID: oidSysObjectID, Value: "1.3.6.1.4.1.9.1.2068"}}, // Cisco
	}}
	di := readSelfIdentity(fc, "10.0.0.1", lldpLocal{})
	if got := resolveDeviceID(di); got != "serial:9:FOC2150X0AB" {
		t.Errorf("conformance token = %q, want serial:9:FOC2150X0AB", got)
	}
}

func TestReadSelfIdentity_SingleChassis(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidEntPhysicalClass: {
			{OID: oidEntPhysicalClass + ".1", Value: entPhysicalClassChassis}, // chassis
			{OID: oidEntPhysicalClass + ".2", Value: 9},                       // module → ignored
		},
		oidEntPhysicalSerialNum: {
			{OID: oidEntPhysicalSerialNum + ".1", Value: []byte("ABC123")}, // chassis serial
			{OID: oidEntPhysicalSerialNum + ".2", Value: []byte("MODSER")}, // module serial → ignored
		},
		oidSysObjectIDBase:  {{OID: oidSysObjectID, Value: "1.3.6.1.4.1.9.1.1"}}, // Cisco PEN 9
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: []byte{0x80, 0x00}}},
		oidSysNameBase:      {{OID: oidSysName, Value: []byte("sw1")}},
	}}
	di := readSelfIdentity(fc, "192.0.2.10", lldpLocal{})
	if di.Serial != "ABC123" || di.VendorPEN != "9" || di.SysName != "sw1" {
		t.Fatalf("identity = %+v", di)
	}
	if got := resolveDeviceID(di); got != "serial:9:ABC123" {
		t.Errorf("resolved = %q, want serial:9:ABC123", got)
	}
}

func TestReadSelfIdentity_StackFallsToEngine(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidEntPhysicalClass: {
			{OID: oidEntPhysicalClass + ".1", Value: entPhysicalClassChassis},
			{OID: oidEntPhysicalClass + ".2", Value: entPhysicalClassChassis}, // 2nd chassis → stack
		},
		oidEntPhysicalSerialNum: {
			{OID: oidEntPhysicalSerialNum + ".1", Value: []byte("M1")},
			{OID: oidEntPhysicalSerialNum + ".2", Value: []byte("M2")},
		},
		oidSysObjectIDBase:  {{OID: oidSysObjectID, Value: "1.3.6.1.4.1.9.1.1"}},
		oidSnmpEngineIDBase: {{OID: oidSnmpEngineID, Value: []byte{0xab, 0xcd}}},
	}}
	di := readSelfIdentity(fc, "10.0.0.1", lldpLocal{})
	if di.Serial != "" {
		t.Errorf("a stack must not set a member serial, got %q", di.Serial)
	}
	if got := resolveDeviceID(di); got != "engine:abcd" {
		t.Errorf("stack id = %q, want engine:abcd", got)
	}
}

func TestMaybeSweep_PopulatesAndRateLimits(t *testing.T) {
	mk := func(sys string) *fakeClient {
		return &fakeClient{walkRawResult: map[string][]snmpRawBind{
			oidSysNameBase: {{OID: oidSysName, Value: []byte(sys)}},
		}}
	}
	cfg := &config{Target: "192.0.2.10", TopologyInterval: 10 * time.Minute}
	s := newEntitySource(cfg, testLogger(t))

	t0 := time.Now()
	s.maybeSweep(mk("first"), t0)
	obs, ok := s.Observe()
	if !ok {
		t.Fatal("after a successful sweep the observation must report ok")
	}
	if len(obs.Entities) != 1 || obs.Entities[0].Attributes["toise.sys.name"] != "first" {
		t.Fatalf("after first sweep: %+v", obs)
	}
	if obs.Entities[0].ID[idKeyNetworkDevice] != "name:first" {
		t.Errorf("self id = %v (want name:first)", obs.Entities[0].ID)
	}

	// Within the interval → no re-sweep; cache unchanged even with fresh data.
	s.maybeSweep(mk("second"), t0.Add(1*time.Second))
	if o, _ := s.Observe(); o.Entities[0].Attributes["toise.sys.name"] != "first" {
		t.Errorf("should not re-sweep within interval")
	}

	// After the interval → re-sweep.
	s.maybeSweep(mk("third"), t0.Add(11*time.Minute))
	if o, _ := s.Observe(); o.Entities[0].Attributes["toise.sys.name"] != "third" {
		t.Errorf("should re-sweep after interval")
	}
}

// TestAppendLocalRunsOn verifies the local-target anchor (#310): a device polled
// over loopback/localhost/empty hangs off the agent host with a runs_on edge,
// while a remote target or an unknown host id emits no such edge.
func TestAppendLocalRunsOn(t *testing.T) {
	const selfID = "serial:9:S1"
	cases := []struct {
		name, target, hostID string
		wantRel              bool
	}{
		{"loopback ipv4", "127.0.0.1", "h-1", true},
		{"loopback ipv6", "::1", "h-1", true},
		{"localhost", "localhost", "h-1", true},
		{"empty target", "", "h-1", true},
		{"remote ip", "10.0.0.5", "h-1", false},
		{"remote host", "snmp.example.com", "h-1", false},
		{"loopback but no host id", "127.0.0.1", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newEntitySource(&config{Target: c.target}, testLogger(t))
			s.hostID = func() string { return c.hostID }

			obs := entity.Observation{}
			s.appendLocalRunsOn(&obs, selfID)

			var got *entity.Relation
			for i := range obs.Relations {
				if obs.Relations[i].Type == relRunsOn {
					got = &obs.Relations[i]
				}
			}
			if c.wantRel != (got != nil) {
				t.Fatalf("runs_on present = %v, want %v (relations %+v)", got != nil, c.wantRel, obs.Relations)
			}
			if got == nil {
				return
			}
			if got.FromType != entityTypeNetworkDevice || got.FromID[idKeyNetworkDevice] != selfID {
				t.Errorf("runs_on From = %v, want network.device %s", got.FromID, selfID)
			}
			if got.ToType != entityTypeHost || got.ToID[idKeyHost] != c.hostID {
				t.Errorf("runs_on To = %v, want host %s", got.ToID, c.hostID)
			}
		})
	}
}

// TestAppendLocalRunsOn_UnresolvedDevice: no device id → no edge even on loopback.
func TestAppendLocalRunsOn_UnresolvedDevice(t *testing.T) {
	s := newEntitySource(&config{Target: "127.0.0.1"}, testLogger(t))
	s.hostID = func() string { return "h-1" }
	obs := entity.Observation{}
	s.appendLocalRunsOn(&obs, "")
	if len(obs.Relations) != 0 {
		t.Errorf("no runs_on expected when device unidentified, got %+v", obs.Relations)
	}
}

// TestAppendLocalRunsOn_LoopbackDerivedID: a device whose id fell to the
// loopback-derived last-resort rungs ("mgmt:127.0.0.1", "name:localhost") is
// byte-identical on every host polling a default local snmpd, so it must NOT be
// anchored — anchoring would false-join distinct hosts (finding 1). This holds
// regardless of the target literal (cross-form: id localhost, target 127.0.0.1).
func TestAppendLocalRunsOn_LoopbackDerivedID(t *testing.T) {
	cases := []struct {
		name, target, deviceID string
	}{
		{"mgmt loopback, target 127.0.0.1", "127.0.0.1", "mgmt:127.0.0.1"},
		{"mgmt loopback, target localhost", "localhost", "mgmt:127.0.0.1"},
		{"name localhost, target 127.0.0.1", "127.0.0.1", "name:localhost"},
		{"name localhost, target localhost", "localhost", "name:localhost"},
		{"mgmt ipv6 loopback", "::1", "mgmt:::1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newEntitySource(&config{Target: c.target}, testLogger(t))
			s.hostID = func() string { return "h-1" }
			obs := entity.Observation{}
			s.appendLocalRunsOn(&obs, c.deviceID)
			if len(obs.Relations) != 0 {
				t.Errorf("loopback-derived id %q must NOT be anchored, got %+v", c.deviceID, obs.Relations)
			}
		})
	}
}

func TestSelfAttrs_Readable(t *testing.T) {
	// Descriptive attributes use the frozen dotted casing so a backend shows a
	// readable device, not just the cryptic id.
	self := deviceIdentity{
		SysName: "core-sw-01", MgmtIP: "10.0.0.1", VendorPEN: "9", Services: 0x06,
		SysDescr: "Cisco IOS Software, C2960", HwVendor: "Cisco", HwModel: "WS-C2960-24TT-L",
		HwFirmware: "15.0(2)SE",
	}
	a := selfAttrs(self)
	if a["toise.sys.name"] != "core-sw-01" {
		t.Errorf("sys.name = %v, want core-sw-01", a["toise.sys.name"])
	}
	if _, ok := a["mgmt.ip"]; ok {
		t.Errorf("mgmt.ip is observer-dependent and must not be an attribute: %v", a)
	}
	if a["senhub.device.role"] != "router" {
		t.Errorf("device.role = %v, want router (L2+L3)", a["senhub.device.role"])
	}
	if _, ok := a["vendor"]; ok {
		t.Errorf("bare vendor key is forbidden by the toise contract: %v", a["vendor"])
	}
	if a[attrHwVendor] != "cisco" || a[attrHwVendorSource] != "iana_pen" {
		t.Errorf("hw.vendor = %v (source %v), want cisco from the IANA PEN 9", a[attrHwVendor], a[attrHwVendorSource])
	}
	if a[attrSysDescr] != "Cisco IOS Software, C2960" {
		t.Errorf("sys.descr = %v", a[attrSysDescr])
	}
	if a[attrHwModel] != "WS-C2960-24TT-L" || a[attrHwFirmwareVer] != "15.0(2)SE" {
		t.Errorf("hw.* nameplate = vendor:%v model:%v fw:%v", a[attrHwVendor], a[attrHwModel], a[attrHwFirmwareVer])
	}
	if _, ok := a["sys_name"]; ok {
		t.Error("legacy sys_name (underscore) must not be emitted")
	}
}

func TestDeviceRole(t *testing.T) {
	cases := map[int]string{
		0x04: "router", // layer 3
		0x06: "router", // layer 2+3 → router
		0x02: "switch", // layer 2 only
		0x00: "",       // unread / none
		0x40: "",       // application layer only
	}
	for in, want := range cases {
		if got := deviceRole(in); got != want {
			t.Errorf("deviceRole(%#x) = %q, want %q", in, got, want)
		}
	}
}

func TestVendorName(t *testing.T) {
	if vendorName("9") != "cisco" {
		t.Error("PEN 9 → cisco")
	}
	if vendorName("2636") != "juniper" {
		t.Error("PEN 2636 → juniper")
	}
	if vendorName("99999") != "" {
		t.Error("unknown PEN → empty (PEN still lives in the serial: identity)")
	}
}

// The mask from ipAdEntNetMask reaches the interface's attributes.
func TestBuildObservation_InterfaceCarriesItsSubnet(t *testing.T) {
	self := deviceIdentity{Serial: "S1", VendorPEN: "9", MgmtIP: "10.0.0.1"}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi0/1", OperStatus: ifOperUp}}
	addrs := []ipAddr{{IfIndex: "1", IP: "10.0.0.1", Prefix: -1}}
	applyNetMasks(addrs, []snmpRawBind{{OID: ipAdEntNetMask + ".10.0.0.1", Value: []byte{255, 255, 255, 0}}})
	if addrs[0].Prefix != 24 {
		t.Fatalf("prefix = %d, want 24", addrs[0].Prefix)
	}
	obs := buildObservation(self, lldpTopology{}, nil, ifaces, addrs, exactLLDPResolver)
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkInterface {
			if !reflect.DeepEqual(e.Attributes[entity.AttrInterfaceSubnets], []string{"10.0.0.0/24"}) || !reflect.DeepEqual(e.Attributes[entity.AttrInterfaceAddresses], []string{"10.0.0.1/24"}) {
				t.Errorf("interface attributes = %v", e.Attributes)
			}
			return
		}
	}
	t.Fatal("no interface entity")
}

// A target that exposes no named interface, route or address carried no
// relation, so the anti-orphan guard dropped it on every cycle. The agent's
// monitors edge anchors it.
func TestBuildObservation_TargetWithoutIfTableIsAnchoredByMonitors(t *testing.T) {
	agentstate.SetAgentInstanceID("agent-1")
	t.Cleanup(func() { agentstate.SetAgentInstanceID("") })

	self := deviceIdentity{Serial: "SN-BARE", VendorPEN: "9", MgmtIP: "10.0.12.5"}
	selfID := resolveDeviceID(self)
	obs := buildObservation(self, lldpTopology{}, nil, nil, nil, exactLLDPResolver)

	if len(obs.Entities) != 1 || obs.Entities[0].Type != entityTypeNetworkDevice {
		t.Fatalf("entities = %+v, want only the polled device", obs.Entities)
	}
	if len(obs.Relations) != 1 {
		t.Fatalf("relations = %+v, want exactly the monitors edge", obs.Relations)
	}
	r := obs.Relations[0]
	if r.Type != "monitors" || r.FromType != "service.instance" || r.FromID["service.instance.id"] != "agent-1" ||
		r.ToType != entityTypeNetworkDevice || r.ToID[idKeyNetworkDevice] != selfID {
		t.Errorf("monitors edge = %+v", r)
	}
}

func TestBuildObservation_NoMonitorsWithoutAgentID(t *testing.T) {
	agentstate.SetAgentInstanceID("")
	self := deviceIdentity{Serial: "SN-BARE", VendorPEN: "9", MgmtIP: "10.0.12.5"}
	obs := buildObservation(self, lldpTopology{}, nil, nil, nil, exactLLDPResolver)
	if len(obs.Relations) != 0 {
		t.Errorf("relations = %+v, want none without an agent id", obs.Relations)
	}
}

// TestSelfAttrs_SameDeviceTwoObservers checks two agents reaching one device
// through two of its addresses describe it identically.
func TestSelfAttrs_SameDeviceTwoObservers(t *testing.T) {
	base := deviceIdentity{SysName: "ceos-r1", VendorPEN: "30065", Services: 0x06}
	a, b := base, base
	a.MgmtIP, b.MgmtIP = "10.10.0.1", "10.20.0.1"
	if fmt.Sprint(selfAttrs(a)) != fmt.Sprint(selfAttrs(b)) {
		t.Errorf("two observers disagree: %v vs %v", selfAttrs(a), selfAttrs(b))
	}
}

// TestBuildObservation_ConnectedToNeedsAnUpPort checks a neighbour still
// listed in LLDP is not linked once its local port is down, and is linked
// when the port is up or its status was not read.
func TestBuildObservation_ConnectedToNeedsAnUpPort(t *testing.T) {
	self := deviceIdentity{Serial: "FOC1", VendorPEN: "9", SysName: "core-sw"}
	topo := lldpTopology{Neighbors: []lldpNeighbor{{
		LocalPortNum: "5", ChassisIdSubtype: subtypeMacAddress,
		ChassisId:     []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
		PortIdSubtype: portSubtypeIfName, PortId: []byte("Gi0/1"), SysName: "neigh",
	}}}
	links := func(status int) int {
		ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: status}}
		n := 0
		for _, r := range buildObservation(self, topo, nil, ifaces, nil, exactLLDPResolver).Relations {
			if r.Type == relConnectedTo {
				n++
			}
		}
		return n
	}
	if got := links(ifOperDown); got != 0 {
		t.Errorf("down port: %d connected_to, want 0", got)
	}
	if got := links(ifOperUp); got != 1 {
		t.Errorf("up port: %d connected_to, want 1", got)
	}
	if got := links(0); got != 1 {
		t.Errorf("unread status: %d connected_to, want 1", got)
	}
}

// TestMaybeSweep_SilentDeviceStopsBeingReplayed checks a device that stops
// answering is replayed for silentAfterSweeps topology intervals, then
// dropped and handed to the detector as unobserved, and comes back on the
// next good sweep.
func TestMaybeSweep_SilentDeviceStopsBeingReplayed(t *testing.T) {
	good := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
	}}
	dead := &fakeClient{getErr: errors.New("request timeout"), walkErr: errors.New("request timeout"),
		walkRawErr: errors.New("request timeout")}
	const iv = time.Minute
	cfg := &config{Target: "192.0.2.10", TopologyInterval: iv}
	s := newEntitySource(cfg, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }

	s.maybeSweep(good, now)
	now = now.Add(iv)
	s.maybeSweep(dead, now)

	now = now.Add((silentAfterSweeps - 1) * iv)
	if obs, ok := s.Observe(); !ok || len(obs.Entities) == 0 {
		t.Fatalf("within the grace the last view must be replayed, got ok=%v %d entities", ok, len(obs.Entities))
	}
	if u := s.Unobserved(); len(u) != 0 {
		t.Fatalf("nothing is unobserved within the grace, got %d", len(u))
	}

	now = now.Add(iv)
	obs, ok := s.Observe()
	if !ok || len(obs.Entities) != 0 {
		t.Fatalf("past the grace the device must be dropped from an answering view, got ok=%v %+v", ok, obs.Entities)
	}
	u := s.Unobserved()
	if len(u) != 1 || u[0].ID[idKeyNetworkDevice] != "name:sw1" {
		t.Fatalf("unobserved = %+v, want the silent device", u)
	}
	s.Observe()
	if u := s.Unobserved(); len(u) != 0 {
		t.Errorf("the device is handed over once, got %d again", len(u))
	}

	now = now.Add(iv)
	s.maybeSweep(good, now)
	if obs, ok := s.Observe(); !ok || len(obs.Entities) != 1 {
		t.Errorf("a good sweep brings the device back, got ok=%v %d entities", ok, len(obs.Entities))
	}
}

// TestRetainRecentlySeen_AgedOutDeviceIsUnobserved checks a discovered device
// that stopped answering leaves as unobserved, not as a producer removal.
func TestRetainRecentlySeen_AgedOutDeviceIsUnobserved(t *testing.T) {
	cfg := &config{Target: "192.0.2.10"}
	p := &snmppollProbe{cfg: cfg, entitySource: newEntitySource(cfg, testLogger(t))}
	dev := entity.Observation{Entities: []entity.Entity{{
		Type: entityTypeNetworkDevice, ID: map[string]any{idKeyNetworkDevice: "name:sw2"},
	}}}
	p.retainRecentlySeen(map[string]discoveredTopologyResult{"name:sw2": {obs: dev}})
	for i := 0; i < discoveryMissGrace-1; i++ {
		p.retainRecentlySeen(nil)
		if u := p.entitySource.Unobserved(); len(u) != 0 {
			t.Fatalf("miss %d: unobserved too early: %+v", i+1, u)
		}
	}
	p.retainRecentlySeen(nil)
	u := p.entitySource.Unobserved()
	if len(u) != 1 || u[0].ID[idKeyNetworkDevice] != "name:sw2" {
		t.Fatalf("unobserved = %+v, want the aged-out device", u)
	}
}

// walkFailing fails one table walk and answers the rest from the fake.
type walkFailing struct {
	*fakeClient
	base string
}

func (w walkFailing) WalkRaw(base string) ([]snmpRawBind, error) {
	if base == w.base {
		return nil, errors.New("request timeout")
	}
	return w.fakeClient.WalkRaw(base)
}

// TestMaybeSweep_PartialSweepUnobservesWhatItCouldNotRead checks interfaces
// missing because the ifTable walk failed leave as unobserved, not as seen gone.
func TestMaybeSweep_PartialSweepUnobservesWhatItCouldNotRead(t *testing.T) {
	fc := &fakeClient{walkRawResult: map[string][]snmpRawBind{
		oidSysNameBase: {{OID: oidSysName, Value: []byte("sw1")}},
		ifName:         {{OID: ifName + ".1", Value: []byte("Gi0/1")}},
	}}
	s := newEntitySource(&config{Target: "192.0.2.10", TopologyInterval: time.Minute}, testLogger(t))
	now := time.Unix(1780272000, 0)
	s.now = func() time.Time { return now }

	s.maybeSweep(fc, now)
	hasIface := func(es []entity.Entity) bool {
		for _, e := range es {
			if e.Type == entityTypeNetworkInterface {
				return true
			}
		}
		return false
	}
	if obs, _ := s.Observe(); !hasIface(obs.Entities) {
		t.Fatalf("first sweep should report the interface: %+v", obs.Entities)
	}
	s.Unobserved()

	now = now.Add(time.Minute)
	s.maybeSweep(walkFailing{fakeClient: fc, base: ifName}, now)
	if obs, ok := s.Observe(); !ok || hasIface(obs.Entities) {
		t.Fatalf("partial sweep: ok=%v, interface still reported: %+v", ok, obs.Entities)
	}
	if u := s.Unobserved(); !hasIface(u) {
		t.Errorf("the interface the failed walk could not read must be unobserved, got %+v", u)
	}
}

// TestObserve_DropsDiscoveredLinkOnceFarEndIsReadDown checks a discovered
// device's link, built before the far end was read down, is dropped when
// the merged view is read.
func TestObserve_DropsDiscoveredLinkOnceFarEndIsReadDown(t *testing.T) {
	s := newEntitySource(&config{Target: "192.0.2.10"}, testLogger(t))
	s.registry = newPolledRegistry()
	s.setDiscoveryObservation(entity.Observation{
		Entities: []entity.Entity{{Type: entityTypeNetworkInterface, ID: interfacePortKey("sw2", "Ethernet1")}},
		Relations: []entity.Relation{{
			Type:     relConnectedTo,
			FromType: entityTypeNetworkInterface, FromID: interfacePortKey("sw2", "Ethernet1"),
			ToType: entityTypeNetworkInterface, ToID: interfacePortKey("sw1", "Ethernet2"),
		}},
	})
	if obs, _ := s.Observe(); len(obs.Relations) != 1 {
		t.Fatalf("before the far end is read: %d relations, want 1", len(obs.Relations))
	}
	s.registry.recordPortStates("sw1", []ifaceRow{{Name: "Ethernet2", OperStatus: ifOperDown}}, time.Minute, s.now())
	if obs, _ := s.Observe(); len(obs.Relations) != 0 {
		t.Errorf("after the far end is read down: %d relations, want 0", len(obs.Relations))
	}
}

// Without a known enterprise number, hw.vendor falls back to the ENTITY-MIB
// manufacturer, and says so (ent#798).
func TestSelfAttrsVendorFallsBackToEntityMIB(t *testing.T) {
	cases := []struct {
		name       string
		pen, mfg   string
		want, from string
	}{
		{"fortinet by PEN", "12356", "Fortinet Inc.", "fortinet", "iana_pen"},
		{"unknown PEN, ENTITY-MIB name", "99999", "Acme Networks", "Acme Networks", "entity_mib"},
		{"nothing known", "99999", "", "", ""},
		{"net-snmp agent, ENTITY-MIB name", "8072", "Acme Appliances", "Acme Appliances", "entity_mib"},
		{"net-snmp agent, no ENTITY-MIB name", "8072", "", "", ""},
		{"UCD-SNMP agent", "2021", "Acme Appliances", "Acme Appliances", "entity_mib"},
		{"Windows SNMP service, nothing else", "311", "", "", ""},
	}
	for _, c := range cases {
		a := selfAttrs(deviceIdentity{VendorPEN: c.pen, HwVendor: c.mfg})
		got, _ := a[attrHwVendor].(string)
		from, _ := a[attrHwVendorSource].(string)
		if got != c.want || from != c.from {
			t.Errorf("%s: hw.vendor = %q from %q, want %q from %q", c.name, got, from, c.want, c.from)
		}
		if _, ok := a["vendor"]; ok {
			t.Errorf("%s: bare vendor key emitted", c.name)
		}
	}
}
