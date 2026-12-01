package snmppoll

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"senhub-agent.go/internal/agent/probes/dbcommon"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/entity/hostiface"
	"senhub-agent.go/internal/agent/services/entity/macindex"
	"senhub-agent.go/internal/agent/services/governance"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/services/snmpcore"
)

// Entity rail (#185, #156) — the polled device as a network.device entity, its
// IF-MIB ports as network.interface entities (has_interface) and its routing
// table as network.route entities (has_route, next hop a scalar next_hop.ip) —
// topology-as-entities, ADR 0022, frozen with Toise #222/#87. Wire shapes
// (network.device.id, network.interface.name, route.destination) are the Toise-frozen
// contract — see SNMP-OTEL-MAPPING.md Layer 2′; id-format decisions live in
// resolveDeviceID (lldp.go). LLDP adjacency is emitted as bare connected_to
// between the port entities. The legacy device-to-device edges (adjacent_to,
// routes_via, forwards_to) are gone — all replaced by the entity forms.

const (
	entityTypeNetworkDevice    = "network.device"
	entityTypeNetworkRoute     = "network.route"
	entityTypeNetworkInterface = "network.interface"
	entityTypeNetworkAddress   = "network.address"
	entityTypeNetworkNeighbor  = "network.neighbor"
	entityTypeHost             = "host"
	entityTypeServiceInstance  = "service.instance"
	idKeyServiceInstanceID     = "service.instance.id"
	idKeyNetworkDevice         = "network.device.id"
	idKeyHost                  = "host.id"
	idKeyRouteDestination      = "route.destination"
	idKeyInterfaceName         = "network.interface.name"
	idKeyNetworkAddress        = "network.address"
	idKeyNeighborMAC           = "mac"
	attrNextHopIP              = "next_hop.ip"
	attrRouteMetric            = "metric"
	// oper_state is a Toise state-key (closed set, underscore spelling): a change
	// fires entity.state_changed. The old dotted "oper.state" was silently
	// demoted to an ordinary attribute — see Toise #87 / the SNMP lot fix.
	attrOperState          = "oper_state"
	attrSpeed              = "speed"
	attrMac                = "mac"
	attrMtu                = "mtu"
	attrIfType             = "interface.type"
	attrDuplex             = "duplex"
	relConnectedTo         = "connected_to"
	relHasRoute            = "has_route"
	relHasInterface        = "has_interface"
	relBoundTo             = "bound_to"
	relNextHopVia          = "next_hop_via"
	relMonitors            = "monitors"
	relRunsOn              = "runs_on"
	relNeighborOf          = "neighbor_of"
	relResolvesTo          = "resolves_to"
	attrBasis              = "basis"
	attrConfidence         = "confidence"
	attrNeighborAddresses  = "network.neighbor.addresses"
	attrNeighborsTruncated = "senhub.neighbors.truncated"
	attrNeighborsLimit     = "senhub.neighbors.limit"

	resolveConfidenceARPNDP = 0.9
	resolveConfidenceFDB    = 0.7

	// Retired relation types — pre-ADR-0022 device-to-device edges that carried
	// their facts as edge attributes Toise's bare relationship descriptor drops.
	// Declared for vocabulary compat with the frozen contract (#239), NEVER
	// emitted: adjacent_to became connected_to between network.interface
	// entities, routes_via became network.route + has_route, and forwards_to
	// went away with the bridge-FDB walk (#156). Guarded by
	// TestBuildObservation_NoRetiredEdgeRelations.
	relRetiredAdjacentTo = "adjacent_to"
	relRetiredRoutesVia  = "routes_via"
	relRetiredForwardsTo = "forwards_to"

	// Polled-device descriptive attribute keys (network.device nameplate).
	attrSysDescr       = "sys.descr"
	attrHwVendor       = "hw.vendor"
	attrHwVendorSource = "senhub.hw.vendor.source"
	attrHwModel        = "hw.model"
	attrHwFirmwareVer  = "hw.firmware_version"
	attrHwSerial       = "hw.serial_number"
	attrChassisMAC     = "senhub.lldp.chassis_mac"
	attrEngineID       = "senhub.snmp.engine_id"
	attrChassisSerials = "senhub.chassis.serial_numbers"

	// Polled-device identity OIDs (dotted, no leading dot).
	oidEntPhysicalSerialNum   = "1.3.6.1.2.1.47.1.1.1.1.11" // ENTITY-MIB (per physical entity)
	oidEntPhysicalClass       = "1.3.6.1.2.1.47.1.1.1.1.5"  // entPhysicalClass (3 = chassis)
	oidEntPhysicalMfgName     = "1.3.6.1.2.1.47.1.1.1.1.12" // entPhysicalMfgName
	oidEntPhysicalModelName   = "1.3.6.1.2.1.47.1.1.1.1.13" // entPhysicalModelName
	oidEntPhysicalFirmwareRev = "1.3.6.1.2.1.47.1.1.1.1.9"  // entPhysicalFirmwareRev
	entPhysicalClassChassis   = 3
	oidSnmpEngineIDBase       = "1.3.6.1.6.3.10.2.1.1"
	oidSnmpEngineID           = "1.3.6.1.6.3.10.2.1.1.0" // SNMP-FRAMEWORK-MIB
	// dot1dBaseBridgeAddress (BRIDGE-MIB) is the bridge's own MAC: the identity
	// MAC of a polled device, read over SNMP and never taken from LLDP.
	oidDot1dBaseBridgeBase    = "1.3.6.1.2.1.17.1.1"
	oidDot1dBaseBridgeAddress = "1.3.6.1.2.1.17.1.1.0"
	oidSysNameBase            = "1.3.6.1.2.1.1.5"
	oidSysName                = "1.3.6.1.2.1.1.5.0"
	oidSysDescrBase           = "1.3.6.1.2.1.1.1"
	oidSysDescr               = "1.3.6.1.2.1.1.1.0" // free-form vendor/model/OS line
	oidSysObjectIDBase        = "1.3.6.1.2.1.1.2"
	oidSysObjectID            = "1.3.6.1.2.1.1.2.0" // → vendor PEN
	oidSysServicesBase        = "1.3.6.1.2.1.1.7"
	oidSysServices            = "1.3.6.1.2.1.1.7.0" // OSI-layer bitmask → device.role
)

// snmpEntitySource feeds the entity rail. Observe() never blocks: it returns
// the last cached snapshot. The SNMP topology walks run inside the probe's
// poll cycle (maybeSweep), rate-limited to topologyInterval so topology is
// swept far slower than metrics (Toise: ~5-15 min). The cache is re-emitted by
// the detector at its own faster cadence, so a device does not expire between
// sweeps.
type snmpEntitySource struct {
	cfg          *config
	interval     time.Duration
	moduleLogger *logger.ModuleLogger

	// discoveryInterval is the cadence of the discovery crawl when discovery
	// is configured; zero when it is not.
	discoveryInterval time.Duration

	mu sync.Mutex
	// cache is the last good sweep, kept raw: its neighbours are resolved
	// against the registry when the observation is read, so a device
	// polled before its neighbours links to them as soon as they are
	// polled, not one topology interval later.
	cache     sweepResult
	lastSweep time.Time
	// sweepFailures counts consecutive failed sweeps; retryAt is the
	// earliest next attempt after one, so a device that answers nothing
	// is not walked on every cycle.
	sweepFailures int
	retryAt       time.Time
	// swept marks that at least one sweep succeeded; before that the
	// empty cache is reported with ok=false.
	swept bool
	// failingSince is when sweeps started failing (zero while they succeed).
	// Past silentAfterSweeps topology intervals the cache stops being
	// replayed: it would keep asserting links of a device nobody can read.
	failingSince time.Time
	// unobserved holds what was dropped for that reason (the polled device's
	// cache, discovered devices aged out) until the detector collects it.
	unobserved   []entity.Entity
	silentMarked bool
	// holdLogged marks that the start-up hold was already announced, so a
	// device held across many reads logs it once.
	holdLogged bool
	// capWarned is the matched/kept pair of the last max_interfaces warning,
	// empty when the last sweep was not capped.
	capWarned string
	// neighborCapWarned is, per device, the number of neighbours the
	// max_neighbors bound cut at the last announcement.
	neighborCapWarned map[string]int
	// neighborKept remembers, per device, the MACs kept at the last cut, so
	// a neighbour already kept stays ahead of the others of its class
	// (resolved, addressed, neither) while it is observed, and the cut does
	// not move with every arrival.
	// Its own lock is held from reading the previous cut to recording the
	// new one, so two reads of the same device never interleave there.
	neighborKeptMu sync.Mutex
	neighborKept   map[string]map[string]bool
	// discL2 holds, per discovered device, the last FDB and ARP rows read
	// successfully, reused when a walk fails. Discovery workers run
	// concurrently, hence discL2Mu.
	discL2Mu sync.Mutex
	discL2   map[string]l2Rows
	// deviceID + ifNames are the resolved identity of the polled device and its
	// ifIndex→ifName map, cached from the last sweep so the METRIC collector can
	// tag SNMP metrics with network.device.id / network.interface.name — the same
	// identity as the topology entities, so a backend joins device/interface
	// metrics to their entities. Replaced wholesale each sweep (never mutated in
	// place), so a reader holding the returned map sees a stable snapshot.
	deviceID string
	ifNames  map[string]string
	// selectedIfaces mirrors the last sweep's interface selection.
	selectedIfaces map[string]bool

	// discMu guards discObs, the latest discovery crawl observation. The
	// discovery loop rebuilds it each run and swaps it under this mutex.
	discMu  sync.Mutex
	discObs entity.Observation
	// discRan marks that a discovery run has completed: from then on an
	// empty discovery view means its devices left (as unobserved), not that
	// the view failed.
	discRan bool

	// registry reconciles a neighbour seen via LLDP with the canonical id of the
	// same device when another probe instance polls it directly. Shared across
	// instances in production; overridable in tests.
	registry *polledRegistry

	// now is the clock Observe reads; time.Now outside tests.
	now func() time.Time

	// hostID resolves the agent host's stable machine-id; nil → dbcommon.HostID.
	// When the SNMP target is the local host (loopback/localhost/empty) it anchors
	// the polled network.device to this host with a runs_on edge (#310).
	hostID func() string

	// hostInterfaceMACs returns this host's own interface MAC map; MAC → name.
	hostInterfaceMACs func() (map[string]string, error)

	// macIndex is the shared interface-MAC index used for resolves_to and
	// device-side network.neighbor emission. Defaults to the process-wide index.
	macIndex *macindex.Index

	// excludedRoutes holds, per device id, the identities of the routes the
	// system-route filter left out of the last complete read of that device,
	// so DepartureReason can tell the tracker why they are no longer listed.
	excludedMu     sync.Mutex
	excludedRoutes map[string]map[string]bool
	// identityCollisions counts sweeps whose device id another target of
	// this agent already holds for a visibly different device.
	identityCollisions atomic.Uint64
	// macHoldLogged keeps the warm-up hold of a mac:-identified device to
	// one log per source.
	macHoldLogged atomic.Bool
	// persistWarnLogged keeps the ambiguous-id persistence failure to one
	// warning per source.
	persistWarnLogged atomic.Bool
	// loadWarnLogged keeps the ambiguous-id read failure to one warning per
	// source.
	loadWarnLogged atomic.Bool
	// cdpUnresolved is how many CDP neighbours the last sweep left unlinked.
	cdpUnresolved atomic.Int64
	// walkFailures counts failed topology walks per table.
	walkFailures walkFailures

	// ifaceHoldUsed is set once a sweep was held for an interface table
	// that collapsed; the next sweep that reads the same accepts it.
	ifaceHoldUsed bool
	// holdReleaseLogged keeps the end-of-hold warning to one per outage; a
	// successful sweep clears it.
	holdReleaseLogged atomic.Bool
	// engineMACMismatch is 1 when the last sweep read an engine id that
	// embeds a MAC other than the chassis MAC; engineMACWarned holds the
	// last pair logged, so a steady mismatch logs once.
	engineMACMismatch atomic.Bool
	engineMACWarned   atomic.Value // string

	// rekeyMu guards the retirement of a previous id (rekey.go): the
	// entities to delete with the reason rekeyed, the cycles left to
	// announce them, and the legacy ids already announced by this process.
	rekeyMu       sync.Mutex
	rekeyBase     sweepResult
	rekeyHaveBase bool
	rekeyBatches  []rekeyBatch
	// migrations holds the declared identity migrations armed for this
	// target (the 0.7.2 and legacy id spellings), keyed by the old id.
	migrations map[string]*entity.RekeyAnnouncer
	// identityMACWarned holds the last kept identity-MAC change logged, so a
	// module swap that persists logs once.
	identityMACWarned atomic.Value // string
	// previousRoutesRetired records the devices whose pre-filter routes
	// this process has retired (retirePreviousVersionRoutes).
	previousRoutesRetired map[string]bool
	publish               func(entity.Event)
}

