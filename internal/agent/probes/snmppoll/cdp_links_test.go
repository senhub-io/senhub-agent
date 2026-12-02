package snmppoll

import (
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/entity"
)

func ifaceEntity(selfID, name string, attrs map[string]any) entity.Entity {
	if attrs == nil {
		attrs = map[string]any{}
	}
	return entity.Entity{
		Type:       entityTypeNetworkInterface,
		ID:         interfacePortKey(selfID, name),
		Attributes: attrs,
	}
}

func rel(selfID, selfPort, peerID, peerPort string) entity.Relation {
	return entity.Relation{
		Type:     relConnectedTo,
		FromType: entityTypeNetworkInterface,
		FromID:   interfacePortKey(selfID, selfPort),
		ToType:   entityTypeNetworkInterface,
		ToID:     interfacePortKey(peerID, peerPort),
	}
}

func TestAppendCDPLinksAddsLink(t *testing.T) {
	obs := &entity.Observation{Entities: []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", nil)}}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "sw-b", Port: "Gi1/0/2"}}
	resolve := func(n cdpNeighbor) (string, string, bool) { return "sw-b", "Gi1/0/2", true }

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
	if len(obs.Relations) != 1 {
		t.Fatalf("relations = %d, want 1", len(obs.Relations))
	}
	want := rel("sw-a", "Gi1/0/1", "sw-b", "Gi1/0/2")
	if !reflect.DeepEqual(obs.Relations[0], want) {
		t.Fatalf("relation = %+v, want %+v", obs.Relations[0], want)
	}
	if len(obs.Entities) != 1 {
		t.Fatalf("entities = %d, want 1", len(obs.Entities))
	}
}

func TestAppendCDPLinksSkipsIdenticalLLDPLink(t *testing.T) {
	obs := &entity.Observation{
		Entities:  []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", nil)},
		Relations: []entity.Relation{rel("sw-a", "Gi1/0/1", "sw-b", "Gi1/0/2")},
	}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "sw-b", Port: "Gi1/0/2"}}
	resolve := func(n cdpNeighbor) (string, string, bool) { return "sw-b", "Gi1/0/2", true }

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
	if len(obs.Relations) != 1 {
		t.Fatalf("relations = %d, want 1", len(obs.Relations))
	}
}

func TestAppendCDPLinksSameLocalPortOtherNeighbour(t *testing.T) {
	obs := &entity.Observation{
		Entities:  []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", nil)},
		Relations: []entity.Relation{rel("sw-a", "Gi1/0/1", "sw-b", "Gi1/0/2")},
	}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "core-1", Port: "Gi1/0/24"}}
	resolve := func(n cdpNeighbor) (string, string, bool) { return "core-1", "Gi1/0/24", true }

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
	if len(obs.Relations) != 2 {
		t.Fatalf("relations = %d, want 2", len(obs.Relations))
	}
	if !reflect.DeepEqual(obs.Relations[1], rel("sw-a", "Gi1/0/1", "core-1", "Gi1/0/24")) {
		t.Fatalf("relation = %+v", obs.Relations[1])
	}
}

func TestAppendCDPLinksUnresolvedMarksPeerUnread(t *testing.T) {
	shared := map[string]any{"speed": 1000}
	obs := &entity.Observation{Entities: []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", shared)}}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "unpolled", Port: "Gi1/0/2"}}
	resolve := func(n cdpNeighbor) (string, string, bool) { return "", "", false }

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 1 {
		t.Fatalf("unresolved = %d, want 1", got)
	}
	if len(obs.Relations) != 0 {
		t.Fatalf("relations = %d, want 0", len(obs.Relations))
	}
	attrs := obs.Entities[0].Attributes
	if attrs[attrLinkPeerState] != peerStateUnread {
		t.Fatalf("peer_state = %v, want %q", attrs[attrLinkPeerState], peerStateUnread)
	}
	if _, polluted := shared[attrLinkPeerState]; polluted {
		t.Fatal("shared attribute map was mutated")
	}
	if attrs["speed"] != 1000 {
		t.Fatal("existing attribute lost")
	}
}

func TestAppendCDPLinksSkipsDownPort(t *testing.T) {
	obs := &entity.Observation{Entities: []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", nil)}}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: 2}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "sw-b", Port: "Gi1/0/2"}}
	called := false
	resolve := func(n cdpNeighbor) (string, string, bool) {
		called = true
		return "sw-b", "Gi1/0/2", true
	}

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
	if len(obs.Relations) != 0 {
		t.Fatalf("relations = %d, want 0", len(obs.Relations))
	}
	if called {
		t.Fatal("resolve called for a down port")
	}
	if _, marked := obs.Entities[0].Attributes[attrLinkPeerState]; marked {
		t.Fatal("down port was marked unread")
	}
}

func TestAppendCDPLinksSkipsSelfResolution(t *testing.T) {
	obs := &entity.Observation{Entities: []entity.Entity{ifaceEntity("sw-a", "Gi1/0/1", nil)}}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{{LocalIfIndex: 1, DeviceID: "sw-a", Port: "Gi1/0/5"}}
	resolve := func(n cdpNeighbor) (string, string, bool) { return "sw-a", "Gi1/0/5", true }

	if got := appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve); got != 0 {
		t.Fatalf("unresolved = %d, want 0", got)
	}
	if len(obs.Relations) != 0 {
		t.Fatalf("relations = %d, want 0", len(obs.Relations))
	}
}

func TestAppendCDPLinksNeverCreatesEntities(t *testing.T) {
	obs := &entity.Observation{}
	ifaces := []ifaceRow{{Index: "1", Name: "Gi1/0/1", OperStatus: ifOperUp}}
	cdp := []cdpNeighbor{
		{LocalIfIndex: 1, DeviceID: "sw-b", Port: "Gi1/0/2"},
		{LocalIfIndex: 1, DeviceID: "unpolled", Port: "Gi1/0/2"},
	}
	resolve := func(n cdpNeighbor) (string, string, bool) {
		if n.DeviceID == "sw-b" {
			return "sw-b", "Gi1/0/2", true
		}
		return "", "", false
	}

	appendCDPLinks(obs, "sw-a", cdp, ifaces, resolve)
	if len(obs.Entities) != 0 {
		t.Fatalf("entities = %d, want 0", len(obs.Entities))
	}
}

func TestCDPSeedsDeduplicates(t *testing.T) {
	cdp := []cdpNeighbor{
		{DeviceID: "sw-a", MgmtIP: "192.0.2.10"},
		{DeviceID: "sw-b", MgmtIP: "192.0.2.10"},
		{DeviceID: "sw-b", MgmtIP: ""},
		{DeviceID: "core-1", MgmtIP: "192.0.2.11"},
	}
	got := cdpSeeds(cdp)
	want := []string{"192.0.2.10", "192.0.2.11"}
	if len(got) != len(want) {
		t.Fatalf("seeds = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("seeds = %v, want %v", got, want)
		}
	}
}
