package snmppoll

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

// polledRegistry reconciles the SAME physical device across SNMP sources so the
// producer emits ONE canonical id per device, never several.
//
// The problem it solves: a device polled directly resolves to its strong id
// (serial:/engine:), but the SAME device seen only through another device's LLDP
// view carries a weak id (mac: from the chassis-id). Those are two nodes for one
// device — and no consumer feature can repair a producer that emits two ids: the
// fix must be producer-side (the exact-identity contract holds in every Toise
// version, so emitting one canonical id is the version-independent answer).
//
// Each polled device registers its chassis MAC under its canonical id; a
// neighbour known by that same MAC then resolves to the canonical id instead of
// minting a mac: shadow. Reconciliation is keyed on the chassis MAC ONLY:
// globally unique and identical in both views. sysName is deliberately NOT a key
// — it is non-unique (default "Switch") and would falsely merge distinct
// devices.
//
// Process-global because each target is an independent probe instance; entries
// carry their own expiry, derived from the cadence of the device that recorded
// them, so a stale mapping (a device renumbered or replaced) is not trusted
// past that device's own sweep rhythm.
type polledRegistry struct {
	mu    sync.Mutex
	byMAC map[string]registryEntry
	// byID holds which target last claimed each resolved device id, so two
	// targets that are visibly different devices yet resolve to one id are
	// reported instead of being merged silently; warnedPairs keeps that
	// report to one per pair.
	byID        map[string]idClaim
	warnedPairs map[string]bool
	// legacy holds, per old id a declared migration would move away from,
	// which target proposed it and until when: an engine id copied with a
	// configuration can be the legacy spelling of two distinct devices, and
	// two same_as aliases toward one old id would let the consumer group
	// them and retire each other's entities.
	legacy map[string]legacyClaim
	// legacyAmbiguous marks old ids that two distinct targets proposed;
	// such an id is never migrated, for the life of the process.
	legacyAmbiguous map[string]bool
	// legacyWarned keeps the ambiguity report to one warning per old id.
	legacyWarned map[string]bool
	// downPorts holds the interfaces a recent sweep read as not up, keyed
	// by device id and interface name, so a link a neighbour still lists
	// can be checked against the far end's own view of its port.
	downPorts map[string]time.Time // value: when the mark expires
	// portsRead is when each device last had its port states read, and
	// unreachable when a sweep of it last failed: together they say how
	// much evidence stands behind the far end of a link.
	portsRead   map[string]time.Time // value: when the reading goes stale
	unreachable map[string]time.Time // value: when the failure is forgotten
	// started is when the registry began filling: the agent's start for
	// the shared one. It is empty then, and fills in the order the probe
	// instances happen to sweep.
	started time.Time
	// ambiguous holds ids two distinct targets resolved to: no target may
	// use them again, for the life of the process and beyond (persisted in
	// ambiguousIDsFile of the state directory). Loaded lazily on first use.
	ambiguous       map[string]bool
	ambiguousLoaded bool
	// stateDir returns the state directory to persist ambiguous ids in, or
	// "" for memory only (tests).
	stateDir func() string
	// persistErr holds the last ambiguous-id persistence failure, handed
	// to the caller once for logging.
	persistErr error
	// loadErr holds the last ambiguous-id read failure (other than a
	// missing file), handed to the caller once for logging.
	loadErr error
	// published holds, per id, which targets published an observation
	// under it and until when — the migration-vs-retire decision when an
	// id turns ambiguous.
	published map[string]map[string]time.Time
	// warmupOverride replaces the interval-derived window in tests.
	warmupOverride time.Duration
	// cdp resolves CDP neighbours, which carry no chassis MAC.
	cdp cdpIndex
}

type registryEntry struct {
	id string
	// expires is when the entry stops being trusted: recorded as
	// now + freshFor(cadence) of the device that recorded it.
	expires time.Time
}

