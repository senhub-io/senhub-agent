package snmppoll

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

// exactLLDPResolver adapts resolveDeviceID to the lldpResolver shape for tests
// that do not exercise port-name reconciliation: the advertised remote port
// name is taken as-is.
func exactLLDPResolver(n deviceIdentity, remotePort string) (string, string, bool) {
	id := resolveDeviceID(n)
	if id == "" {
		return "", "", false
	}
	return id, remotePort, true
}

func lldpTestSelf() deviceIdentity {
	return deviceIdentity{Serial: "FOC1", VendorPEN: "9", SysName: "core-sw"}
}

func lldpTestNeighbor(chassis []byte, port string) lldpNeighbor {
	return lldpNeighbor{
		LocalPortNum:     "5",
		ChassisIdSubtype: subtypeMacAddress,
		ChassisId:        chassis,
		PortIdSubtype:    portSubtypeIfName,
		PortId:           []byte(port),
		SysName:          "neigh",
	}
}

func neighborEntities(obs entity.Observation) []entity.Entity {
	var out []entity.Entity
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkNeighbor {
			out = append(out, e)
		}
	}
	return out
}

func neighborOfRelations(obs entity.Observation) []entity.Relation {
	var out []entity.Relation
	for _, r := range obs.Relations {
		if r.Type == relNeighborOf {
			out = append(out, r)
		}
	}
	return out
}

func hasConnectedToAny(obs entity.Observation) bool {
	for _, r := range obs.Relations {
		if r.Type == relConnectedTo {
			return true
		}
	}
	return false
}

func localPortUnread(obs entity.Observation, selfID, ifName string) bool {
	for _, e := range obs.Entities {
		if e.Type == entityTypeNetworkInterface &&
			e.ID[idKeyNetworkDevice] == selfID && e.ID[idKeyInterfaceName] == ifName {
			return e.Attributes[attrLinkPeerState] == peerStateUnread
		}
	}
	return false
}

func TestBuildObservation_LLDPResolved(t *testing.T) {
	self := lldpTestSelf()
	ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		lldpTestNeighbor([]byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}, "Gi0/1"),
	}}
	obs := buildObservation(self, topo, nil, ifaces, nil, exactLLDPResolver)

	if !hasConnectedToAny(obs) {
		t.Fatal("want one connected_to")
	}
	r := obs.Relations[len(obs.Relations)-1]
	if r.ToID[idKeyNetworkDevice] != "mac:AA-BB-CC-DD-EE-FF" || r.ToID[idKeyInterfaceName] != "Gi0/1" {
		t.Errorf("remote port = %v", r.ToID)
	}
	if len(neighborEntities(obs)) != 0 {
		t.Errorf("no network.neighbor expected, got %d", len(neighborEntities(obs)))
	}
}

func TestBuildObservation_LLDPUnresolvedNeighbor(t *testing.T) {
	self := lldpTestSelf()
	ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		lldpTestNeighbor([]byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}, "Gi0/1"),
	}}
	never := func(n deviceIdentity, remotePort string) (string, string, bool) { return "", "", false }
	obs := buildObservation(self, topo, nil, ifaces, nil, never)

	if hasConnectedToAny(obs) {
		t.Error("no connected_to expected for an unresolved neighbour")
	}
	neigh := neighborEntities(obs)
	if len(neigh) != 1 {
		t.Fatalf("neighbor entities = %d, want 1", len(neigh))
	}
	wantID := map[string]any{idKeyNetworkDevice: "serial:9:FOC1", idKeyNeighborMAC: "AA-BB-CC-DD-EE-FF"}
	if !sameID(neigh[0].ID, wantID) {
		t.Errorf("neighbor id = %v, want %v", neigh[0].ID, wantID)
	}
	if neigh[0].Scope != entity.ScopeSNMPLLDP {
		t.Errorf("neighbor scope = %v, want %v", neigh[0].Scope, entity.ScopeSNMPLLDP)
	}
	if len(neigh[0].Attributes) != 0 {
		t.Errorf("neighbor should carry no attribute, got %v", neigh[0].Attributes)
	}
	nof := neighborOfRelations(obs)
	if len(nof) != 1 {
		t.Fatalf("neighbor_of relations = %d, want 1", len(nof))
	}
	if !sameID(nof[0].FromID, wantID) || !sameID(nof[0].ToID, interfacePortKey("serial:9:FOC1", "Gi1/0/5")) {
		t.Errorf("neighbor_of endpoints wrong: %+v", nof[0])
	}
	if !localPortUnread(obs, "serial:9:FOC1", "Gi1/0/5") {
		t.Error("local port missing senhub.link.peer_state=unread")
	}
}

