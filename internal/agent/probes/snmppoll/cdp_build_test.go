package snmppoll

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

func TestBuildDrawsCDPLinkToAPolledDevice(t *testing.T) {
	s := resolveTestSource(t, false)
	s.registry = newPolledRegistry()
	now := time.Now()
	const peer = "serial:9:CORE1"
	s.registry.recordPolled(deviceIdentity{SysName: "core-1", MgmtIP: "192.0.2.30"}, peer, time.Minute, now)
	s.registry.recordPortStates(peer, []ifaceRow{{Index: "24", Name: "Gi1/0/24", Descr: "GigabitEthernet1/0/24", OperStatus: ifOperUp}}, time.Minute, now)

	res := sweepResult{
		deviceID: "serial:9:SW1",
		ifaces:   []ifaceRow{{Index: "3", Name: "Gi1/0/1", OperStatus: ifOperUp}, {Index: "4", Name: "Gi1/0/2", OperStatus: ifOperUp}},
		topo: lldpTopology{CDP: []cdpNeighbor{
			{LocalIfIndex: 3, DeviceID: "core-1", Port: "GigabitEthernet1/0/24", MgmtIP: "192.0.2.30"},
			{LocalIfIndex: 4, DeviceID: "phone-1", Port: "Port 1"},
		}},
	}
	obs, _ := s.build(res, now)

	found := false
	for _, rel := range obs.Relations {
		if rel.Type != relConnectedTo {
			continue
		}
		if rel.FromID[idKeyNetworkDevice] == "serial:9:SW1" && rel.FromID[idKeyInterfaceName] == "Gi1/0/1" &&
			rel.ToID[idKeyNetworkDevice] == peer && rel.ToID[idKeyInterfaceName] == "Gi1/0/24" {
			found = true
		}
		if rel.FromID[idKeyInterfaceName] == "Gi1/0/2" {
			t.Errorf("unresolved CDP neighbour drew a link: %+v", rel)
		}
	}
	if !found {
		t.Fatalf("no connected_to Gi1/0/1 -> %s Gi1/0/24 in %+v", peer, obs.Relations)
	}
	if got := s.CDPUnresolved(); got != 1 {
		t.Errorf("CDPUnresolved = %d, want 1", got)
	}
}

func TestBuildDropsPeerStateOnceTheCDPNeighbourResolves(t *testing.T) {
	s := resolveTestSource(t, false)
	s.registry = newPolledRegistry()
	now := time.Now()
	const peer = "serial:9:CORE1"
	res := sweepResult{
		deviceID: "serial:9:SW1",
		ifaces:   []ifaceRow{{Index: "3", Name: "Gi1/0/1", OperStatus: ifOperUp}},
		topo:     lldpTopology{CDP: []cdpNeighbor{{LocalIfIndex: 3, DeviceID: "core-1", Port: "Gi1/0/24"}}},
	}
	peerState := func(obs entity.Observation) any {
		for _, e := range obs.Entities {
			if e.Type == entityTypeNetworkInterface && e.ID[idKeyInterfaceName] == "Gi1/0/1" {
				return e.Attributes[attrLinkPeerState]
			}
		}
		return nil
	}

	first, _ := s.build(res, now)
	if got := peerState(first); got != peerStateUnread {
		t.Fatalf("first pass peer_state = %v, want %q", got, peerStateUnread)
	}

	s.registry.recordPolled(deviceIdentity{SysName: "core-1"}, peer, time.Minute, now)
	s.registry.recordPortStates(peer, []ifaceRow{{Index: "24", Name: "Gi1/0/24", OperStatus: ifOperUp}}, time.Minute, now)
	second, _ := s.build(res, now.Add(time.Second))
	if got := peerState(second); got == peerStateUnread {
		t.Fatalf("second pass still marks the port unread after its neighbour resolved")
	}
	linked := false
	for _, rel := range second.Relations {
		if rel.Type == relConnectedTo && rel.ToID[idKeyNetworkDevice] == peer {
			linked = true
		}
	}
	if !linked {
		t.Fatal("second pass drew no link to the resolved neighbour")
	}
}