type idClaim struct {
	target  string
	sysName string
	// serials, portMAC and engine are the distinct-device proofs for the
	// claim: each counts only when both sides of the comparison are
	// non-empty. They replace the old chassisMAC (LLDP) criterion, which
	// two devices sharing a bridge address defeat.
	serials []string
	portMAC string
	engine  string
	expires time.Time
}

// legacyClaim is one target's proposal to migrate away from an old id,
// fresh until now + freshFor(cadence) of the proposing source.
type legacyClaim struct {
	target  string
	expires time.Time
}

// maxWarnedPairs bounds the warned-pair memory; past it the set is cleared
// and a still-colliding pair warns once more.
const maxWarnedPairs = 1024

// sharedPolledRegistry is the process-wide registry every snmp_poll entity
// source records into and consults, so a neighbour polled by one probe instance
// reconciles to the canonical id another instance assigned it.
var sharedPolledRegistry = newPolledRegistry()

// ambiguousIDsFile holds one ambiguous id per line in the state directory.
const ambiguousIDsFile = "snmp-ambiguous-ids"

func newPolledRegistry() *polledRegistry {
	return &polledRegistry{
		byMAC:           map[string]registryEntry{},
		byID:            map[string]idClaim{},
		warnedPairs:     map[string]bool{},
		published:       map[string]map[string]time.Time{},
		downPorts:       map[string]time.Time{},
		legacy:          map[string]legacyClaim{},
		legacyAmbiguous: map[string]bool{},
		legacyWarned:    map[string]bool{},
		// Resolved lazily so a state directory configured after process
		// start (EnableRekeyMarkers) is still honoured.
		stateDir: entity.RekeyMarkerDir,
		started:  time.Now(),
	}
}

// effectiveSweepCadence is how often a device is actually swept: a sweep only
// runs inside a metric collection, so the coarser of the probe interval and
// the topology interval bounds it.
func effectiveSweepCadence(probeInterval, topologyInterval time.Duration) time.Duration {
	return max(probeInterval, topologyInterval)
}

// warming reports whether the registry may still be missing devices that
// will be polled shortly after the start. The window is a third of the
// announced entity liveness interval: the consumer expires what is not
// re-asserted within that interval, the last heartbeat before a restart can
// be a third of it old (the re-emission cadence), so holding back for
// another third keeps a missed heartbeat absorbable. Tied to the interval,
// it cannot drift from it; with no detector running there is nothing to
// hold back for.
func (r *polledRegistry) warming(now time.Time) bool {
	return now.Sub(r.started) < r.warmup()
}

// warmupRemaining is how long the warm-up window still has to run.
func (r *polledRegistry) warmupRemaining(now time.Time) time.Duration {
	return min(max(r.warmup()-now.Sub(r.started), 0), r.warmup())
}

func (r *polledRegistry) warmup() time.Duration {
	if r.warmupOverride > 0 {
		return r.warmupOverride
	}
	return entity.ReportInterval() / 3
}

// recordPolled registers a directly-polled device's chassis MAC under its
// canonical id, fresh until now + freshFor(cadence), where cadence is that
// device's effective sweep cadence. No-op when the device exposes no chassis
// MAC (nothing to reconcile a neighbour against) or has no resolved id.
func (r *polledRegistry) recordPolled(self deviceIdentity, canonicalID string, cadence time.Duration, now time.Time) {
	if canonicalID != "" {
		r.cdp.record(self, canonicalID, now.Add(freshFor(cadence)))
	}
	if canonicalID == "" || len(self.ChassisMAC) == 0 {
		return
	}
	key := macHex(self.ChassisMAC)
	if key == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	expires := now.Add(freshFor(cadence))
	// Two sources can record the same device at different cadences (its own
	// sweep and another instance's discovery crawl): the faster one must not
	// cut short the freshness the slower one needs between its sweeps.
	if prev, ok := r.byMAC[key]; ok && prev.id == canonicalID && prev.expires.After(expires) {
		expires = prev.expires
	}
	r.byMAC[key] = registryEntry{id: canonicalID, expires: expires}
	r.evictLocked(now)
}

