package snmppoll

import (
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

// When the id of a polled device changes while the device stays the same
// (a stack whose chassis MAC follows a new master, an id precedence change
// across an upgrade), the entities the previous id owned are retired
// explicitly with the reason rekeyed: the device, its interfaces, routes,
// neighbours and every other entity keyed on that id. Left alone they would
// die of liveness expiry with no reason, and a consumer would read hundreds
// of things gone at once. The previous sweep is held in memory only: an id
// that changes while the agent is stopped retires by expiry.
//
// Declared migrations are the announced flavour of the same move: when the
// 0.7.2 or the legacy precedence would have keyed the device differently,
// a RekeyAnnouncer draws the same_as alias from the new id to the old one
// for a few cycles, publishes the delete of the old device one cycle after
// the alias (so the consumer can resolve the alias against a live target),
// and leaves a persistent marker so a restart does not announce it again.
// The entities the old id owned follow from that same cycle.

// rekeyMigrationDelay is the number of observation cycles a migration batch
// waits before its first publication: the first cycle carries the same_as
// alias alone, and the announcer publishes the delete of the old device on
// its second Announce call, the cycle the owned entities follow in.
const rekeyMigrationDelay = 1

// legacyDeviceID is the id the precedence before the chassis MAC moved
// above the engine id gave: serial > engine > mac > name > mgmt.
func legacyDeviceID(id deviceIdentity) string {
	switch {
	case strings.TrimSpace(id.Serial) != "" && strings.TrimSpace(id.VendorPEN) != "":
		return "serial:" + strings.TrimSpace(id.VendorPEN) + ":" + strings.TrimSpace(id.Serial)
	case len(id.EngineID) > 0:
		return "engine:" + hex.EncodeToString(id.EngineID)
	case len(id.ChassisMAC) > 0:
		return "mac:" + macHex(id.ChassisMAC)
	case strings.TrimSpace(id.SysName) != "":
		return "name:" + strings.TrimSpace(id.SysName)
	case strings.TrimSpace(id.MgmtIP) != "":
		return "mgmt:" + canonIP(id.MgmtIP)
	default:
		return ""
	}
}

// id072DeviceID is the id the 0.7.2 precedence gave the same identity:
// serial > LLDP chassis MAC > engine > name > mgmt — the resolveDeviceID of
// 0.7.2 applied to the polled device's ChassisMAC.
func id072DeviceID(id deviceIdentity) string {
	return resolveDeviceID(id)
}

// sameLogicalDevice reports whether two sweeps of one target read the same
// device: same sysName or a chassis serial in common. A hardware
// replacement under the same name counts as the same device. The engine id
// is no evidence: a configuration copied to another switch carries it.
func sameLogicalDevice(a, b deviceIdentity) bool {
	if n := strings.TrimSpace(a.SysName); n != "" && n == strings.TrimSpace(b.SysName) {
		return true
	}
	for _, x := range a.ChassisSerials {
		for _, y := range b.ChassisSerials {
			if x == y {
				return true
			}
		}
	}
	return false
}

type rekeyBatch struct {
	entities []entity.Entity
	left     int
	// delay is the number of cycles to wait before the first publication;
	// announceRekey decrements it before publishing. Zero (the previous
	// behaviour) publishes on the next cycle.
	delay  int
	reason string
}

// armRekey compares a published sweep with the previously published one
// and with the declared spellings (0.7.2 and legacy), and queues the
// entities a previous id owned. A degraded sweep (a walk failed, the budget
// cut it, an identity walk did not answer) is recorded but never compared: a
// lower rung read through a timeout would retire a device that did not
// change. A complete sweep after a degraded first one does compare, so the
// id that first sweep published is retired once the device reads in full.
func (s *snmpEntitySource) armRekey(res sweepResult, degraded bool, now time.Time) {
	if res.deviceID == "" {
		return
	}
	s.rekeyMu.Lock()
	prev, hadPrev := s.rekeyBase, s.rekeyHaveBase
	s.rekeyBase, s.rekeyHaveBase = res, true
	if degraded {
		s.rekeyMu.Unlock()
		return
	}
	s.rekeyMu.Unlock()

	current := s.buildQuiet(res, now)
	ambiguousPrev := s.registry != nil && s.registry.isAmbiguous(prev.deviceID)
	var retired []entity.Entity
	if hadPrev && prev.deviceID != res.deviceID && sameLogicalDevice(prev.self, res.self) && !ambiguousPrev {
		retired = ownedBy(droppedEntities(s.buildQuiet(prev, now), current), prev.deviceID)
		s.moduleLogger.Info().Str("target", s.cfg.Target).
			Str("previous_device_id", prev.deviceID).Str("device_id", res.deviceID).
			Int("retired", len(retired)).
			Msg("device id changed for the same device; retiring the previous id as rekeyed")
	}
	// Declared migrations: the 0.7.2 and legacy spellings of this device's
	// id, each announced once per target. The entities the old id owned are
	// retired only when the announcer still answers SameAs (its persistent
	// marker otherwise says it was already announced), and only from the
	// cycle the announcer publishes the old device's delete.
	//
	// On a fresh install the old keys were never emitted by this agent, so
	// the aliases would point at identities that never existed; the
	// one-shot decision taken at start forbids them there. The path above,
	// where the id changed for the same device between two sweeps, is a
	// live observation and stays as it is.
	var migrated []entity.Entity
	// An established id that turned ambiguous (its value now resolves to
	// two distinct devices) migrates like a declared spelling when this
	// target was its only publisher: a live observation, not subject to the
	// one-shot identity-migration switch. Published by another target too,
	// the id is simply retired; published by nobody, nothing happens.
	if s.registry != nil && hadPrev && prev.deviceID != res.deviceID && ambiguousPrev {
		target := net.JoinHostPort(s.cfg.Target, strconv.Itoa(int(s.cfg.Port)))
		publishedBySelf, publishedByOther := false, false
		for _, t := range s.registry.publishers(prev.deviceID) {
			if t == target {
				publishedBySelf = true
			} else {
				publishedByOther = true
			}
		}
		switch {
		case publishedBySelf && !publishedByOther:
			if ann := s.armMigration(prev.deviceID, res.deviceID, true); ann != nil {
				if _, ok := ann.SameAs(); !ok {
					break
				}
				migrated = append(migrated, ownedBy(droppedEntities(s.buildQuiet(prev, now), current), prev.deviceID)...)
			}
		case publishedByOther:
			retired = append(retired, ownedBy(droppedEntities(s.buildQuiet(prev, now), current), prev.deviceID)...)
		}
	}
	olds := []string{id072DeviceID(res.self), legacyDeviceID(res.self)}
	if !entity.IdentityMigrationsAllowed() {
		olds = nil
	}
	for _, old := range olds {
		if old == "" || old == res.deviceID || (hadPrev && old == prev.deviceID) {
			continue
		}
		// A shared old id (an engine id copied with a configuration) must
		// not be migrated by two targets at once: two same_as aliases
		// toward one old id would let the consumer group them and retire
		// each other's entities. The registry records this target's
		// proposal; while it warms up nothing is armed, so every target
		// gets to propose before any of them migrates. A migration already
		// armed before the ambiguity appeared is left to finish: an alias
		// already emitted is not taken back.
		if s.registry != nil {
			target := net.JoinHostPort(s.cfg.Target, strconv.Itoa(int(s.cfg.Port)))
			ambiguous, firstWarn := s.registry.proposeLegacy(old, target, s.interval, now)
			if s.registry.warming(now) {
				continue
			}
			if ambiguous {
				if firstWarn {
					s.moduleLogger.Warn().Str("target", s.cfg.Target).
						Str("legacy_device_id", old).Str("device_id", res.deviceID).
						Msg("legacy device id shared by several targets; not migrating it")
				}
				continue
			}
		}
		ann := s.armMigration(old, res.deviceID, false)
		if ann == nil {
			continue
		}
		if _, ok := ann.SameAs(); !ok {
			continue
		}
		oldRes := res
		oldRes.deviceID = old
		migrated = append(migrated, ownedBy(droppedEntities(s.buildQuiet(oldRes, now), current), old)...)
	}
	if len(retired) > 0 {
		s.rekeyMu.Lock()
		s.rekeyBatches = append(s.rekeyBatches, rekeyBatch{entities: dedupeEntities(retired), left: entity.RekeyAnnounceCycles, reason: entity.ReasonRekeyed})
		s.rekeyMu.Unlock()
	}
	if len(migrated) > 0 {
		s.rekeyMu.Lock()
		s.rekeyBatches = append(s.rekeyBatches, rekeyBatch{entities: dedupeEntities(migrated), left: entity.RekeyAnnounceCycles, delay: rekeyMigrationDelay, reason: entity.ReasonRekeyed})
		s.rekeyMu.Unlock()
	}
}

// armMigration arms the announcer of one migration, once per old id per
// target. It returns nil when that old id was already armed. live marks an
// observed identity change (the id really was emitted before), which is
// exempt from the fresh-install decision.
func (s *snmpEntitySource) armMigration(oldID, newID string, live bool) *entity.RekeyAnnouncer {
	s.rekeyMu.Lock()
	defer s.rekeyMu.Unlock()
	if s.migrations == nil {
		s.migrations = map[string]*entity.RekeyAnnouncer{}
	}
	if _, done := s.migrations[oldID]; done {
		return nil
	}
	ann := entity.NewRekeyAnnouncerWithIDs(
		entity.TypeNetworkDevice,
		map[string]any{idKeyNetworkDevice: oldID},
		entity.TypeNetworkDevice,
		map[string]any{idKeyNetworkDevice: newID},
	)
	if live {
		ann.Live()
	}
	s.migrations[oldID] = ann
	return ann
}

// announceMigrations advances every armed declared migration, once per
// successful observation cycle: the same_as alias is appended to the
// observation while its window is open, and Announce publishes the delete
// of the old device one cycle after the alias started, then stops on its
// own and leaves the persistent marker.
func (s *snmpEntitySource) announceMigrations(obs *entity.Observation) {
	s.rekeyMu.Lock()
	anns := make([]*entity.RekeyAnnouncer, 0, len(s.migrations))
	oldIDs := make(map[string]struct{}, len(s.migrations))
	for old, a := range s.migrations {
		anns = append(anns, a)
		oldIDs[old] = struct{}{}
	}
	s.rekeyMu.Unlock()

	// A rekey migration supersedes a chassis alias pointing at the old
	// id: the consumer keeps only one relation per (type, from, to) so
	// the alias would shadow the migration same_as, and the old device
	// is being deleted anyway. Drop such aliases both while the
	// announcement window is open and after it closes.
	kept := obs.Relations[:0]
	for _, rel := range obs.Relations {
		if rel.Attributes["basis"] == "lldp_chassis" {
			if _, ok := oldIDs[fmt.Sprint(rel.ToID[idKeyNetworkDevice])]; ok {
				continue
			}
		}
		kept = append(kept, rel)
	}
	obs.Relations = kept
	for _, a := range anns {
		if rel, ok := a.SameAs(); ok {
			obs.Relations = append(obs.Relations, rel)
		}
		a.Announce()
	}
}

// ownedBy keeps the entities whose identity carries deviceID: an entity
// keyed on something else (a neighbour device, a network.address) is
// emitted by the new id too and must not be retired.
func ownedBy(in []entity.Entity, deviceID string) []entity.Entity {
	var out []entity.Entity
	for _, e := range in {
		if e.ID[idKeyNetworkDevice] == deviceID {
			out = append(out, e)
		}
	}
	return out
}

// announceRekey publishes each queued retirement once per observation
// cycle, for entity.RekeyAnnounceCycles cycles: a delete can be dropped
// under backpressure, and the consumer's delete is idempotent. Each batch
// counts its own cycles, and a batch is never changed once queued, so the
// publisher reads it without the lock. A batch with a delay waits that many
// cycles first (a declared migration waits for the announcer to publish the
// old device's delete).
func (s *snmpEntitySource) announceRekey() {
	s.rekeyMu.Lock()
	batches := make([]rekeyBatch, 0, len(s.rekeyBatches))
	kept := s.rekeyBatches[:0:0]
	for _, b := range s.rekeyBatches {
		if b.delay > 0 {
			b.delay--
			kept = append(kept, b)
			continue
		}
		batches = append(batches, b)
		if b.left--; b.left > 0 {
			kept = append(kept, b)
		}
	}
	s.rekeyBatches = kept
	s.rekeyMu.Unlock()
	for _, b := range batches {
		for i := range b.entities {
			e := b.entities[i]
			s.publish(entity.Event{Kind: entity.EntityDelete, Entity: &e, DeleteReason: b.reason})
		}
	}
}

func dedupeEntities(in []entity.Entity) []entity.Entity {
	seen := make(map[string]bool, len(in))
	out := make([]entity.Entity, 0, len(in))
	for _, e := range in {
		k := entityIdentity(e)
		if !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	return out
}

// retirePreviousVersionRoutes retires, once per device and process, the
// routes an agent without the system-route filter would have published from
// the same complete read and this one does not: the routes an earlier version
// left in the consumer's graph. Only routes keyed on deviceID and absent from
// the current observation are retired, so a route still published never is.
// A delete for a route the consumer never held is a no-op there, so a fresh
// install costs nothing.
func (s *snmpEntitySource) retirePreviousVersionRoutes(deviceID string, previous, current entity.Observation) {
	if deviceID == "" {
		return
	}
	s.rekeyMu.Lock()
	if s.previousRoutesRetired == nil {
		s.previousRoutesRetired = map[string]bool{}
	}
	done := s.previousRoutesRetired[deviceID]
	s.previousRoutesRetired[deviceID] = true
	s.rekeyMu.Unlock()
	if done {
		return
	}
	var routes []entity.Entity
	for _, e := range ownedBy(droppedEntities(previous, current), deviceID) {
		if e.Type == entityTypeNetworkRoute {
			routes = append(routes, e)
		}
	}
	if len(routes) == 0 {
		return
	}
	s.moduleLogger.Info().Str("target", s.cfg.Target).Str("device_id", deviceID).Int("routes", len(routes)).
		Msg("retiring the system routes an earlier version published as excluded_by_config")
	s.rekeyMu.Lock()
	s.rekeyBatches = append(s.rekeyBatches, rekeyBatch{entities: dedupeEntities(routes), left: entity.RekeyAnnounceCycles, reason: entity.ReasonExcludedByConfig})
	s.rekeyMu.Unlock()
}