func TestBuildObservation_LLDPKnownDeviceUnknownPort(t *testing.T) {
	now := time.Now()
	r := &polledRegistry{byMAC: map[string]registryEntry{}}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	r.recordPolled(deviceIdentity{ChassisMAC: chassis, SysName: "sw-b"}, "mac:AA-BB-CC-DD-EE-FF", time.Minute, now)
	r.cdp.recordPorts("mac:AA-BB-CC-DD-EE-FF", []ifaceRow{{Index: "1", Name: "Gi0/2"}}, now.Add(time.Hour))

	self := lldpTestSelf()
	ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		lldpTestNeighbor(chassis, "Gi0/9"), // not in the polled device's port table
	}}
	obs := buildObservation(self, topo, nil, ifaces, nil, func(n deviceIdentity, p string) (string, string, bool) {
		return r.resolveLLDP(n, p, now)
	})

	if hasConnectedToAny(obs) {
		t.Error("no connected_to expected when the port is unknown")
	}
	if len(neighborEntities(obs)) != 1 {
		t.Errorf("neighbor entities = %d, want 1", len(neighborEntities(obs)))
	}
	if !localPortUnread(obs, "serial:9:FOC1", "Gi1/0/5") {
		t.Error("local port missing senhub.link.peer_state=unread")
	}
}

func TestBuildObservation_LLDPUnresolvedNoChassisMAC(t *testing.T) {
	self := lldpTestSelf()
	ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{{
		LocalPortNum:     "5",
		ChassisIdSubtype: 7, /* locally assigned, not a MAC */
		ChassisId:        []byte("chassis-1"),
		PortIdSubtype:    portSubtypeIfName,
		PortId:           []byte("Gi0/1"),
		SysName:          "neigh",
	}}}
	never := func(n deviceIdentity, remotePort string) (string, string, bool) { return "", "", false }
	obs := buildObservation(self, topo, nil, ifaces, nil, never)

	if hasConnectedToAny(obs) {
		t.Error("no connected_to expected")
	}
	if len(neighborEntities(obs)) != 0 {
		t.Errorf("no network.neighbor without a chassis MAC, got %d", len(neighborEntities(obs)))
	}
	if !localPortUnread(obs, "serial:9:FOC1", "Gi1/0/5") {
		t.Error("local port missing senhub.link.peer_state=unread")
	}
}

func TestResolveLLDPShortPortName(t *testing.T) {
	now := time.Now()
	r := &polledRegistry{byMAC: map[string]registryEntry{}}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	r.recordPolled(deviceIdentity{ChassisMAC: chassis, SysName: "sw-b"}, "serial:9:SN1", time.Minute, now)
	r.cdp.recordPorts("serial:9:SN1", []ifaceRow{{Index: "1", Name: "GigabitEthernet1/0/1"}}, now.Add(time.Hour))

	id, ifName, ok := r.resolveLLDP(deviceIdentity{ChassisMAC: chassis}, "Gi1/0/1", now)
	if !ok || id != "serial:9:SN1" || ifName != "GigabitEthernet1/0/1" {
		t.Fatalf("resolveLLDP = %q, %q, %v; want serial:9:SN1, GigabitEthernet1/0/1, true", id, ifName, ok)
	}
}

func TestResolveLLDPAmbiguousShortKey(t *testing.T) {
	now := time.Now()
	r := &polledRegistry{byMAC: map[string]registryEntry{}}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	r.recordPolled(deviceIdentity{ChassisMAC: chassis}, "serial:9:SN1", time.Minute, now)
	// Both names abbreviate to gi1/0/1: the key is ambiguous and resolves nothing.
	r.cdp.recordPorts("serial:9:SN1", []ifaceRow{
		{Index: "1", Name: "GigabitEthernet1/0/1"},
		{Index: "2", Name: "Gi1/0/1"},
	}, now.Add(time.Hour))

	if _, _, ok := r.resolveLLDP(deviceIdentity{ChassisMAC: chassis}, "GigabitEthernet 1/0/1", now); ok {
		t.Fatal("ambiguous abbreviated key must not resolve")
	}
}