// canonicalFor returns the canonical id of a directly-polled device whose chassis
// MAC matches the neighbour's, or "" when there is no fresh match. A self-match
// (the neighbour's MAC is the polled device itself) is the caller's concern; this
// only maps MAC → canonical id.
func (r *polledRegistry) canonicalFor(n deviceIdentity, now time.Time) (string, bool) {
	if len(n.ChassisMAC) == 0 {
		return "", false
	}
	key := macHex(n.ChassisMAC)
	if key == "" {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byMAC[key]
	if !ok || now.After(e.expires) {
		return "", false
	}
	return e.id, true
}

// evictLocked drops expired entries. Called under the lock on each
// write so the map cannot grow without bound across device churn.
func (r *polledRegistry) evictLocked(now time.Time) {
	for k, e := range r.byMAC {
		if now.After(e.expires) {
			delete(r.byMAC, k)
		}
	}
	for k, c := range r.byID {
		if now.After(c.expires) {
			delete(r.byID, k)
		}
	}
	for k, c := range r.legacy {
		if now.After(c.expires) {
			delete(r.legacy, k)
		}
	}
	for id, targets := range r.published {
		for t, exp := range targets {
			if now.After(exp) {
				delete(targets, t)
			}
		}
		if len(targets) == 0 {
			delete(r.published, id)
		}
	}
}

// claimID records that target resolved to id. It reports a collision when a
// different target holds a fresh claim on the same id and the two are
// visibly distinct devices (different sysName, chassis serial sets without
// a common element, port MAC, or engine id — each counted only when both
// sides are non-empty). A colliding id is marked ambiguous: no target may
// resolve to it again. The first claimer keeps the id; firstWarn is true
// once per pair.
func (r *polledRegistry) claimID(id, target string, self deviceIdentity, now time.Time) (other idClaim, collided, firstWarn bool) {
	if id == "" || target == "" {
		return idClaim{}, false, false
	}
	name := strings.TrimSpace(self.SysName)
	portMAC := ""
	if self.PortMAC != nil {
		portMAC = macHex(self.PortMAC)
	}
	engine := hex.EncodeToString(self.EngineID)
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.byID[id]; ok && prev.target != target && !now.After(prev.expires) {
		if distinctDeviceClaims(prev, name, self, portMAC, engine) {
			key := pairKey(id, prev.target, target)
			if !r.warnedPairs[key] {
				if len(r.warnedPairs) >= maxWarnedPairs {
					r.warnedPairs = map[string]bool{}
				}
				r.warnedPairs[key] = true
				firstWarn = true
			}
			r.markAmbiguousLocked(id)
			return prev, true, firstWarn
		}
	}
	// claimID is called without a cadence; bound the claim by the default
	// topology cadence.
	r.byID[id] = idClaim{target: target, sysName: name, serials: append([]string(nil), self.ChassisSerials...), portMAC: portMAC, engine: engine, expires: now.Add(freshFor(defaultTopologyInterval))}
	r.evictLocked(now)
	return idClaim{}, false, false
}

// distinctDeviceClaims reports whether two claims on one id are two distinct
// devices. Each difference counts only when both sides are non-empty, so an
// unread value never proves anything.
func distinctDeviceClaims(prev idClaim, name string, self deviceIdentity, portMAC, engine string) bool {
	if prev.sysName != "" && name != "" && prev.sysName != name {
		return true
	}
	if prev.portMAC != "" && portMAC != "" && prev.portMAC != portMAC {
		return true
	}
	if prev.engine != "" && engine != "" && prev.engine != engine {
		return true
	}
	if len(prev.serials) > 0 && len(self.ChassisSerials) > 0 && !shareAnySerial(prev.serials, self.ChassisSerials) {
		return true
	}
	return false
}

// shareAnySerial reports whether the two serial sets have a common element.
// ChassisSerials is already trimmed, sorted and deduplicated.
func shareAnySerial(a, b []string) bool {
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if set[s] {
			return true
		}
	}
	return false
}