func newEntitySource(cfg *config, log *logger.ModuleLogger) *snmpEntitySource {
	iv := cfg.TopologyInterval
	if iv <= 0 {
		iv = defaultTopologyInterval
	}
	var discInterval time.Duration
	if cfg.Discovery != nil {
		discInterval = cfg.Discovery.Interval
		if discInterval <= 0 {
			discInterval = iv
		}
	}
	macindex.Default.SetTTL(3 * iv)
	return &snmpEntitySource{
		cfg:               cfg,
		interval:          iv,
		discoveryInterval: discInterval,
		moduleLogger:      log,
		registry:          sharedPolledRegistry,
		now:               time.Now,
		hostID:            dbcommon.HostID,
		hostInterfaceMACs: hostiface.OwnInterfaceMACs,
		macIndex:          macindex.Default,
		publish:           entity.PublishEvent,
	}
}

// Cadence implements entity.CadenceSource: the interval at which this source
// actually re-reads its facts. The topology sweep and discovery crawl are
// independent; the coarser one bounds the freshness of anything this source
// reports.
func (s *snmpEntitySource) Cadence() time.Duration {
	if s.discoveryInterval > s.interval {
		return s.discoveryInterval
	}
	return s.interval
}

// sweepResult is what one topology sweep read from the device.
type sweepResult struct {
	self deviceIdentity
	// identityHeld marks a sweep refused because an incomplete identity
	// resolved an id other than the established one.
	identityHeld bool

	// ifaceHeld marks a sweep refused because its interface table collapsed.
	ifaceHeld     bool
	topo          lldpTopology
	routes        []routeRow
	routesOmitted int
	// routesFiltered holds the routes the system-route filter left out.
	routesFiltered []routeRow
	// previousVersionRoutes is what an agent without the filter would have
	// published from the same read: every route up to the bound.
	previousVersionRoutes []routeRow
	ifaces                []ifaceRow
	addrs                 []ipAddr
	deviceID              string
	ifNames               map[string]string
	// selectedIfaces is the ifIndex set that keeps its metric series; nil
	// when no interface selection is configured.
	selectedIfaces map[string]bool
	// selectionStale marks a sweep whose interface columns were not all
	// read: its selection is not trusted over the previous one.
	selectionStale bool
	fdb            []fdbEntry
	arp            []arpEntry
	lag            lagData
	// partial marks a sweep where at least one table walk failed: what is
	// missing from it was not read, not seen gone.
	partial bool
}

// Observe returns the last cached topology snapshot. Non-blocking; safe to
// call from the detector goroutine.
// Observe serves the cached snapshot. ok=false before the first
// successful sweep (nothing to report yet is not "everything deleted")
// — afterwards the cache always holds the last good sweep, because
// maybeSweep refuses to replace it with a failed one (audit D3).
//
// While the shared registry warms up after the agent starts, an
// observation with a neighbour the registry does not know yet reports
// ok=false: the neighbour is most likely a device another instance has
// not polled yet, and publishing without its link would tell the
// consumer the link is gone (relations ride their source entity, so an
// omitted one is a retracted one). Not publishing keeps the consumer's
// previous state alive until the neighbour is known.
func (s *snmpEntitySource) Observe() (entity.Observation, bool) {
	single, singleOK := s.observeSingle()
	disc, discRan := s.discoveryView()

	discEmpty := len(disc.Entities) == 0 && len(disc.Relations) == 0
	if s.silent() {
		// The device is reported through Unobserved; an empty single view
		// now stops re-asserting it, without a delete, rather than holding it.
		singleOK = true
	}
	if !singleOK && discEmpty && !discRan {
		return entity.Observation{}, false
	}
	if !singleOK && discEmpty {
		// Discovery ran and every device it knew left: report the empty view.
		// ok=false here would make the detector replay the last one for up to
		// lastGoodTTL, keeping a cut link on the map for a quarter hour.
		return entity.Observation{}, true
	}
	obs := single
	if !(singleOK && discEmpty) {
		obs = mergeObservations(single, disc)
	}
	linkPrivateNextHops(&obs)
	// Applied again on the merged view: a discovered device's links were
	// built when it was collected, possibly before the far end was read
	// down in the same run.
	dropLinksToDownPorts(&obs, s.registry, s.now())
	annotatePeerState(&obs, s.registry, s.now())
	return obs, true
}

func (s *snmpEntitySource) observeSingle() (entity.Observation, bool) {
	s.mu.Lock()
	res, swept := s.cache, s.swept
	lastSweep := s.lastSweep
	replaying := !s.failingSince.IsZero()
	s.mu.Unlock()
	if !swept || s.silent() {
		return entity.Observation{}, false
	}
	now := s.now()
	// During warm-up a device whose id is a bare MAC may be one of two
	// distinct devices sharing that value; hold it until every target has
	// been swept once so the ambiguous id is settled before publishing.
	if s.registry != nil && s.registry.warming(now) {
		s.mu.Lock()
		id := s.deviceID
		s.mu.Unlock()
		if strings.HasPrefix(id, "mac:") {
			if s.macHoldLogged.CompareAndSwap(false, true) {
				s.moduleLogger.Info().Str("target", s.cfg.Target).
					Msg("identity resolved to a MAC; holding the device until every target has been swept once")
			}
			return entity.Observation{}, false
		}
	}
	obs, unresolved := s.build(res, now)
	if unresolved > 0 && s.registry != nil && s.registry.warming(now) {
		s.logHold(unresolved, s.registry.warmupRemaining(now))
		return entity.Observation{}, false
	}
	obs = s.appendResolvesNeighbors(obs, res)
	s.announceMigrations(&obs)
	s.announceRekey()
	if replaying && !lastSweep.IsZero() {
		// The cache came from an earlier successful sweep. A consumer must
		// not see a fresh event_time on facts we have not re-read.
		stampObservedAt(&obs, lastSweep)
	}
	if s.registry != nil && res.deviceID != "" {
		s.registry.recordPublished(res.deviceID, net.JoinHostPort(s.cfg.Target, strconv.Itoa(int(s.cfg.Port))), now)
	}
	return obs, true
}

// logHold announces once per instance that the observation is withheld
// while LLDP neighbours wait to be matched against other polled devices.
func (s *snmpEntitySource) logHold(unresolved int, remaining time.Duration) {
	s.mu.Lock()
	first := !s.holdLogged
	s.holdLogged = true
	s.mu.Unlock()
	if !first {
		return
	}
	s.moduleLogger.Info().
		Str("target", s.cfg.Target).
		Int("unresolved_neighbors", unresolved).
		Dur("releases_in", remaining.Round(time.Second)).
		Msg("topology withheld during start-up: LLDP neighbours not yet resolved against other polled devices")
}

// silentAfterSweeps is how many topology intervals of failed sweeps the last
// good view is replayed for. It absorbs a lost SNMP reply without making the
// device leave and re-enter the graph; beyond it the replay would assert a
// topology no one has read.
const silentAfterSweeps = 3

// silent reports whether the polled device has failed long enough to stop
// being replayed. The first time it is, its last view is queued as
// unobserved: the agent stops re-asserting it and the consumer expires it.
func (s *snmpEntitySource) silent() bool {
	now := s.now()
	s.mu.Lock()
	if s.failingSince.IsZero() || now.Sub(s.failingSince) < silentAfterSweeps*s.interval {
		s.mu.Unlock()
		return false
	}
	first := !s.silentMarked && s.swept
	s.silentMarked = true
	res := s.cache
	s.mu.Unlock()
	if first {
		obs, _ := s.build(res, now)
		s.markUnobserved(obs.Entities)
	}
	return true
}

// markUnobserved queues entities the source stopped reporting because it can
// no longer read them.
func (s *snmpEntitySource) markUnobserved(entities []entity.Entity) {
	if len(entities) == 0 {
		return
	}
	s.mu.Lock()
	s.unobserved = append(s.unobserved, entities...)
	s.mu.Unlock()
}

// Unobserved implements entity.UnobservedSource.
func (s *snmpEntitySource) Unobserved() []entity.Entity {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.unobserved
	s.unobserved = nil
	return out
}

func (s *snmpEntitySource) setDiscoveryObservation(obs entity.Observation) {
	s.discMu.Lock()
	s.discObs = obs
	s.discRan = true
	s.discMu.Unlock()
}

func (s *snmpEntitySource) getDiscoveryObservation() entity.Observation {
	s.discMu.Lock()
	defer s.discMu.Unlock()
	return s.discObs
}

// build turns a sweep into the observation, resolving each LLDP neighbour
// against the registry as it stands now. unresolved counts the neighbours
// that advertise a chassis MAC no polled device has registered.
func (s *snmpEntitySource) build(res sweepResult, now time.Time) (entity.Observation, int) {
	unresolved := 0
	resolveNeighbor := func(n deviceIdentity) string {
		if s.registry != nil {
			if canon, ok := s.registry.canonicalFor(n, now); ok {
				return canon
			}
			if len(n.ChassisMAC) > 0 {
				unresolved++
			}
		}
		return resolveDeviceID(n)
	}
	obs := buildObservationAs(res.deviceID, res.self, res.topo, res.routes, res.ifaces, res.addrs, resolveNeighbor)
	s.appendCDP(&obs, res.deviceID, res.topo.CDP, res.ifaces, now)
	s.dropOwnInterfaceAddressBindings(&obs, res)
	dropLinksToDownPorts(&obs, s.registry, now)
	maxRoutes := s.cfg.MaxRoutes
	if maxRoutes <= 0 {
		maxRoutes = defaultMaxRoutes
	}
	applyRouteCounters(&obs, res.deviceID, res.routesOmitted, len(res.routesFiltered), maxRoutes)
	applyLag(&obs, res.lag, res.ifaces, res.deviceID)
	applyGovernance(obs, s.cfg, res.self, res.deviceID)
	s.appendLocalRunsOn(&obs, res.deviceID)
	return obs, unresolved
}

// DeviceID returns the resolved network.device.id of the polled device from the
// last sweep ("" before the first sweep). The metric collector tags every
// datapoint with it so device metrics join to the network.device entity.
func (s *snmpEntitySource) DeviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deviceID
}

