package snmppoll

import (
	"senhub-agent.go/internal/agent/services/entity"
)

// lldpResolver maps an LLDP neighbour and its advertised remote port name to
// the network.device id of the polled device behind it and the interface name
// that device publishes for that port. ok=false means no connected_to edge
// can be asserted (unknown device or unknown port).
type lldpResolver func(n deviceIdentity, remotePort string) (string, string, bool)

// appendLLDPLinks adds a connected_to edge for each LLDP neighbour that
// resolves to a polled device and one of its ports. A neighbour that does not
// resolve gets no edge: when its chassis is a usable MAC it is emitted as a
// bare network.neighbor entity with a neighbor_of relation to the local port,
// and the local port is marked senhub.link.peer_state=unread in every case.
func appendLLDPLinks(obs *entity.Observation, selfID string, self deviceIdentity, topo lldpTopology, ifIndexName map[string]string, ifOperByName map[string]int, resolve lldpResolver) {
	// The device seen through its own LLDP table resolves by its LLDP chassis
	// MAC, which may differ from the SNMP identity MAC it is keyed by.
	selfLLDPID := resolveDeviceID(deviceIdentity{ChassisMAC: self.ChassisMAC})
	neighborSeen := map[string]bool{}
	for _, n := range topo.Neighbors {
		if raw := resolveDeviceID(neighborIdentity(n)); raw != "" && (raw == selfID || raw == selfLLDPID) {
			continue
		}
		localIf := ifIndexName[n.LocalPortNum]
		if localIf == "" {
			localIf = topo.Local.Ports[n.LocalPortNum]
		}
		remoteIf := namedPortID(n.PortIdSubtype, n.PortId)
		if localIf == "" || remoteIf == "" {
			continue
		}
		// A device can keep a neighbour in its LLDP table until the entry's
		// TTL runs out after the link went down; a port that is not up
		// carries no link, so the adjacency is not asserted. An unread
		// status keeps the link.
		if st := ifOperByName[localIf]; st != 0 && st != ifOperUp {
			continue
		}
		nID, ifName, ok := resolve(neighborIdentity(n), remoteIf)
		if ok && (nID == selfID || (selfLLDPID != "" && nID == selfLLDPID)) {
			continue
		}
		if ok {
			from := interfacePortKey(selfID, localIf)
			to := interfacePortKey(nID, ifName)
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
			continue
		}
		markPeerUnread(obs, selfID, localIf)
		ni := neighborIdentity(n)
		if !usableChassisMAC(ni.ChassisMAC) {
			continue
		}
		mac := entity.CanonicalMAC(ni.ChassisMAC)
		if neighborSeen[mac] {
			continue
		}
		neighborSeen[mac] = true
		id := map[string]any{idKeyNetworkDevice: selfID, idKeyNeighborMAC: mac}
		upsertNeighborEntity(obs, entity.Entity{
			Type:  entityTypeNetworkNeighbor,
			ID:    id,
			Scope: entity.ScopeSNMPLLDP,
		})
		rel := entity.Relation{
			Type:     relNeighborOf,
			FromType: entityTypeNetworkNeighbor,
			FromID:   id,
			ToType:   entityTypeNetworkInterface,
			ToID:     interfacePortKey(selfID, localIf),
		}
		if !hasRelation(obs, rel) {
			obs.Relations = append(obs.Relations, rel)
		}
	}
}

// upsertNeighborEntity appends a network.neighbor entity, or replaces the one
// already at the same position when another path (LLDP vs FDB/ARP) built the
// same id — the final observation never holds two entities with the same type
// and id.
func upsertNeighborEntity(obs *entity.Observation, e entity.Entity) {
	if i := indexOfEntity(obs.Entities, e.Type, e.ID); i >= 0 {
		obs.Entities[i] = e
		return
	}
	obs.Entities = append(obs.Entities, e)
}

// indexOfEntity returns the position of the entity with the given type and id,
// or -1.
func indexOfEntity(entities []entity.Entity, typ string, id map[string]any) int {
	for i := range entities {
		if entities[i].Type == typ && sameID(entities[i].ID, id) {
			return i
		}
	}
	return -1
}

// hasRelation reports whether the observation already holds the exact relation.
func hasRelation(obs *entity.Observation, r entity.Relation) bool {
	for _, x := range obs.Relations {
		if x.Type != r.Type || x.FromType != r.FromType || x.ToType != r.ToType {
			continue
		}
		if sameID(x.FromID, r.FromID) && sameID(x.ToID, r.ToID) {
			return true
		}
	}
	return false
}