// isAmbiguous reports whether id is recorded as shared by two distinct
// devices, in which case no target may resolve to it.
func (r *polledRegistry) isAmbiguous(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadAmbiguousLocked()
	return r.ambiguous[id]
}

// markAmbiguousLocked records id as ambiguous, in memory and in the state
// directory's ambiguous-id file. Called under r.mu.
func (r *polledRegistry) markAmbiguousLocked(id string) {
	r.loadAmbiguousLocked()
	if r.ambiguous[id] {
		return
	}
	r.ambiguous[id] = true
	r.persistAmbiguousLocked(id)
}

// loadAmbiguousLocked reads the persisted ambiguous ids on first use. Called
// under r.mu. An empty state directory (tests) means memory only. A missing
// file is normal; any other read failure is kept in loadErr for the caller
// to log once.
func (r *polledRegistry) loadAmbiguousLocked() {
	if r.ambiguousLoaded {
		return
	}
	r.ambiguousLoaded = true
	r.ambiguous = map[string]bool{}
	dir := ""
	if r.stateDir != nil {
		dir = r.stateDir()
	}
	if dir == "" {
		return
	}
	path := filepath.Join(dir, ambiguousIDsFile)
	// #nosec G304 -- the agent's own state directory
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			r.loadErr = fmt.Errorf("read %s: %w", path, err)
		}
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			r.ambiguous[line] = true
		}
	}
}

// persistAmbiguousLocked appends one id per line to the ambiguous-id file.
// A write failure is kept in persistErr for the caller to log once. Called
// under r.mu.
func (r *polledRegistry) persistAmbiguousLocked(id string) {
	dir := ""
	if r.stateDir != nil {
		dir = r.stateDir()
	}
	// An id built from a device's sysName could carry a line break and
	// write a second, forged id: such an id stays in memory only.
	if dir == "" || strings.ContainsAny(id, "\r\n") {
		return
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		r.persistErr = err
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, ambiguousIDsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		r.persistErr = err
		return
	}
	defer f.Close()
	if _, err := f.WriteString(id + "\n"); err != nil {
		r.persistErr = err
	}
}

// publishedRetention is how long a publication under an id is remembered. It
// must outlast the entity cycle (minutes) by far: a target forgotten between
// two of its own observations would turn a migration into nothing. The
// consumer keeps what a target published for its liveness interval, so an
// hour covers it while bounding the table.
const publishedRetention = time.Hour

// recordPublished notes that target published an observation under id,
// remembered for publishedRetention; it drives the migrate-vs-retire decision
// when an id turns ambiguous.
func (r *polledRegistry) recordPublished(id, target string, now time.Time) {
	if id == "" || target == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.published == nil {
		r.published = map[string]map[string]time.Time{}
	}
	if r.published[id] == nil {
		r.published[id] = map[string]time.Time{}
	}
	r.published[id][target] = now.Add(publishedRetention)
	r.evictLocked(now)
}

// publishers lists the targets that published an observation under id and
// whose publication is still fresh, sorted for a stable result.
func (r *polledRegistry) publishers(id string, now time.Time) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for t, exp := range r.published[id] {
		if !now.After(exp) {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// persistErrOnce hands the latest ambiguous-id persistence failure to the
// caller (which logs it once) and clears it.
func (r *polledRegistry) persistErrOnce() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.persistErr
	r.persistErr = nil
	return err
}

// loadErrOnce hands the latest ambiguous-id read failure to the caller (which
// logs it once) and clears it.
func (r *polledRegistry) loadErrOnce() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.loadErr
	r.loadErr = nil
	return err
}