// SelectedInterfaces returns the ifIndex set whose metric series are kept, or
// nil when no interface selection is configured. With a selection configured
// and no sweep yet, it is an empty set: nothing is selected until the
// interfaces are known, so the series count never exceeds the bound.
func (s *snmpEntitySource) SelectedInterfaces() map[string]bool {
	if !s.cfg.Interfaces.active() {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.selectedIfaces == nil {
		return map[string]bool{}
	}
	return s.selectedIfaces
}

// selectInterfaces evaluates the interface selection against the current
// ifTable. Evaluated at every sweep, so a port that comes up or goes down
// enters or leaves the metric series at the sweep cadence.
// capStateChanged records the max_interfaces cut of this sweep and reports
// whether it differs from the previous one, so the warning is written once per
// target and again only when the matched or kept counts move.
func (s *snmpEntitySource) capStateChanged(capped bool, matched, kept int) bool {
	key := ""
	if capped {
		key = fmt.Sprintf("%d/%d", matched, kept)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if key == s.capWarned {
		return false
	}
	s.capWarned = key
	return true
}

func (s *snmpEntitySource) selectInterfaces(client snmpClient, ifaces []ifaceRow) (map[string]bool, bool) {
	sel := s.cfg.Interfaces
	if !sel.active() || len(ifaces) == 0 {
		return nil, true
	}
	skipped := collectSelectionFields(client, ifaces, sel)
	if len(skipped) > 0 {
		s.moduleLogger.Warn().Str("target", s.cfg.Target).Strs("skipped_walks", skipped).
			Msg("interface selection: some columns could not be read, their criteria exclude every interface")
	}
	selected, matched := sel.selectIndexes(ifaces)
	capped := sel.maxInterfaces > 0 && matched > sel.maxInterfaces
	if s.capStateChanged(capped, matched, len(selected)) && capped {
		s.moduleLogger.Warn().Str("target", s.cfg.Target).
			Int("matched", matched).Int("kept", len(selected)).Int("max_interfaces", sel.maxInterfaces).
			Msg("interface selection: max_interfaces reached, metric series of the remaining interfaces are not emitted")
	}
	return selected, len(skipped) == 0
}

// keepSelectionIfStale keeps the previous selection when this sweep could not
// read every interface column: a walk that timed out must not retract the
// series of every interface until the next sweep.
func keepSelectionIfStale(prev map[string]bool, res sweepResult) map[string]bool {
	if res.selectionStale && prev != nil {
		return prev
	}
	return res.selectedIfaces
}

// InterfaceNames returns the ifIndex→ifName map from the last sweep (nil before
// the first sweep). The metric collector resolves an interface metric's
// if_index to network.interface.name so per-port metrics join to the network.interface
// entity. The returned map is a read-only snapshot (replaced, never mutated).
func (s *snmpEntitySource) InterfaceNames() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ifNames
}

// sweepSlack is how much earlier than topologyInterval a poll cycle may start
// and still sweep. The cycle that falls one interval after a sweep starts a
// few milliseconds before or after that instant; without the slack it was
// skipped about half the time, the sweep period doubled, and an interface
// absent for one interval could fall between two sweeps and never be deleted.
func (s *snmpEntitySource) sweepSlack() time.Duration {
	return s.cfg.Interval / 10
}

// maybeSweep refreshes the cached snapshot when topologyInterval has elapsed,
// reusing the probe's already-connected client. Called from Collect.
func (s *snmpEntitySource) maybeSweep(client snmpClient, now time.Time) {
	s.mu.Lock()
	due := (s.lastSweep.IsZero() || now.Sub(s.lastSweep) >= s.interval-s.sweepSlack()) && !now.Before(s.retryAt)
	s.mu.Unlock()
	if !due {
		return
	}

	bounded := newSweepClient(client, sweepBudget(s.cfg), time.Now)
	res, ok := s.sweep(bounded, now)
	degraded := res.partial || bounded.cut || !res.self.identityComplete
	if bounded.cut {
		s.moduleLogger.Warn().Str("target", s.cfg.Target).Dur("budget", sweepBudget(s.cfg)).
			Msg("topology sweep reached its budget; remaining walks skipped")
	}
	if !ok {
		// Identity unresolved (device unreachable or rejecting us):
		// keep the last good snapshot and do NOT stamp lastSweep, so
		// the retry does not wait a full topology interval while the
		// consumer's view decays (audit D3). The retry backs off while
		// failures repeat.
		s.mu.Lock()
		if s.failingSince.IsZero() {
			s.failingSince = now
		}
		s.sweepFailures++
		delay := sweepRetryDelay(s.cfg.Interval, s.sweepFailures)
		// Half a cycle early: the cycle that falls on retryAt starts a
		// little before or after it.
		s.retryAt = now.Add(delay - s.cfg.Interval/2)
		// The back-off must not carry a short outage past the silence
		// threshold: one attempt always lands a cycle before it.
		if last := s.failingSince.Add(silentAfterSweeps*s.interval - s.cfg.Interval); last.After(now) && s.retryAt.After(last) {
			s.retryAt = last
		}
		known := s.deviceID
		s.mu.Unlock()
		if res.ifaceHeld {
			return
		}
		if res.identityHeld {
			s.moduleLogger.Warn().Str("target", s.cfg.Target).Str("device_id", known).
				Str("incomplete_id", res.deviceID).Dur("retry_in", delay).
				Msg("topology sweep read an incomplete identity; keeping previous snapshot")
			return
		}
		s.moduleLogger.Warn().Str("target", s.cfg.Target).Bool("silent", bounded.silent).Dur("retry_in", delay).
			Msg("topology sweep failed; keeping previous snapshot")
		if s.registry != nil {
			s.registry.recordUnreachable(known, s.interval, now)
		}
		return
	}

	s.mu.Lock()
	prev, hadPrev := s.cache, s.swept
	s.mu.Unlock()
	if res.partial && hadPrev {
		s.markUnobserved(droppedEntities(s.buildQuiet(prev, now), s.buildQuiet(res, now)))
	}

	s.mu.Lock()
	s.failingSince = time.Time{}
	s.holdReleaseLogged.Store(false)
	s.silentMarked = false
	s.sweepFailures = 0
	s.retryAt = time.Time{}
	s.cache = res
	s.deviceID = res.deviceID
	s.ifNames = res.ifNames
	s.selectedIfaces = keepSelectionIfStale(s.selectedIfaces, res)
	sinceLast := now.Sub(s.lastSweep)
	s.lastSweep = now
	s.swept = true
	s.mu.Unlock()

	s.moduleLogger.Debug().Str("target", s.cfg.Target).Str("device_id", res.deviceID).
		Int("interfaces", len(res.ifaces)).Bool("partial", res.partial).Dur("since_previous_sweep", sinceLast).
		Msg("topology sweep stored")

	if !res.partial {
		s.recordExcludedRoutes(res.deviceID, res.routesFiltered)
	}
	if !res.partial && !bounded.cut {
		recon := res
		recon.routes = res.previousVersionRoutes
		s.retirePreviousVersionRoutes(res.deviceID, s.buildQuiet(recon, now), s.buildQuiet(res, now))
	}
	s.armRekey(res, degraded, now)
}

// sweep performs the SNMP reads. Best-effort: a failed LLDP walk still yields
// the polled device itself (identity from serial/engine/sysName, no
// neighbours). The result carries the resolved device id and the
// ifIndex→ifName map for the metric collector's correlation tags.
func (s *snmpEntitySource) sweep(client snmpClient, now time.Time) (sweepResult, bool) {
	partial := false
	// A small read first: the sweep client takes a device whose first read
	// times out for silent, and the interface table, now read first, is
	// the read most likely to time out on a large device.
	_, _ = client.WalkRaw(oidSysNameBase)
	ifaces, skippedWalks, err := collectInterfaces(client)
	if len(skippedWalks) > 0 {
		s.moduleLogger.Debug().Str("target", s.cfg.Target).Strs("skipped_walks", skippedWalks).
			Msg("optional ifTable walks failed")
	}
	s.mu.Lock()
	prevIfaces, holdUsed := len(s.cache.ifaces), s.ifaceHoldUsed
	s.mu.Unlock()
	if ifTableCollapsed(prevIfaces, len(ifaces), err) {
		// A truncated read is counted here; a failed walk is counted here
		// when the sweep is held, and below otherwise.
		if err == nil || !holdUsed {
			s.walkFailures.add("ifmib")
		}
		if !holdUsed {
			s.mu.Lock()
			s.ifaceHoldUsed = true
			s.mu.Unlock()
			s.moduleLogger.Warn().Str("target", s.cfg.Target).Int("previous", prevIfaces).Int("read", len(ifaces)).
				Msg("interface table read far fewer rows than the last sweep; keeping the previous snapshot for one sweep")
			return sweepResult{ifaceHeld: true}, false
		}
	}
	s.mu.Lock()
	s.ifaceHoldUsed = false
	s.mu.Unlock()
	if err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("ifTable walk failed; emitting device without interfaces")
		s.walkFailures.add("ifmib")
		partial = true
		ifaces = nil
	}
	addrs, err := collectIPAddrs(client)
	if err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("ipAddrTable walk failed; emitting device without addresses")
		s.walkFailures.add("ipaddr")
		partial = true
		addrs = nil
	}
	// The inventory above is read first: the walks below can be large (a
	// full routing table), and a sweep that spends its budget on them must
	// not leave the device without its interfaces.
	topo, err := collectLLDP(client)
	if err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("LLDP walk failed; emitting device without neighbours")
		s.walkFailures.add("lldp")
		partial = true
		topo = lldpTopology{}
	}
	// A failed CDP walk asserts nothing: replaying the previous rows would
	// report links this sweep did not see.
	if cdp, err := collectCDP(client); err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("CDP walk failed; emitting device without CDP links")
		s.walkFailures.add("cdp")
		partial = true
	} else {
		topo.CDP = cdp
	}
	routes, err := collectRoutes(client)
	if err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("routing walk failed; emitting device without routes")
		s.walkFailures.add("routes")
		partial = true
		routes = nil
	}
	self := readSelfIdentity(client, s.cfg.Target, topo.Local)

	deviceID := selfDeviceID(self)
	if s.registry != nil {
		// Skip identity values the registry recorded as shared by two
		// distinct devices.
		deviceID = selfDeviceIDAvoiding(self, s.registry.isAmbiguous)
	}
	// An identity walk that failed can resolve a lower rung: never let it
	// replace an id already established. The sweep is held like a failed
	// one; a first sweep still publishes, or a device whose ENTITY-MIB an
	// ACL refuses would never appear.
	s.mu.Lock()
	established := s.deviceID
	prevSelf := s.cache.self
	hadChassisSerials := len(s.cache.self.ChassisSerials) > 0
	// A hold that outlasts the silence threshold ends: the target has gone
	// silent, its entities are no longer re-asserted, and the next sweep
	// starts over as a first sweep. Without an end, a device that lost its
	// ENTITY-MIB for good would be held, and absent, until the agent restarts.
	holdExpired := !s.failingSince.IsZero() && now.Sub(s.failingSince) >= silentAfterSweeps*s.interval
	s.mu.Unlock()
	if holdExpired && established != "" {
		if s.holdReleaseLogged.CompareAndSwap(false, true) {
			s.moduleLogger.Warn().Str("target", s.cfg.Target).Str("device_id", established).
				Msg("identity read still incomplete after the silence threshold; resolving the device again from what it answers")
		}
		established = ""
		hadChassisSerials = false
	}
	// A device that answered an error-status on ENTITY-MIB reads, through
	// the SNMP library, as an empty table rather than a failed walk. Chassis
	// serials do not vanish from a running device: their sudden absence is
	// an incomplete read, not a new identity.
	if hadChassisSerials && len(self.ChassisSerials) == 0 {
		self.identityComplete = false
	}
	if !self.identityComplete && established != "" && deviceID != established {
		return sweepResult{self: self, deviceID: deviceID, identityHeld: true}, false
	}
	// A MAC change on the same device — a replaced module whose lowest
	// ethernet interface got a new MAC — must not re-key it: when the
	// engine id or the sysName read is unchanged and non-empty, the
	// established mac: id is kept and the change logged once.
	if established != "" && deviceID != established &&
		strings.HasPrefix(established, "mac:") && strings.HasPrefix(deviceID, "mac:") &&
		sameAnchorIdentity(prevSelf, self) &&
		!(s.registry != nil && s.registry.isAmbiguous(established)) {
		key := established + ">" + deviceID
		if cur, _ := s.identityMACWarned.Load().(string); cur != key {
			s.identityMACWarned.Store(key)
			s.moduleLogger.Info().Str("target", s.cfg.Target).
				Str("device_id", established).Str("new_mac_id", deviceID).
				Msg("identity MAC changed for the same device; keeping the established id")
		}
		deviceID = established
	}
	deviceID = s.claimDeviceID(deviceID, self, now)
	s.checkEngineIDMAC(self)
	var ifNames map[string]string
	if len(ifaces) > 0 {
		ifNames = make(map[string]string, len(ifaces))
		for _, ifc := range ifaces {
			if ifc.Name != "" {
				ifNames[ifc.Index] = ifc.Name
			}
		}
	}

	selected, selectionComplete := s.selectInterfaces(client, ifaces)

	maxRoutes := s.cfg.MaxRoutes
	if maxRoutes <= 0 {
		maxRoutes = defaultMaxRoutes
	}
	fc := newRouteFilterContext(routes, addrs, ifaces)
	sel := selectRoutes(routes, self.MgmtIP, maxRoutes, s.cfg.IncludeSystemRoutes, fc)
	previousVersionRoutes := selectRoutes(routes, self.MgmtIP, maxRoutes, true, fc).kept
	routes, routesOmitted := sel.kept, sel.omitted
	if routesOmitted > 0 {
		s.moduleLogger.Info().
			Str("target", s.cfg.Target).
			Int("kept", len(routes)).
			Int("omitted", routesOmitted).
			Int("max_routes", maxRoutes).
			Msg("route table bound: some routes omitted")
	}

	var fdbs []fdbEntry
	var arps []arpEntry
	if s.l2Wanted() {
		// A failed walk keeps the previous sweep's rows: a large FDB lost over
		// UDP is not a table that forgot every MAC, and dropping the rows
		// would retire and recreate every neighbour of the device.
		s.mu.Lock()
		prevFDB, prevARP := s.cache.fdb, s.cache.arp
		s.mu.Unlock()
		fdbs, err = collectFDB(client)
		if err != nil {
			s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
				Int("kept_rows", len(prevFDB)).
				Msg("bridge FDB walk failed; keeping the previous rows")
			s.walkFailures.add("fdb")
			fdbs = prevFDB
		}
		arps, err = collectARP(client)
		if err != nil {
			s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
				Int("kept_rows", len(prevARP)).
				Msg("ARP walk failed; keeping the previous rows")
			s.walkFailures.add("arp")
			arps = prevARP
		}
	}

	// Register this directly-polled device's chassis MAC under its canonical id;
	// neighbours are resolved against the shared registry when the observation
	// is read (build): a neighbour known by the same MAC reconciles to the
	// canonical id another probe instance assigned it, instead of minting a
	// mac: shadow (one node per device, not several). The entry's freshness
	// follows this device's effective sweep cadence, so a slow-swept device
	// stays resolvable between two of its sweeps.
	if s.registry != nil {
		s.registry.recordPolled(self, deviceID, effectiveSweepCadence(s.cfg.Interval, s.interval), now)
		s.registry.recordPortStates(deviceID, ifaces, s.interval, now)
	}
	if s.l2Wanted() && deviceID != "" {
		s.registerInterfaceMacs(deviceID, ifaces)
	}
	lag := collectLagData(client, ifaces, s.moduleLogger)
	// An unresolved identity means a failed sweep, not an empty network. So
	// does a device that answered nothing: the target address alone still
	// resolves to a mgmt: id, and caching that would replace the real device
	// with a neighbourless ghost, retracting its links as if they had been
	// seen to go.
	answered := deviceAnswered(self, topo, routes, ifaces, addrs)
	return sweepResult{self: self, topo: topo, routes: routes, routesOmitted: routesOmitted, routesFiltered: sel.filtered, previousVersionRoutes: previousVersionRoutes, ifaces: ifaces, addrs: addrs, deviceID: deviceID, ifNames: ifNames, selectedIfaces: selected, selectionStale: partial || len(skippedWalks) > 0 || !selectionComplete, fdb: fdbs, arp: arps, lag: lag, partial: partial}, deviceID != "" && answered
}

