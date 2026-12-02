package snmppoll

import (
	"fmt"
	"strconv"

	"senhub-agent.go/internal/agent/services/entity"
)

// collectCDP walks the CDP cache table. A device without CDP answers an
// empty table, which is not an error.
func collectCDP(client snmpClient) ([]cdpNeighbor, error) {
	binds, err := client.WalkRaw(cdpCacheEntry)
	if err != nil {
		return nil, fmt.Errorf("cdp walk: %w", err)
	}
	return parseCDPNeighbors(binds), nil
}

// appendCDP adds a connected_to edge for each CDP neighbour that resolves
// to a polled device and port, unless LLDP already gave the same link. A
// neighbour that does not resolve gets no edge and no entity: its local
// interface is marked senhub.link.peer_state=unread and it is counted. It
// returns how many neighbours were left unresolved.
func appendCDPLinks(obs *entity.Observation, selfID string, cdp []cdpNeighbor, ifaces []ifaceRow, resolve func(cdpNeighbor) (string, string, bool)) int {
	byIndex := make(map[string]ifaceRow, len(ifaces))
	for _, ifc := range ifaces {
		byIndex[ifc.Index] = ifc
	}

	unresolved := 0
	for _, n := range cdp {
		ifc, ok := byIndex[strconv.Itoa(n.LocalIfIndex)]
		if !ok || ifc.Name == "" {
			continue
		}
		if ifc.OperStatus != 0 && ifc.OperStatus != ifOperUp {
			continue
		}
		id, remotePort, ok := resolve(n)
		if !ok {
			markCDPPeerUnread(obs, selfID, ifc.Name)
			unresolved++
			continue
		}
		if id == selfID {
			continue
		}
		from := interfacePortKey(selfID, ifc.Name)
		to := interfacePortKey(id, remotePort)
		if hasConnectedTo(obs, from, to) {
			continue
		}
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relConnectedTo,
			FromType: entityTypeNetworkInterface,
			FromID:   from,
			ToType:   entityTypeNetworkInterface,
			ToID:     to,
		})
	}
	return unresolved
}

// markCDPPeerUnread flags a local interface's CDP peer as unread, copying
// the attribute map so shared maps are never mutated.
func markCDPPeerUnread(obs *entity.Observation, selfID, ifName string) {
	for i := range obs.Entities {
		e := &obs.Entities[i]
		if e.Type != entityTypeNetworkInterface {
			continue
		}
		if e.ID[idKeyNetworkDevice] != selfID || e.ID[idKeyInterfaceName] != ifName {
			continue
		}
		if _, present := e.Attributes[attrLinkPeerState]; present {
			return
		}
		attrs := make(map[string]any, len(e.Attributes)+1)
		for k, v := range e.Attributes {
			attrs[k] = v
		}
		attrs[attrLinkPeerState] = peerStateUnread
		e.Attributes = attrs
		return
	}
}

// hasConnectedTo reports whether the observation already holds the exact
// connected_to edge between two interfaces.
func hasConnectedTo(obs *entity.Observation, from, to map[string]any) bool {
	for _, r := range obs.Relations {
		if r.Type != relConnectedTo {
			continue
		}
		if r.FromType != entityTypeNetworkInterface || r.ToType != entityTypeNetworkInterface {
			continue
		}
		if sameID(r.FromID, from) && sameID(r.ToID, to) {
			return true
		}
	}
	return false
}

// sameID compares two entity identity maps key by key.
func sameID(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || v != bv {
			return false
		}
	}
	return true
}

// cdpSeeds returns the management addresses CDP advertises, for the
// discovery crawl.
func cdpSeeds(cdp []cdpNeighbor) []string {
	seen := make(map[string]bool)
	var out []string
	for _, n := range cdp {
		if n.MgmtIP == "" || seen[n.MgmtIP] {
			continue
		}
		seen[n.MgmtIP] = true
		out = append(out, n.MgmtIP)
	}
	return out
}