// proposeLegacy records that target proposes migrating away from oldID,
// fresh until now + freshFor(cadence). It reports ambiguity when a DIFFERENT
// target holds a fresh proposal of the same old id — two devices sharing a
// copied engine id: the old id is then marked ambiguous durably, so neither
// target ever migrates it (the first proposer included, on its next sweep).
// A proposal of an id already marked ambiguous is ambiguous too. firstWarn
// is true once per old id, for the warning the caller logs.
func (r *polledRegistry) proposeLegacy(oldID, target string, cadence time.Duration, now time.Time) (ambiguous, firstWarn bool) {
	if oldID == "" || target == "" {
		return false, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.legacyAmbiguous[oldID] {
		if !r.legacyWarned[oldID] {
			r.legacyWarned[oldID] = true
			return true, true
		}
		return true, false
	}
	if c, ok := r.legacy[oldID]; ok && c.target != target && !now.After(c.expires) {
		r.legacyAmbiguous[oldID] = true
		delete(r.legacy, oldID)
		if !r.legacyWarned[oldID] {
			r.legacyWarned[oldID] = true
			return true, true
		}
		return true, false
	}
	r.legacy[oldID] = legacyClaim{target: target, expires: now.Add(freshFor(cadence))}
	r.evictLocked(now)
	return false, false
}

func pairKey(id, a, b string) string {
	if a > b {
		a, b = b, a
	}
	return id + "\x00" + a + "\x00" + b
}

func portKey(deviceID, ifName string) string { return deviceID + "\x00" + ifName }

// recordPortStates stores which of a swept device's interfaces are not up.
// An interface read as up clears a previous down mark; an unread status
// changes nothing.
//
// Freshness is counted in the sweeping instance's own cadence (silentAfterSweeps
// intervals): one fixed window would call a slow-swept device stale between two
// good sweeps and flip the mark on every cycle.
func (r *polledRegistry) recordPortStates(deviceID string, ifaces []ifaceRow, interval time.Duration, now time.Time) {
	if deviceID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.downPorts == nil {
		r.downPorts = map[string]time.Time{}
	}
	if r.portsRead == nil {
		r.portsRead = map[string]time.Time{}
	}
	until := now.Add(freshFor(interval))
	r.portsRead[deviceID] = until
	r.cdp.recordPorts(deviceID, ifaces, until)
	delete(r.unreachable, deviceID)
	for _, ifc := range ifaces {
		if ifc.Name == "" || ifc.OperStatus == 0 {
			continue
		}
		k := portKey(deviceID, ifc.Name)
		if ifc.OperStatus == ifOperUp {
			delete(r.downPorts, k)
		} else {
			r.downPorts[k] = until
		}
	}
	for k, exp := range r.downPorts {
		if now.After(exp) {
			delete(r.downPorts, k)
		}
	}
}

// portDown reports whether a fresh sweep read this interface as not up.
func (r *polledRegistry) portDown(deviceID, ifName string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	exp, ok := r.downPorts[portKey(deviceID, ifName)]
	return ok && !now.After(exp)
}

// dropLinksToDownPorts removes connected_to edges whose far end a sweep read
// as down. Each device only knows its own ports: a switch keeps a neighbour
// whose link the other side shut (a virtual link can stay up on one end), and
// without this the link outlives the cut for as long as that neighbour lists it.
func dropLinksToDownPorts(obs *entity.Observation, r *polledRegistry, now time.Time) {
	if r == nil {
		return
	}
	kept := obs.Relations[:0]
	for _, rel := range obs.Relations {
		if rel.Type == relConnectedTo {
			dev, _ := rel.ToID[idKeyNetworkDevice].(string)
			ifn, _ := rel.ToID[idKeyInterfaceName].(string)
			if r.portDown(dev, ifn, now) {
				continue
			}
		}
		kept = append(kept, rel)
	}
	obs.Relations = kept
}

// recordUnreachable notes that a sweep of a known device got no answer.
func (r *polledRegistry) recordUnreachable(deviceID string, interval time.Duration, now time.Time) {
	if r == nil || deviceID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unreachable == nil {
		r.unreachable = map[string]time.Time{}
	}
	r.unreachable[deviceID] = now.Add(freshFor(interval))
}

// Values of senhub.link.peer_state, set on the local interface of a link
// whose far end does not have fresh evidence; absent when it does.
const (
	attrLinkPeerState    = "senhub.link.peer_state"
	peerStateUnread      = "unread"
	peerStateStale       = "stale"
	peerStateUnreachable = "unreachable"
)

// peerState says how much evidence stands behind a far device's ports: ""
// when they were read recently, else why not.
func (r *polledRegistry) peerState(deviceID string, now time.Time) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if exp, ok := r.unreachable[deviceID]; ok && !now.After(exp) {
		return peerStateUnreachable
	}
	exp, ok := r.portsRead[deviceID]
	switch {
	case !ok:
		return peerStateUnread
	case now.After(exp):
		return peerStateStale
	}
	return ""
}