// deviceAnswered reports whether any read reached the device, as opposed to
// an identity built from the polled address alone.
func deviceAnswered(self deviceIdentity, topo lldpTopology, routes []routeRow, ifaces []ifaceRow, addrs []ipAddr) bool {
	return self.SysName != "" || self.Serial != "" || self.VendorPEN != "" || len(self.EngineID) > 0 ||
		len(self.ChassisMAC) > 0 || self.SysDescr != "" ||
		len(topo.Neighbors) > 0 || len(routes) > 0 || len(ifaces) > 0 || len(addrs) > 0
}

// appendLocalRunsOn anchors the polled device to the agent's own host with a
// `network.device --runs_on--> host` edge when the SNMP target is the local host
// with certainty (loopback / "localhost" / empty) — so an agent polling its own
// SNMP daemon hangs the device off the host node instead of floating (#310). A
// no-op for remote targets (a remote device must NOT claim to run on this host),
// when the device identity is unresolved, or when the host id is unknown.
//
// The edge is minted through the shared entity.LocalRunsOn helper so this
// emitter obeys the same collapse guard as every other local-anchor source: a
// device id that embeds the loopback target is byte-identical on every host and
// must not be anchored. Additionally, a loopback-DERIVED id ("mgmt:127.0.0.1",
// "name:localhost" — the last-resort rungs of resolveDeviceID) is refused
// regardless of the target literal: an SNMPv2c host with no serial/engine/MAC
// and a default sysName mints the same node on every host, the exact cross-host
// false-join the guard exists to prevent.
func (s *snmpEntitySource) appendLocalRunsOn(obs *entity.Observation, deviceID string) {
	if deviceID == "" || isLoopbackDerivedDeviceID(deviceID) {
		return
	}
	rel, ok := entity.LocalRunsOn(entityTypeNetworkDevice, deviceKey(deviceID), s.cfg.Target, s.hostID())
	if !ok {
		return
	}
	obs.Relations = append(obs.Relations, rel)
}

// isLoopbackDerivedDeviceID reports whether a resolved device id was minted from
// a loopback identifier — "mgmt:<loopback-ip>" or "name:localhost", the
// last-resort rungs of resolveDeviceID. Such an id is byte-identical on every
// host polling a default-configured local snmpd, so anchoring it to a host would
// false-join distinct hosts. The higher rungs (serial:/engine:/mac:) are
// globally unique and never loopback-derived.
func isLoopbackDerivedDeviceID(deviceID string) bool {
	if v, ok := strings.CutPrefix(deviceID, "mgmt:"); ok {
		return entity.IsLoopbackHost(v)
	}
	if v, ok := strings.CutPrefix(deviceID, "name:"); ok {
		return entity.IsLoopbackHost(strings.ToLower(strings.TrimSpace(v)))
	}
	return false
}

// applyGovernance stamps the operator governance attributes onto the polled
// (self) network.device entity: the single-target governance block plus any
// discovery rule that matches the device's facts (its poll IP, vendor and
// sysName), rules layered last. A no-op when nothing is configured or the device
// was not identified.
func applyGovernance(obs entity.Observation, cfg *config, self deviceIdentity, selfID string) {
	if selfID == "" {
		return
	}
	gov := map[string]any{}
	cfg.Governance.MergeInto(gov)
	if cfg.Discovery != nil && len(cfg.Discovery.GovernanceRules) > 0 {
		facts := governance.DeviceFacts{
			IP:      canonIP(self.MgmtIP),
			Vendor:  vendorName(self.VendorPEN),
			SysName: self.SysName,
		}
		for k, v := range cfg.Discovery.GovernanceRules.Apply(facts) {
			gov[k] = v
		}
	}
	if len(gov) == 0 {
		return
	}
	for i := range obs.Entities {
		if obs.Entities[i].Type == entityTypeNetworkDevice && obs.Entities[i].ID[idKeyNetworkDevice] == selfID {
			if obs.Entities[i].Attributes == nil {
				obs.Entities[i].Attributes = map[string]any{}
			}
			for k, v := range gov {
				obs.Entities[i].Attributes[k] = v
			}
			return
		}
	}
}

// readSelfIdentity reads the polled device's identifiers in the Toise-frozen
// precedence order. Each read is best-effort; resolveDeviceID degrades when a
// more stable id is absent.
func readSelfIdentity(client snmpClient, mgmtIP string, loc lldpLocal) deviceIdentity {
	di := deviceIdentity{MgmtIP: mgmtIP}

	// Chassis serial: take the serial of the single entPhysicalClass=chassis
	// row. A stack exposes N chassis rows — leave Serial empty so the id falls
	// to the stack-scoped snmpEngineID rather than a failover-unstable member
	// serial. Picking the chassis row (not "first serial") also avoids latching
	// onto a module/PSU serial that can change on a part swap.
	var serialsRead bool
	di.Serial, di.ChassisSerials, serialsRead = chassisSerial(client)
	di.identityComplete = serialsRead
	// Vendor PEN namespaces the serial (serial is vendor-scoped, not global).
	if binds, err := readScalarRaw(client, oidSysObjectIDBase, oidSysObjectID); err != nil {
		di.identityComplete = false
	} else {
		for _, b := range binds {
			if b.OID == oidSysObjectID {
				di.VendorPEN = vendorPEN(asString(b.Value))
			}
		}
	}

	if binds, err := readScalarRaw(client, oidSnmpEngineIDBase, oidSnmpEngineID); err != nil {
		di.identityComplete = false
	} else {
		for _, b := range binds {
			if b.OID == oidSnmpEngineID {
				di.EngineID = snmpcore.AsBytes(b.Value)
			}
		}
	}
	if binds, err := readScalarRaw(client, oidSysServicesBase, oidSysServices); err == nil {
		for _, b := range binds {
			if b.OID == oidSysServices {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					di.Services = v
				}
			}
		}
	}
	if binds, err := readScalarRaw(client, oidSysNameBase, oidSysName); err != nil {
		di.identityComplete = false
	} else {
		for _, b := range binds {
			if b.OID == oidSysName {
				di.SysName = snmpcore.OctetText(snmpcore.AsBytes(b.Value))
			}
		}
	}
	if binds, err := readScalarRaw(client, oidSysDescrBase, oidSysDescr); err == nil {
		for _, b := range binds {
			if b.OID == oidSysDescr {
				di.SysDescr = strings.TrimSpace(snmpcore.OctetText(snmpcore.AsBytes(b.Value)))
			}
		}
	}
	di.HwVendor, di.HwModel, di.HwFirmware = chassisHardware(client)
	if di.SysName == "" {
		di.SysName = loc.SysName
	}
	// Identity MAC, over SNMP only. The bridge scalar first; without a
	// usable bridge address, the ifType / ifPhysAddress columns. A failed
	// read marks the identity incomplete; an absent table does not (a
	// device without BRIDGE-MIB has a complete identity).
	var bridge []byte
	if binds, err := readScalarRaw(client, oidDot1dBaseBridgeBase, oidDot1dBaseBridgeAddress); err != nil {
		di.identityComplete = false
	} else {
		for _, b := range binds {
			if b.OID == oidDot1dBaseBridgeAddress {
				bridge = snmpcore.AsBytes(b.Value)
			}
		}
	}
	var ifTypes, ifPhysAddrs []snmpRawBind
	types, terr := client.WalkRaw(ifType)
	macs, merr := client.WalkRaw(ifPhysAddr)
	if terr != nil || merr != nil {
		di.identityComplete = false
	}
	ifTypes, ifPhysAddrs = types, macs
	// PortMAC doubles as the second identity-MAC candidate, so the columns
	// are read even when a bridge address exists.
	di.PortMAC = identityMACFrom(nil, ifTypes, ifPhysAddrs)
	if usableIdentityMAC(bridge) {
		di.IdentityMACs = append(di.IdentityMACs, bridge)
	}
	if di.PortMAC != nil && macHex(di.PortMAC) != macHex(bridge) {
		di.IdentityMACs = append(di.IdentityMACs, di.PortMAC)
	}
	if len(di.IdentityMACs) > 0 {
		di.IdentityMAC = di.IdentityMACs[0]
	}
	if loc.ChassisIdSubtype == subtypeMacAddress {
		di.ChassisMAC = loc.ChassisId
	}
	return di
}