func TestResolveLLDPExpiredPortTable(t *testing.T) {
	now := time.Now()
	r := &polledRegistry{byMAC: map[string]registryEntry{}}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	r.recordPolled(deviceIdentity{ChassisMAC: chassis}, "serial:9:SN1", time.Minute, now)
	r.cdp.recordPorts("serial:9:SN1", []ifaceRow{{Index: "1", Name: "GigabitEthernet1/0/1"}}, now.Add(-time.Hour))

	// An expired table is an unread one: the advertised name is kept.
	if id, ifName, ok := r.resolveLLDP(deviceIdentity{ChassisMAC: chassis}, "Gi1/0/1", now); !ok || id != "serial:9:SN1" || ifName != "Gi1/0/1" {
		t.Fatalf("resolveLLDP = %q, %q, %v; want serial:9:SN1, Gi1/0/1, true", id, ifName, ok)
	}
}

func TestResolveLLDPPortNotPublished(t *testing.T) {
	now := time.Now()
	r := &polledRegistry{byMAC: map[string]registryEntry{}}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	r.recordPolled(deviceIdentity{ChassisMAC: chassis}, "serial:9:SN1", time.Minute, now)
	r.cdp.recordPorts("serial:9:SN1", []ifaceRow{{Index: "1", Name: "GigabitEthernet1/0/1"}}, now.Add(time.Hour))

	if _, _, ok := r.resolveLLDP(deviceIdentity{ChassisMAC: chassis}, "Gi1/0/9", now); ok {
		t.Fatal("a port the polled device does not publish must not resolve")
	}
}

func TestResolveLLDPNilRegistry(t *testing.T) {
	var r *polledRegistry
	if _, _, ok := r.resolveLLDP(deviceIdentity{ChassisMAC: []byte{1, 2, 3, 4, 5, 6}}, "Gi0/1", time.Now()); ok {
		t.Fatal("nil registry must not resolve")
	}
}

func TestNeighborEntityDedupLLDPThenFDB(t *testing.T) {
	self := lldpTestSelf()
	ifaces := []ifaceRow{{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp}}
	topo := lldpTopology{Neighbors: []lldpNeighbor{
		lldpTestNeighbor([]byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}, "Gi0/1"),
	}}
	never := func(n deviceIdentity, remotePort string) (string, string, bool) { return "", "", false }
	obs := buildObservation(self, topo, nil, ifaces, nil, never)

	// The FDB/ARP path builds the same neighbour id with richer attributes.
	id := map[string]any{idKeyNetworkDevice: "serial:9:FOC1", idKeyNeighborMAC: "AA-BB-CC-DD-EE-FF"}
	upsertNeighborEntity(&obs, entity.Entity{
		Type:           entityTypeNetworkNeighbor,
		ID:             id,
		Scope:          entity.ScopeSNMPFDB,
		Attributes:     map[string]any{attrNeighborAddresses: []string{"10.0.0.2"}},
		Cadence:        entity.NeighborLiveness,
		RetireByExpiry: true,
	})

	neigh := neighborEntities(obs)
	if len(neigh) != 1 {
		t.Fatalf("neighbor entities = %d, want 1 (no duplicate)", len(neigh))
	}
	if neigh[0].Scope != entity.ScopeSNMPFDB {
		t.Errorf("the FDB entity should replace the LLDP one, got scope %v", neigh[0].Scope)
	}
}

// One unpolled neighbour seen on two local ports (a LAG toward it): one
// entity, one neighbor_of per local port.
func TestBuildObservation_LLDPUnresolvedNeighborOnTwoPorts(t *testing.T) {
	self := lldpTestSelf()
	ifaces := []ifaceRow{
		{Index: "5", Name: "Gi1/0/5", OperStatus: ifOperUp},
		{Index: "6", Name: "Gi1/0/6", OperStatus: ifOperUp},
	}
	chassis := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	second := lldpTestNeighbor(chassis, "Gi0/2")
	second.LocalPortNum = "6"
	topo := lldpTopology{Neighbors: []lldpNeighbor{lldpTestNeighbor(chassis, "Gi0/1"), second}}
	never := func(n deviceIdentity, remotePort string) (string, string, bool) { return "", "", false }
	obs := buildObservation(self, topo, nil, ifaces, nil, never)

	if n := len(neighborEntities(obs)); n != 1 {
		t.Fatalf("neighbor entities = %d, want 1", n)
	}
	if n := len(neighborOfRelations(obs)); n != 2 {
		t.Fatalf("neighbor_of relations = %d, want 2 (one per local port)", n)
	}
}