// annotatePeerState marks the local interface of each link whose far end has
// no fresh evidence. The mark rides the interface, not the edge: Toise keeps
// attributes on an embedded relation only for same_as and resolves_to, and a
// physical interface has one neighbour, so the interface names the link.
func annotatePeerState(obs *entity.Observation, r *polledRegistry, now time.Time) {
	if r == nil {
		return
	}
	state := map[string]string{}
	for _, rel := range obs.Relations {
		if rel.Type != relConnectedTo {
			continue
		}
		dev, _ := rel.ToID[idKeyNetworkDevice].(string)
		if st := r.peerState(dev, now); st != "" {
			state[portKey(fmt.Sprint(rel.FromID[idKeyNetworkDevice]), fmt.Sprint(rel.FromID[idKeyInterfaceName]))] = st
		}
	}
	if len(state) == 0 {
		return
	}
	for i, e := range obs.Entities {
		if e.Type != entityTypeNetworkInterface {
			continue
		}
		st, ok := state[portKey(fmt.Sprint(e.ID[idKeyNetworkDevice]), fmt.Sprint(e.ID[idKeyInterfaceName]))]
		if !ok {
			continue
		}
		attrs := make(map[string]any, len(e.Attributes)+1)
		for k, v := range e.Attributes {
			attrs[k] = v
		}
		attrs[attrLinkPeerState] = st
		obs.Entities[i].Attributes = attrs
	}
}

func freshFor(interval time.Duration) time.Duration {
	if interval <= 0 {
		interval = defaultTopologyInterval
	}
	return silentAfterSweeps * interval
}

// resolveCDP resolves a CDP neighbour to a polled device and its port name.
func (r *polledRegistry) resolveCDP(n cdpNeighbor, now time.Time) (string, string, bool) {
	if r == nil {
		return "", "", false
	}
	return r.cdp.resolve(n, now)
}

// resolveLLDP resolves an LLDP neighbour to a polled device and the interface
// name that device publishes for the advertised remote port. ok=false when
// the neighbour's chassis is not a freshly polled device, or the port is not
// in that device's port tables.
func (r *polledRegistry) resolveLLDP(n deviceIdentity, remotePort string, now time.Time) (string, string, bool) {
	if r == nil {
		return "", "", false
	}
	id, ok := r.canonicalFor(n, now)
	if !ok {
		return "", "", false
	}
	// A device known before its ports were read (an earlier device of the
	// same discovery run links to it) keeps the advertised name; once its
	// ports are read, only a name it publishes is linked.
	ifName, read, ok := r.cdp.lookupPort(id, remotePort, now)
	switch {
	case !read:
		return id, remotePort, true
	case !ok:
		return "", "", false
	}
	return id, ifName, true
}