// identityMACFrom picks the device's identity MAC from raw reads: the bridge
// address when it is a usable factory unicast MAC, else the ifPhysAddress of
// the lowest-numbered ethernet (ifType 6) interface carrying a usable one.
// Pure, so the selection is unit-testable without a client.
func identityMACFrom(bridge []byte, types, macs []snmpRawBind) []byte {
	if usableIdentityMAC(bridge) {
		return bridge
	}
	ethernet := map[string]bool{}
	for _, b := range types {
		idx, ok := strings.CutPrefix(b.OID, ifType+".")
		if !ok {
			continue
		}
		if v, ok := snmpcore.AsInt(b.Value); ok && v == 6 { // ethernetCsmacd
			ethernet[idx] = true
		}
	}
	lowest := ""
	var mac []byte
	for _, b := range macs {
		idx, ok := strings.CutPrefix(b.OID, ifPhysAddr+".")
		if !ok || !ethernet[idx] {
			continue
		}
		v := snmpcore.AsBytes(b.Value)
		if !usableIdentityMAC(v) {
			continue
		}
		if lowest == "" || ifIndexLess(idx, lowest) {
			lowest, mac = idx, v
		}
	}
	return mac
}

// ifIndexLess compares two ifIndex suffixes numerically (10 sorts after 2),
// falling back to the byte order when a suffix is not a plain number.
func ifIndexLess(a, b string) bool {
	an, aok := parseIfIndex(a)
	bn, bok := parseIfIndex(b)
	if aok && bok {
		return an < bn
	}
	return a < b
}

// parseIfIndex parses a single numeric sub-id.
func parseIfIndex(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// sameAnchorIdentity reports whether two reads of one target carry the same
// non-empty engine id: the device is the same, only its identity MAC moved
// (a replaced module). The sysName is no evidence: a replacement device
// usually takes the name of the one it replaces.
func sameAnchorIdentity(a, b deviceIdentity) bool {
	if len(a.EngineID) > 0 && len(a.EngineID) == len(b.EngineID) {
		same := true
		for i := range a.EngineID {
			if a.EngineID[i] != b.EngineID[i] {
				same = false
			}
		}
		if same {
			return true
		}
	}
	return false
}

// chassisHardware reads the manufacturer / model / firmware nameplate of the
// device's single chassis (ENTITY-MIB entPhysical). Like chassisSerial it
// requires exactly one chassis row; a stack (>1 chassis) yields empty strings
// rather than latching onto an arbitrary member's nameplate. These are
// descriptive attributes only — never identity.
func chassisHardware(client snmpClient) (vendor, model, firmware string) {
	idx := singleChassisIndex(client)
	if idx == "" {
		return "", "", ""
	}
	read := func(base string) string {
		if binds, err := client.WalkRaw(base); err == nil {
			for _, b := range binds {
				if bIdx, ok := strings.CutPrefix(b.OID, base+"."); ok && bIdx == idx {
					return strings.TrimSpace(snmpcore.OctetText(snmpcore.AsBytes(b.Value)))
				}
			}
		}
		return ""
	}
	return read(oidEntPhysicalMfgName), read(oidEntPhysicalModelName), read(oidEntPhysicalFirmwareRev)
}

// singleChassisIndex returns the entPhysical index of the device's chassis when
// there is exactly one, or "" (no chassis, or a stack with several). Mirrors the
// chassis-selection rule chassisSerial uses for the device identity.
func singleChassisIndex(client snmpClient) string {
	var chassis []string
	if binds, err := client.WalkRaw(oidEntPhysicalClass); err == nil {
		for _, b := range binds {
			if idx, ok := strings.CutPrefix(b.OID, oidEntPhysicalClass+"."); ok {
				if v, ok := snmpcore.AsInt(b.Value); ok && v == entPhysicalClassChassis {
					chassis = append(chassis, idx)
				}
			}
		}
	}
	if len(chassis) == 1 {
		return chassis[0]
	}
	return ""
}

// chassisSerial returns the serial of the device's single chassis, or "" when
// there is no chassis row, no serial, or MORE THAN ONE chassis (a stack,
// identified further down the ladder instead), and the serials of every
// chassis row in sortedUnique form. It correlates entPhysicalClass and
// entPhysicalSerialNum by entPhysical index.
func chassisSerial(client snmpClient) (single string, all []string, ok bool) {
	ok = true
	class := map[string]int{}
	binds, err := client.WalkRaw(oidEntPhysicalClass)
	if err != nil {
		ok = false
	} else {
		for _, b := range binds {
			if idx, ok := strings.CutPrefix(b.OID, oidEntPhysicalClass+"."); ok {
				if v, ok := snmpcore.AsInt(b.Value); ok {
					class[idx] = v
				}
			}
		}
	}
	serial := map[string]string{}
	binds, err = client.WalkRaw(oidEntPhysicalSerialNum)
	if err != nil {
		ok = false
	} else {
		for _, b := range binds {
			if idx, ok := strings.CutPrefix(b.OID, oidEntPhysicalSerialNum+"."); ok {
				if sn := strings.TrimSpace(snmpcore.OctetText(snmpcore.AsBytes(b.Value))); sn != "" {
					serial[idx] = sn
				}
			}
		}
	}

	var chassis []string
	for idx, cls := range class {
		if cls == entPhysicalClassChassis {
			if sn := serial[idx]; sn != "" {
				chassis = append(chassis, sn)
			}
		}
	}
	all = sortedUnique(chassis)
	if len(chassis) == 1 {
		return chassis[0], all, ok
	}
	return "", all, ok // 0 → no usable serial; >1 → stack, use engineID
}

// sortedUnique sorts byte-wise and drops duplicates, the frozen form of
// senhub.chassis.serial_numbers: two agents must send the same list.
func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	n := 1
	for i := 1; i < len(out); i++ {
		if out[i] != out[n-1] {
			out[n] = out[i]
			n++
		}
	}
	return out[:n]
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// buildObservation maps the polled device, its interfaces, LLDP neighbours,
// routing table and bridge FDB to the frozen wire shapes:
//   - network.interface — one entity per named IF-MIB port the device owns
//     (has_interface), oper_state state-key + speed/mac/mtu/interface.type/
//     duplex descriptive; the port inventory that anchors connected_to;
//   - network.route — one entity per distinct destination CIDR the device owns
//     (has_route), next hop a scalar next_hop.ip;
//   - connected_to — bare port-to-port link adjacency from LLDP (supersedes the
//     legacy adjacent_to / forwards_to device-to-device edges, now retired).
//
// resolveNeighbor maps a discovered neighbour's identity to a network.device id.
// In production it consults the shared polled-device registry first (so a
// neighbour reconciles to the canonical id of the same device polled elsewhere)
// and falls back to resolveDeviceID; tests pass resolveDeviceID directly.
//
// Returns empty when the device cannot be identified (no usable id rung).
func buildObservation(self deviceIdentity, topo lldpTopology, routes []routeRow, ifaces []ifaceRow, addrs []ipAddr, resolveNeighbor func(deviceIdentity) string) entity.Observation {
	return buildObservationAs(selfDeviceID(self), self, topo, routes, ifaces, addrs, resolveNeighbor)
}

// buildObservationAs is buildObservation with the device's own id given, so
// the subtree an earlier id owned can be rebuilt from today's sweep.
func buildObservationAs(selfID string, self deviceIdentity, topo lldpTopology, routes []routeRow, ifaces []ifaceRow, addrs []ipAddr, resolveNeighbor func(deviceIdentity) string) entity.Observation {
	if selfID == "" {
		return entity.Observation{}
	}

	obs := entity.Observation{}
	emitted := map[string]bool{}
	// scope carries the discovery method (#253): the polled device's own
	// identity + IF-MIB inventory ride snmp-ifmib; a neighbour exists only
	// because LLDP advertised it, so it rides snmp-lldp.
	addEntity := func(id string, attrs map[string]any, scope string) {
		if id == "" || emitted[id] {
			return
		}
		emitted[id] = true
		obs.Entities = append(obs.Entities, deviceEntity(id, attrs, scope))
	}
	addEntity(selfID, selfAttrs(self), entity.ScopeSNMPIFMIB)

	// monitors edge: agent → polled device. A configured target is anchored to
	// the agent's monitoring subgraph even when it exposes no named interface,
	// route or address, which would otherwise leave it with no relation and
	// have the anti-orphan guard drop it. Skipped without an agent id: the
	// consumer would buffer an unresolvable From, then drop it.
	if agentID := agentstate.GetAgentInstanceID(); agentID != "" {
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relMonitors,
			FromType: entityTypeServiceInstance, FromID: map[string]any{idKeyServiceInstanceID: agentID},
			ToType: entityTypeNetworkDevice, ToID: deviceKey(selfID),
		})
	}

	// same_as — the polled device keyed by serial (or another rung above the
	// MAC) is also the device its LLDP neighbours name by chassis MAC: an agent
	// polling a neighbour resolves this device as mac:<chassis MAC> and its
	// connected_to edges otherwise target an entity nothing else names.
	if alias := chassisMACAlias(selfID, self); alias != "" {
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     entity.RelSameAs,
			FromType: entityTypeNetworkDevice, FromID: deviceKey(selfID),
			ToType: entityTypeNetworkDevice, ToID: deviceKey(alias),
			Attributes: map[string]any{"confidence": 1.0, "basis": "lldp_chassis"},
		})
	}

	// network.interface — the device's ports as entities it owns. Bounded by
	// the device's port count; notPresent and unnamed rows are skipped, and a
	// duplicate network.interface.name keeps the first (identity is {device, name}).
	// Addresses per ifIndex with their mask, for the interface's
	// descriptive network attributes (ipAddrTable, IP-MIB).
	ifIPs := map[string][]string{}
	ifPrefixes := map[string]map[string]int{}
	for _, a := range addrs {
		ifIPs[a.IfIndex] = append(ifIPs[a.IfIndex], a.IP)
		if ifPrefixes[a.IfIndex] == nil {
			ifPrefixes[a.IfIndex] = map[string]int{}
		}
		ifPrefixes[a.IfIndex][a.IP] = a.Prefix
	}
	ifaceSeen := map[string]bool{}
	for _, ifc := range ifaces {
		if ifc.Name == "" || ifc.OperStatus == ifOperNotPresent || ifaceSeen[ifc.Name] {
			continue
		}
		ifaceSeen[ifc.Name] = true
		portID := map[string]any{idKeyNetworkDevice: selfID, idKeyInterfaceName: ifc.Name}
		attrs := map[string]any{}
		if st, ok := operStateName(ifc.OperStatus); ok {
			attrs[attrOperState] = st
		}
		if ifc.SpeedMbps > 0 {
			attrs[attrSpeed] = ifc.SpeedMbps * 1_000_000 // Mbit/s → bit/s
		}
		if ifc.Mac != "" {
			attrs[attrMac] = ifc.Mac
		}
		if ifc.Mtu > 0 {
			attrs[attrMtu] = ifc.Mtu
		}
		if t := ifTypeName(ifc.IfType); t != "" {
			attrs[attrIfType] = t
		}
		if d := duplexName(ifc.Duplex); d != "" {
			attrs[attrDuplex] = d
		}
		for k, v := range entity.InterfaceNetworkAttributes(ifIPs[ifc.Index], ifPrefixes[ifc.Index]) {
			attrs[k] = v
		}
		obs.Entities = append(obs.Entities, entity.Entity{
			Type: entityTypeNetworkInterface, ID: portID, Attributes: attrs, Scope: entity.ScopeSNMPIFMIB,
		})
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relHasInterface,
			FromType: entityTypeNetworkDevice, FromID: deviceKey(selfID),
			ToType: entityTypeNetworkInterface, ToID: portID,
		})
	}

	// network.interface.name lookups for connected_to: prefer the IF-MIB ifName so the
	// local port matches the network.interface entity emitted above (most gear
	// numbers lldpLocPortNum as ifIndex, so this hits); fall back to the LLDP
	// local-port table.
	ifOperByName := make(map[string]int, len(ifaces))
	for _, ifc := range ifaces {
		if ifc.Name != "" && ifc.OperStatus != 0 {
			ifOperByName[ifc.Name] = ifc.OperStatus
		}
	}
	ifIndexName := make(map[string]string, len(ifaces))
	for _, ifc := range ifaces {
		ifIndexName[ifc.Index] = ifc.Name
	}

	// connected_to — bare port-to-port link adjacency (supersedes adjacent_to).
	// Both endpoints are network.interface entities; the local one was emitted
	// above, the remote one by the neighbour's own poll. The neighbour device
	// is not built here: no relation targets a device, so the anti-orphan
	// guard dropped it on every cycle with a warning, and where the neighbour
	// is also polled its thin copy competed with the full one under the same
	// key. The link is skipped when either port cannot be named by exact
	// identity (no phantom port — point 7): an unnamed local port, an
	// unresolvable neighbour, or a MAC-only remote port.
	// The device seen through its own LLDP table resolves by its LLDP chassis
	// MAC, which may differ from the SNMP identity MAC it is keyed by.
	selfLLDPID := resolveDeviceID(deviceIdentity{ChassisMAC: self.ChassisMAC})
	for _, n := range topo.Neighbors {
		nID := resolveNeighbor(neighborIdentity(n))
		if nID == "" || nID == selfID || (selfLLDPID != "" && nID == selfLLDPID) {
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
		if st, ok := ifOperByName[localIf]; ok && st != ifOperUp {
			continue
		}
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relConnectedTo,
			FromType: entityTypeNetworkInterface, FromID: interfacePortKey(selfID, localIf),
			ToType: entityTypeNetworkInterface, ToID: interfacePortKey(nID, remoteIf),
		})
	}

	// network.address — the device's interface IPs as entities, bound to their
	// interface. The SAME network.address {ip} node is referenced by a host's
	// next_hop_via when this device is that host's gateway, so the shared
	// address joins the host and device topology graphs. Keyed by IP alone, so
	// the IP MUST be globally unique: host-local / non-routable addresses
	// (loopback, link-local, wildcard, the Docker default-bridge gateway
	// 172.17.0.1 that exists on every host) are skipped — a shared node for them
	// would falsely link unrelated devices (network-derived-identity anti-pattern,
	// Toise otel-mapping contract). Skipped too when the interface cannot be named.
	addrSeen := map[string]bool{}
	for _, a := range addrs {
		ifName := ifIndexName[a.IfIndex]
		if addrSeen[a.IP] || !addressPublishable(a.IP, ifName) {
			continue
		}
		addrSeen[a.IP] = true
		addrID := map[string]any{idKeyNetworkAddress: a.IP}
		obs.Entities = append(obs.Entities, entity.Entity{Type: entityTypeNetworkAddress, ID: addrID, Scope: entity.ScopeSNMPIFMIB})
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relBoundTo,
			FromType: entityTypeNetworkAddress, FromID: addrID,
			ToType: entityTypeNetworkInterface, ToID: interfacePortKey(selfID, ifName),
		})
	}

	// network.route — the polled device's routes as entities it owns. The
	// route emission lives in route_entities.go so the type/protocol/egress
	// and bound counter rules stay with the route vocabulary.
	appendRouteEntities(&obs, selfID, self, routes, ifaces, addrSeen)

	return obs
}

// registerInterfaceMacs records which interface of the device OWNS each MAC.
// An aggregate (ieee8023adLag) borrows a member's address, so it owns a MAC
// only when no physical interface carries it; when two physical interfaces
// carry the same MAC, ownership is undecidable and nothing is registered:
// a resolution must hold both identities, not one and a half.
func (s *snmpEntitySource) registerInterfaceMacs(deviceID string, ifaces []ifaceRow) {
	if s.macIndex == nil || deviceID == "" {
		return
	}
	for mac, name := range interfaceMACOwners(ifaces) {
		s.macIndex.Register(mac, deviceID, name)
	}
}

// interfaceMACOwners returns MAC → owning interface name for one device.
func interfaceMACOwners(ifaces []ifaceRow) map[string]string {
	physical := map[string][]string{}
	aggregate := map[string][]string{}
	for _, ifc := range ifaces {
		if ifc.Mac == "" || ifc.Name == "" {
			continue
		}
		if ifc.IfType == ifTypeIEEE8023adLag {
			aggregate[ifc.Mac] = append(aggregate[ifc.Mac], ifc.Name)
		} else {
			physical[ifc.Mac] = append(physical[ifc.Mac], ifc.Name)
		}
	}
	out := map[string]string{}
	for mac, names := range physical {
		if len(names) == 1 {
			out[mac] = names[0]
		}
	}
	for mac, names := range aggregate {
		if _, carried := physical[mac]; !carried && len(names) == 1 {
			out[mac] = names[0]
		}
	}
	return out
}

// appendResolvesNeighbors adds the device's link-layer neighbours: every
// learned MAC when the neighbours parameter is on, otherwise only this host's
// own NICs, and only when resolves_to is enabled.
func (s *snmpEntitySource) appendResolvesNeighbors(obs entity.Observation, res sweepResult) entity.Observation {
	if res.deviceID == "" {
		return obs
	}
	if !s.cfg.Neighbors {
		return s.appendHostNICNeighbors(obs, res)
	}

	ownMACs := make(map[string]bool)
	for _, ifc := range res.ifaces {
		if canon, ok := entity.CanonicalMACString(ifc.Mac); ok {
			ownMACs[canon] = true
		}
	}

	type rowGroup struct {
		ports     map[string]bool
		addresses map[string]bool
		bases     map[string]bool
	}
	groups := map[string]*rowGroup{}

	addRow := func(mac string, ifIndex int, basis, ip string) {
		canon, ok := entity.CanonicalMACString(mac)
		if !ok || ownMACs[canon] {
			return
		}
		port := res.ifNames[strconv.Itoa(ifIndex)]
		if port == "" {
			return
		}
		if basis == "arp" {
			addr, err := netip.ParseAddr(ip)
			if err != nil || addr.IsLinkLocalUnicast() {
				return
			}
		}
		g := groups[canon]
		if g == nil {
			g = &rowGroup{
				ports:     map[string]bool{},
				addresses: map[string]bool{},
				bases:     map[string]bool{},
			}
			groups[canon] = g
		}
		g.ports[port] = true
		if basis == "arp" {
			g.addresses[ip] = true
		}
		g.bases[basis] = true
	}

	for _, e := range res.fdb {
		addRow(e.MAC, e.IfIndex, "fdb", "")
	}
	for _, e := range res.arp {
		addRow(e.MAC, e.IfIndex, "arp", e.IP)
	}
	if len(groups) == 0 {
		applyNeighborCounters(&obs, res.deviceID, 0, s.maxNeighbors())
		return obs
	}

	resolutions := map[string]map[string]any{}
	skipMAC := map[string]bool{}

	hostMACs, err := s.hostInterfaceMACs()
	if err != nil {
		s.moduleLogger.Debug().
			Err(err).
			Str("target", s.cfg.Target).
			Msg("host interface MAC scan failed; neighbors emitted without host resolution")
		hostMACs = map[string]string{}
	}
	hostID := s.hostID()
	for mac := range groups {
		if hostID != "" && hostMACs[mac] != "" {
			resolutions[mac] = map[string]any{
				idKeyHost:          hostID,
				idKeyInterfaceName: hostMACs[mac],
			}
			continue
		}
		if e, ok := s.macIndex.Lookup(mac); ok && e.DeviceID != "" && e.Name != "" {
			if e.DeviceID == res.deviceID {
				skipMAC[mac] = true
				continue
			}
			resolutions[mac] = map[string]any{
				idKeyNetworkDevice: e.DeviceID,
				idKeyInterfaceName: e.Name,
			}
		}
	}

	s.neighborKeptMu.Lock()
	defer s.neighborKeptMu.Unlock()
	kept := s.neighborKept[res.deviceID]
	if kept == nil {
		kept = map[string]bool{}
	}

	type candidate struct {
		mac          string
		hasResolves  bool
		hasAddresses bool
	}
	candidates := make([]candidate, 0, len(groups))
	for mac, g := range groups {
		if skipMAC[mac] {
			continue
		}
		candidates = append(candidates, candidate{
			mac:          mac,
			hasResolves:  resolutions[mac] != nil,
			hasAddresses: len(g.addresses) > 0,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].hasResolves != candidates[j].hasResolves {
			return candidates[i].hasResolves
		}
		if candidates[i].hasAddresses != candidates[j].hasAddresses {
			return candidates[i].hasAddresses
		}
		// Stickiness only breaks ties inside a class: a flood of unknown
		// MACs must not hold places against a neighbour resolved later.
		if iKept, jKept := kept[candidates[i].mac], kept[candidates[j].mac]; iKept != jKept {
			return iKept
		}
		return candidates[i].mac < candidates[j].mac
	})

	n := s.maxNeighbors()
	omitted := len(candidates) - n
	if omitted < 0 {
		omitted = 0
	}
	if s.neighborCapChanged(res.deviceID, omitted) {
		s.moduleLogger.Info().
			Str("target", s.cfg.Target).
			Str("device", res.deviceID).
			Int("kept", n).
			Int("omitted", omitted).
			Int("max_neighbors", n).
			Msg("neighbor table bound: some neighbors omitted")
	}
	if omitted > 0 {
		candidates = candidates[:n]
	}

	newKept := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		newKept[cand.mac] = true
	}
	if s.neighborKept == nil {
		s.neighborKept = map[string]map[string]bool{}
	}
	s.neighborKept[res.deviceID] = newKept

	applyNeighborCounters(&obs, res.deviceID, omitted, n)

	sort.Slice(candidates, func(i, j int) bool { return candidates[i].mac < candidates[j].mac })

	for _, cand := range candidates {
		mac := cand.mac
		g := groups[mac]
		id := map[string]any{idKeyNetworkDevice: res.deviceID, idKeyNeighborMAC: mac}
		attrs := map[string]any{}

		if len(g.addresses) > 0 {
			attrs[attrNeighborAddresses] = sortedStrings(g.addresses)
		}

		ports := sortedStrings(g.ports)
		scope := entity.ScopeSNMPARP
		if g.bases["fdb"] {
			scope = entity.ScopeSNMPFDB
		}

		obs.Entities = append(obs.Entities, entity.Entity{
			Type:           entityTypeNetworkNeighbor,
			ID:             id,
			Scope:          scope,
			Attributes:     attrs,
			Cadence:        entity.NeighborLiveness,
			RetireByExpiry: true,
		})

		for _, port := range ports {
			obs.Relations = append(obs.Relations, entity.Relation{
				Type:     relNeighborOf,
				FromType: entityTypeNetworkNeighbor,
				FromID:   id,
				ToType:   entityTypeNetworkInterface,
				ToID:     interfacePortKey(res.deviceID, port),
			})
		}

		if target := resolutions[mac]; target != nil {
			for _, basis := range []string{"fdb", "arp"} {
				if !g.bases[basis] {
					continue
				}
				conf := resolveConfidenceARPNDP
				if basis == "fdb" {
					conf = resolveConfidenceFDB
				}
				obs.Relations = append(obs.Relations, entity.Relation{
					Type:     relResolvesTo,
					FromType: entityTypeNetworkNeighbor,
					FromID:   id,
					ToType:   entityTypeNetworkInterface,
					ToID:     target,
					Attributes: map[string]any{
						attrBasis:      basis,
						attrConfidence: conf,
					},
				})
			}
		}
	}
	return obs
}

type l2Rows struct {
	fdb []fdbEntry
	arp []arpEntry
}

// discoveredL2Rows reads a discovered device's FDB and ARP tables, keeping
// the last successful read of a table whose walk fails, as the sweep of the
// polled target does.
func (s *snmpEntitySource) discoveredL2Rows(deviceID string, client snmpClient) ([]fdbEntry, []arpEntry) {
	s.discL2Mu.Lock()
	prev := s.discL2[deviceID]
	s.discL2Mu.Unlock()
	next := prev
	if fdbs, err := collectFDB(client); err == nil {
		next.fdb = fdbs
	} else {
		s.moduleLogger.Debug().Err(err).Str("device", deviceID).Int("kept_rows", len(prev.fdb)).
			Msg("bridge FDB walk failed; keeping the previous rows")
	}
	if arps, err := collectARP(client); err == nil {
		next.arp = arps
	} else {
		s.moduleLogger.Debug().Err(err).Str("device", deviceID).Int("kept_rows", len(prev.arp)).
			Msg("ARP walk failed; keeping the previous rows")
	}
	s.discL2Mu.Lock()
	if s.discL2 == nil {
		s.discL2 = map[string]l2Rows{}
	}
	s.discL2[deviceID] = next
	s.discL2Mu.Unlock()
	return next.fdb, next.arp
}

// forgetDiscoveredL2 drops what is kept for a discovered device that left:
// its rows, its announced neighbour cut, and its sticky neighbour set.
func (s *snmpEntitySource) forgetDiscoveredL2(deviceID string) {
	s.discL2Mu.Lock()
	delete(s.discL2, deviceID)
	s.discL2Mu.Unlock()
	s.mu.Lock()
	delete(s.neighborCapWarned, deviceID)
	s.mu.Unlock()
	s.neighborKeptMu.Lock()
	delete(s.neighborKept, deviceID)
	s.neighborKeptMu.Unlock()
}

// neighborCapChanged records how many neighbours of a device the bound cut
// and reports whether a log line is due: the observation is rebuilt at every
// report, so the cut is announced once, and again only when it moves.
func (s *snmpEntitySource) neighborCapChanged(deviceID string, omitted int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, seen := s.neighborCapWarned[deviceID]
	if omitted == 0 {
		delete(s.neighborCapWarned, deviceID)
		return false
	}
	if seen && prev == omitted {
		return false
	}
	if s.neighborCapWarned == nil {
		s.neighborCapWarned = map[string]int{}
	}
	s.neighborCapWarned[deviceID] = omitted
	return true
}

// applyNeighborCounters publishes the max_neighbors cut on the device, so a
// table cut by the bound is never read as a complete one.
func applyNeighborCounters(obs *entity.Observation, deviceID string, omitted, limit int) {
	for i := range obs.Entities {
		if obs.Entities[i].Type == entityTypeNetworkDevice && obs.Entities[i].ID[idKeyNetworkDevice] == deviceID {
			if obs.Entities[i].Attributes == nil {
				obs.Entities[i].Attributes = map[string]any{}
			}
			obs.Entities[i].Attributes[attrNeighborsTruncated] = omitted > 0
			obs.Entities[i].Attributes[attrNeighborsLimit] = int64(limit)
			return
		}
	}
}

// l2Wanted reports whether the FDB and ARP tables are read: for the
// learned-neighbour inventory, or for the host-NIC resolution.
func (s *snmpEntitySource) l2Wanted() bool {
	return s.cfg.Neighbors || (s.macIndex != nil && s.macIndex.Enabled())
}

func (s *snmpEntitySource) maxNeighbors() int {
	if s.cfg.MaxNeighbors <= 0 {
		return defaultMaxNeighbors
	}
	return s.cfg.MaxNeighbors
}

func sortedStrings(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for s := range set {
		if s != "" {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// appendHostNICNeighbors keeps, of the device's FDB and ARP rows, only the
// MACs of this agent host's own NICs: the port the host is plugged into.
// It is what runs when the learned-neighbour inventory is off.
func (s *snmpEntitySource) appendHostNICNeighbors(obs entity.Observation, res sweepResult) entity.Observation {
	if s.macIndex == nil || !s.macIndex.Enabled() || res.deviceID == "" {
		return obs
	}

	hostMACs, err := s.hostInterfaceMACs()
	if err != nil {
		s.moduleLogger.Debug().Err(err).Str("target", s.cfg.Target).
			Msg("host interface MAC scan failed; skipping network.neighbor emission")
		return obs
	}
	if len(hostMACs) == 0 {
		return obs
	}

	hostID := s.hostID()
	if hostID == "" {
		return obs
	}

	ifName := func(ifIndex int) string {
		if res.ifNames == nil {
			return ""
		}
		return res.ifNames[strconv.Itoa(ifIndex)]
	}

	type heard struct {
		ifName     string
		hostIface  string
		basis      string
		confidence float64
	}
	groups := map[string][]heard{}
	add := func(mac string, ifIndex int, basis string, confidence float64) {
		canon, ok := entity.CanonicalMACString(mac)
		if !ok {
			return
		}
		hostIface, ok := hostMACs[canon]
		if !ok || hostIface == "" {
			return
		}
		port := ifName(ifIndex)
		if port == "" {
			return
		}
		groups[canon] = append(groups[canon], heard{
			ifName:     port,
			hostIface:  hostIface,
			basis:      basis,
			confidence: confidence,
		})
	}

	for _, e := range res.fdb {
		add(e.MAC, e.IfIndex, "fdb", resolveConfidenceFDB)
	}
	for _, e := range res.arp {
		add(e.MAC, e.IfIndex, "arp", resolveConfidenceARPNDP)
	}
	if len(groups) == 0 {
		return obs
	}

	macs := make([]string, 0, len(groups))
	for mac := range groups {
		macs = append(macs, mac)
	}
	sort.Strings(macs)

	for _, mac := range macs {
		entries := groups[mac]
		id := map[string]any{idKeyNetworkDevice: res.deviceID, idKeyNeighborMAC: mac}
		obs.Entities = append(obs.Entities, entity.Entity{
			Type:  entityTypeNetworkNeighbor,
			ID:    id,
			Scope: entity.ScopeSNMPIFMIB,
		})

		seenNeighborOf := map[string]bool{}
		seenResolves := map[string]bool{}
		for _, e := range entries {
			if !seenNeighborOf[e.ifName] {
				seenNeighborOf[e.ifName] = true
				obs.Relations = append(obs.Relations, entity.Relation{
					Type:     relNeighborOf,
					FromType: entityTypeNetworkNeighbor,
					FromID:   id,
					ToType:   entityTypeNetworkInterface,
					ToID:     interfacePortKey(res.deviceID, e.ifName),
				})
			}

			key := e.basis + "\x00" + e.hostIface
			if !seenResolves[key] {
				seenResolves[key] = true
				obs.Relations = append(obs.Relations, entity.Relation{
					Type:     relResolvesTo,
					FromType: entityTypeNetworkNeighbor,
					FromID:   id,
					ToType:   entityTypeNetworkInterface,
					ToID:     map[string]any{idKeyHost: hostID, idKeyInterfaceName: e.hostIface},
					Attributes: map[string]any{
						attrBasis:      e.basis,
						attrConfidence: e.confidence,
					},
				})
			}
		}
	}
	return obs
}

func deviceEntity(id string, attrs map[string]any, scope string) entity.Entity {
	return entity.Entity{Type: entityTypeNetworkDevice, ID: deviceKey(id), Attributes: attrs, Scope: scope}
}

func deviceKey(id string) map[string]any {
	return map[string]any{idKeyNetworkDevice: id}
}

// interfacePortKey is the exact identity of a network.interface entity: its
// owning device plus the port name.
func interfacePortKey(deviceID, ifName string) map[string]any {
	return map[string]any{idKeyNetworkDevice: deviceID, idKeyInterfaceName: ifName}
}

func (s *snmpEntitySource) dropOwnInterfaceAddressBindings(obs *entity.Observation, res sweepResult) {
	if s.hostInterfaceMACs == nil {
		return
	}
	hostMACs, err := s.hostInterfaceMACs()
	if err != nil {
		s.moduleLogger.Debug().
			Err(err).
			Str("target", s.cfg.Target).
			Msg("host interface MAC scan failed; address bindings kept")
		return
	}
	if len(hostMACs) == 0 {
		return
	}
	// The host probe binds the same addresses to the host's own interfaces; both
	// edges would retract each other every cycle, so only the host's is kept.
	ownNames := make(map[string]bool)
	for _, ifc := range res.ifaces {
		if ifc.Mac != "" {
			if _, ok := hostMACs[ifc.Mac]; ok {
				ownNames[ifc.Name] = true
			}
		}
	}
	if len(ownNames) == 0 {
		return
	}
	kept := obs.Relations[:0]
	for _, rel := range obs.Relations {
		if rel.Type == relBoundTo && rel.ToType == entityTypeNetworkInterface {
			if dev, ok := rel.ToID[idKeyNetworkDevice].(string); ok && dev == res.deviceID {
				if name, ok := rel.ToID[idKeyInterfaceName].(string); ok && ownNames[name] {
					continue
				}
			}
		}
		kept = append(kept, rel)
	}
	obs.Relations = kept
}

// selfAttrs carries only observer-independent descriptive
// attributes (ENTITY-DETECTION.md §6b): the same device seen by two agents
// must not flap on last-writer-wins. The address this agent polled is not
// one of them: three agents reaching a router through three of its
// addresses rewrote it in turn on every report. The device's addresses are
// published as network.address entities bound to its interfaces.
func selfAttrs(self deviceIdentity) map[string]any {
	attrs := map[string]any{}
	add := func(k, v string) {
		if v != "" {
			attrs[k] = v
		}
	}
	add("sys.name", self.SysName)
	add(attrSysDescr, self.SysDescr)
	add("device.role", deviceRole(self.Services))
	// hw.vendor is the short IANA enterprise name; the ENTITY-MIB
	// manufacturer string is only a fallback (toise contract, ent#798).
	// Some numbers name the SNMP agent software, not who built the
	// hardware: the ENTITY-MIB manufacturer says more, and with none the
	// vendor is left out rather than misnamed.
	if v := vendorName(self.VendorPEN); v != "" && !agentSoftwarePENs[self.VendorPEN] {
		attrs[attrHwVendor] = v
		attrs[attrHwVendorSource] = "iana_pen"
	} else if v := strings.TrimSpace(self.HwVendor); v != "" {
		attrs[attrHwVendor] = v
		attrs[attrHwVendorSource] = "entity_mib"
	}
	add(attrHwModel, self.HwModel)
	add(attrHwFirmwareVer, self.HwFirmware)
	// The raw identity parts, whichever rung the id took, so the rung a
	// device would move to is readable from the graph.
	add(attrHwSerial, strings.TrimSpace(self.Serial))
	if len(self.ChassisSerials) > 0 {
		attrs[attrChassisSerials] = append([]string(nil), self.ChassisSerials...)
	}
	if usableChassisMAC(self.ChassisMAC) {
		add(attrChassisMAC, macHex(self.ChassisMAC))
	}
	if len(self.EngineID) > 0 {
		add(attrEngineID, hex.EncodeToString(self.EngineID))
	}
	return attrs
}

// agentSoftwarePENs are enterprise numbers of SNMP agent software (net-snmp,
// its UCD-SNMP ancestor, the Windows SNMP service) rather than of a hardware
// maker.
var agentSoftwarePENs = map[string]bool{"8072": true, "2021": true, "311": true}

// deviceRole infers a readable role from the IF-MIB-adjacent sysServices
// bitmask (sum of 2^(layer-1) over the OSI layers the device offers): a device
// that forwards at layer 3 is a router, one that only bridges at layer 2 is a
// switch. Returns "" when sysServices is unread or offers neither.
func deviceRole(services int) string {
	switch {
	case services&0x04 != 0: // layer 3 (internet) → forwards/routes
		return "router"
	case services&0x02 != 0: // layer 2 (datalink) only → bridges/switches
		return "switch"
	default:
		return ""
	}
}

// vendorName maps a vendor's IANA Private Enterprise Number to a readable name
// for the common network vendors; an unknown PEN returns "" (the PEN already
// rides in the serial:<PEN>:… identity, so it is never lost).
func vendorName(pen string) string {
	switch pen {
	case "9":
		return "cisco"
	case "2636":
		return "juniper"
	case "30065":
		return "arista"
	case "2011":
		return "huawei"
	case "11":
		return "hp"
	case "674":
		return "dell"
	case "6027":
		return "dell-force10"
	case "25506":
		return "h3c"
	case "1916":
		return "extreme"
	case "14988":
		return "mikrotik"
	case "8072":
		return "net-snmp"
	case "12356":
		return "fortinet"
	default:
		return ""
	}
}

func (s *snmpEntitySource) buildQuiet(res sweepResult, now time.Time) entity.Observation {
	obs, _ := s.build(res, now)
	return obs
}

// stampObservedAt sets ObservedAt on entities that do not already carry an
// older observation time.
func stampObservedAt(obs *entity.Observation, at time.Time) {
	for i := range obs.Entities {
		if obs.Entities[i].ObservedAt.IsZero() {
			obs.Entities[i].ObservedAt = at
		}
	}
}

// droppedEntities returns the entities of before that after no longer holds.
// After a partial sweep these are what the failed walk could not read, so
// they stop being re-asserted, without a delete, rather than seen gone.
func droppedEntities(before, after entity.Observation) []entity.Entity {
	kept := make(map[string]bool, len(after.Entities))
	for _, e := range after.Entities {
		kept[entityIdentity(e)] = true
	}
	var out []entity.Entity
	for _, e := range before.Entities {
		if !kept[entityIdentity(e)] {
			out = append(out, e)
		}
	}
	return out
}

// addressPublishable is the rule buildObservation applies before it emits an
// interface address as a network.address bound to its interface.
func addressPublishable(ip, ifName string) bool {
	return ifName != "" && entity.AddressEdgeAllowed(ip) && !entity.IsContainerBridgeIface(ifName)
}

// publishedAddresses is the set of addresses buildObservation emits as
// network.address for these rows, keyed on the canonical address text.
func publishedAddresses(addrs []ipAddr, ifaces []ifaceRow) map[string]bool {
	ifIndexName := make(map[string]string, len(ifaces))
	for _, ifc := range ifaces {
		ifIndexName[ifc.Index] = ifc.Name
	}
	out := map[string]bool{}
	for _, a := range addrs {
		if !addressPublishable(a.IP, ifIndexName[a.IfIndex]) {
			continue
		}
		if ip, err := netip.ParseAddr(a.IP); err == nil {
			out[ip.Unmap().String()] = true
		}
	}
	return out
}

func entityIdentity(e entity.Entity) string {
	keys := make([]string, 0, len(e.ID))
	for k := range e.ID {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(e.Type)
	for _, k := range keys {
		fmt.Fprintf(&b, "|%s=%v", k, e.ID[k])
	}
	return b.String()
}

// DepartureReason implements entity.DepartureSource: a device's neighbours
// come from its ARP and bridge tables, caches that forget idle entries, so a
// neighbour that stops being listed aged out, not seen to leave. Devices,
// interfaces and routes keep the default.
func (s *snmpEntitySource) DepartureReason(e entity.Entity) string {
	switch e.Type {
	case entityTypeNetworkNeighbor:
		return entity.ReasonAgedOut
	case entityTypeNetworkRoute:
		if s.routeExcluded(e) {
			return entity.ReasonExcludedByConfig
		}
	}
	return ""
}

// recordExcludedRoutes replaces the set of routes the filter left out of the
// last complete read of deviceID.
func (s *snmpEntitySource) recordExcludedRoutes(deviceID string, filtered []routeRow) {
	if deviceID == "" {
		return
	}
	set := make(map[string]bool, len(filtered))
	for _, nr := range filtered {
		set[entityIdentity(routeFilterEntity(deviceID, nr))] = true
	}
	s.excludedMu.Lock()
	defer s.excludedMu.Unlock()
	if s.excludedRoutes == nil {
		s.excludedRoutes = map[string]map[string]bool{}
	}
	if len(set) == 0 {
		delete(s.excludedRoutes, deviceID)
		return
	}
	s.excludedRoutes[deviceID] = set
}

func (s *snmpEntitySource) routeExcluded(e entity.Entity) bool {
	deviceID, _ := e.ID[idKeyNetworkDevice].(string)
	s.excludedMu.Lock()
	defer s.excludedMu.Unlock()
	return s.excludedRoutes[deviceID][entityIdentity(e)]
}

var (
	_ entity.CadenceSource    = (*snmpEntitySource)(nil)
	_ entity.DepartureSource  = (*snmpEntitySource)(nil)
	_ entity.UnobservedSource = (*snmpEntitySource)(nil)
)

func (s *snmpEntitySource) discoveryView() (entity.Observation, bool) {
	s.discMu.Lock()
	defer s.discMu.Unlock()
	return s.discObs, s.discRan
}

// IdentityCollisions returns the number of times a distinct target resolved to
// a device id already claimed by another target with evidence of a different
// physical device.
func (s *snmpEntitySource) IdentityCollisions() uint64 {
	return s.identityCollisions.Load()
}

// claimDeviceID records the resolved device id for s.cfg.Target and port and, on a
// collision with a different target, increments the collision counter, logs
// once per colliding pair, and falls back to the next identity rung (the
// registry has marked the colliding id ambiguous). It returns the id the
// sweep must use. Call this immediately after resolving the device id in
// sweep.
func (s *snmpEntitySource) claimDeviceID(id string, self deviceIdentity, now time.Time) string {
	if s.registry == nil || id == "" {
		return id
	}
	claimTarget := net.JoinHostPort(s.cfg.Target, strconv.Itoa(int(s.cfg.Port)))
	// Bounded by the number of identity candidates: each collision marks
	// the id ambiguous, so the next resolution moves one rung down.
	for range deviceIDCandidates(self) {
		other, collided, firstWarn := s.registry.claimID(id, claimTarget, self, now)
		if err := s.registry.persistErrOnce(); err != nil && s.persistWarnLogged.CompareAndSwap(false, true) {
			s.moduleLogger.Warn().Err(err).Str("target", s.cfg.Target).
				Msg("could not persist the ambiguous device id file")
		}
		if err := s.registry.loadErrOnce(); err != nil && s.loadWarnLogged.CompareAndSwap(false, true) {
			s.moduleLogger.Warn().Err(err).Str("target", s.cfg.Target).
				Msg("could not read the ambiguous device id file; ids two devices shared may be reused")
		}
		if !collided {
			return id
		}
		s.identityCollisions.Add(1)
		next := selfDeviceIDAvoiding(self, s.registry.isAmbiguous)
		if firstWarn {
			s.moduleLogger.Warn().
				Str("target", s.cfg.Target).
				Str("other_target", other.target).
				Str("device_id", id).
				Str("next_device_id", next).
				Str("sys_name", self.SysName).
				Str("other_sys_name", other.sysName).
				Msg("identity value shared by two devices; using the next identity rung")
		}
		if next == "" || next == id {
			return id
		}
		id = next
	}
	return id
}

// checkEngineIDMAC compares the MAC an engine id embeds with the device's
// chassis MAC. A difference says the engine id was not derived from this
// chassis (set by configuration, or kept across a stack master change); it
// does not say which of two devices holds the "right" one.
func (s *snmpEntitySource) checkEngineIDMAC(self deviceIdentity) {
	embedded, ok := engineIDMAC(self.EngineID)
	if !ok || !usableChassisMAC(self.ChassisMAC) {
		s.engineMACMismatch.Store(false)
		return
	}
	chassis := macHex(self.ChassisMAC)
	emb := macHex(embedded)
	if emb == chassis {
		s.engineMACMismatch.Store(false)
		return
	}
	s.engineMACMismatch.Store(true)
	pair := emb + "/" + chassis
	if prev, _ := s.engineMACWarned.Load().(string); prev == pair {
		return
	}
	s.engineMACWarned.Store(pair)
	s.moduleLogger.Warn().
		Str("target", s.cfg.Target).
		Str("engine_id", hex.EncodeToString(self.EngineID)).
		Str("embedded_mac", emb).
		Str("chassis_mac", chassis).
		Msg("snmpEngineID does not embed the chassis MAC")
}

// EngineIDMACMismatch reports whether the last sweep found an engine id that
// embeds a MAC other than the chassis MAC.
func (s *snmpEntitySource) EngineIDMACMismatch() bool {
	return s.engineMACMismatch.Load()
}

// penComware is the IANA enterprise number of H3C, under which Comware
// writes its engine ids.
const penComware = 25506

// engineIDMAC returns the MAC an snmpEngineID embeds, when its format says
// so: the RFC 3411 MAC format (byte 5 = 3), or the Comware enterprise
// format 0x80 followed by six MAC bytes. Any other engine id embeds no MAC
// this can read.
func engineIDMAC(e []byte) ([]byte, bool) {
	if len(e) < 11 || e[0]&0x80 == 0 {
		return nil, false
	}
	pen := int(e[0]&0x7f)<<24 | int(e[1])<<16 | int(e[2])<<8 | int(e[3])
	switch {
	case e[4] == 3 && len(e) == 11:
		return e[5:11], true
	case e[4] == 0x80 && pen == penComware:
		return e[5:11], true
	default:
		return nil, false
	}
}

// chassisMACAlias is the mac: id the device's LLDP neighbours resolve it to,
// when that differs from the id it is keyed by here; "" when the device is
// already keyed by its chassis MAC or advertises no usable one.
func chassisMACAlias(selfID string, self deviceIdentity) string {
	if !usableChassisMAC(self.ChassisMAC) {
		return ""
	}
	// Built by the same function the neighbour side uses, so the two keys
	// cannot drift apart. The SNMP identity MAC usually equals the LLDP
	// chassis MAC; when it does not, the neighbours' key is the alias.
	alias := resolveDeviceID(deviceIdentity{ChassisMAC: self.ChassisMAC})
	if alias == selfID {
		return ""
	}
	return alias
}

// appendCDP draws the links the CDP cache gives and records how many
// neighbours it could not resolve.
func (s *snmpEntitySource) appendCDP(obs *entity.Observation, selfID string, cdp []cdpNeighbor, ifaces []ifaceRow, now time.Time) {
	unresolved := appendCDPLinks(obs, selfID, cdp, ifaces, func(n cdpNeighbor) (string, string, bool) {
		return s.registry.resolveCDP(n, now)
	})
	s.cdpUnresolved.Store(int64(unresolved))
}

// CDPUnresolved is how many CDP neighbours the last sweep left unlinked.
func (s *snmpEntitySource) CDPUnresolved() int64 {
	return s.cdpUnresolved.Load()
}

// WalkFailures returns the failed topology walks per table since the start.
func (s *snmpEntitySource) WalkFailures() map[string]uint64 {
	return s.walkFailures.snapshot()
}
