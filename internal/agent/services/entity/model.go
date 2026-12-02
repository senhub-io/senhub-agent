// Package entity holds the agent's neutral model for OpenTelemetry entity
// events and relation events, plus the detectors that build them from what
// the agent knows and discovers about infrastructure.
//
// The model is deliberately free of any OTel SDK dependency: detectors
// produce neutral Entity/Relation/Event values, and a sink (today the OTLP
// strategy) encodes them onto the wire. This mirrors the probe → datastore
// → strategy split and keeps the agent vendor-neutral — Toise is one
// consumer of the standard OTel entity events, not a coupling.
//
// Wire contract (frozen with the Toise team, see
// docs/developer-guide/engineering/ENTITY-DETECTION.md):
//   - nodes  → standard OTel entity events (entity.state / entity.delete)
//   - edges  → embedded in the source entity's state via entity.relationships
//     (each descriptor names the target only; the source is the emitting
//     entity). A relation the source stops listing is retired by absence —
//     there is no separate edge state/delete on the wire.
//   - identity is exact and immutable; attribute values are flat scalars.
package entity

import "time"

// Kind is the kind of event an Event carries — an entity state or an entity
// delete. Relations are not their own events: they ride embedded on the source
// entity's state (see Entity.Relationships).
type Kind uint8

const (
	EntityState Kind = iota
	EntityDelete
)

// Delete reasons — why THIS PRODUCER decided to retire an entity. A distinct
// axis from Toise's delete_source, which answers who decided: the consumer
// writes that one and already holds it. Restating it here would give the same
// fact two spellings that drift the moment Toise gains a source we do not
// model (a retention purge, an operator removal).
//
// The split that matters is between "the resource ended" and "the observation
// ended". Everything above ReasonUnmonitored asserts something about the
// resource; ReasonUnmonitored asserts nothing — the resource may well still be
// running, we simply stopped seeing it. A db entity that vanishes because
// someone edited a probe list must never read as "the database is gone": that
// reading is what causes an incident. It is the producer-side mirror of
// liveness_expiry — there the consumer says it stopped hearing, here we say we
// stopped looking.
//
// The enum is open on the wire; these are the core agreed with Toise. They
// live here rather than in the SDK's wire package because that package pins
// the KEY (wire.AttrEntityDeleteReason) and, as of pkg/emit v0.9.0, no value
// constants. Move them when it does.
const (
	// ReasonTerminated: the source reported successfully and no longer lists
	// the entity. An empty observation with ok=true is the legitimate way for a
	// source to say everything it watched is gone.
	ReasonTerminated = "terminated"
	// ReasonParentRemoved: the entity lost its anchoring relation, so it is no
	// longer reachable in the graph. Deliberately not spelled "cascade" — that
	// word belongs to the delete_source axis and means the consumer retired an
	// edge whose far end died. Reusing it would recreate one level down the
	// ambiguity the two axes exist to remove.
	ReasonParentRemoved = "parent_removed"
	// ReasonUnmonitored: WE stopped observing because the source was
	// unregistered — its probe stopped, or was removed from the configuration.
	// Says nothing about the resource. A source that merely went silent (a
	// target that stopped answering) is no longer a delete at all: the agent
	// forgets those entities and the consumer expires them at the announced
	// interval (see reasonForget).
	ReasonUnmonitored = "unmonitored"
	// ReasonRekeyed: the resource did not change, only the producer's
	// identity for it. A third family next to the resource's lifecycle and
	// the end of observation: nothing happened in the world.
	ReasonRekeyed = "rekeyed"
	// ReasonExcludedByConfig: the resource did not change; the producer's
	// configuration stops REPORTING something it still observes (a filter
	// whose default leaves it out). Unlike ReasonUnmonitored, where the
	// configuration removes the OBSERVER. A transition marker: it is given
	// only for what this process published before excluding it; after a
	// restart with the exclusion in place the earlier entities expire, and
	// the producer's own counters (e.g. senhub.routes.filtered) say what is
	// left out.
	ReasonExcludedByConfig = "excluded_by_config"
	// ReasonAgedOut: a cache the source reads forgot the entry (an ARP or
	// NDP neighbour aged out, a bridge forgot a MAC). Nobody saw the thing
	// leave; it simply went quiet long enough to be dropped. Not "evicted":
	// Toise's contract already gives that word to a workload its scheduler
	// removed, a resource that really ended, the opposite reading.
	ReasonAgedOut = "aged_out"
)

// reasonForget is a value internal to the detector and the tracker, never
// published. It marks an entity whose asserting source went silent (the
// snmp_poll case of a device that stopped answering, or a source failing
// beyond lastGoodTTL): the agent stops re-asserting the entity and emits no
// delete; the consumer expires it at the announced interval (the silent
// producer cause). The tracker forgets the entity silently so a later return
// is published in full.
const reasonForget = "forget"

// Entity is a node: a thing in the infrastructure the agent reports on.
//
// ID is the identifying attribute set — it MUST be exact and immutable for
// the lifetime of the entity (a mutable value such as a pid or a leased IP
// belongs in Attributes, never in ID). Attributes are descriptive and may
// change between states. Both maps carry flat scalar values only
// (string / int64 / float64 / bool); the encoder rejects anything else.
//
// Relationships are the entity's outgoing edges, embedded in its state event
// (entity.relationships on the wire). The set is full each state — a relation
// dropped from one heartbeat to the next is retired by absence, so there is no
// separate edge delete. The detector folds the relations a Source reports onto
// their source entity here; producers themselves return flat Relations.
//
// Scope carries the provenance of the entity — the discovery METHOD that
// produced it (LLDP vs routing vs IF-MIB vs the host routing table vs the host
// listener inventory). Per the frozen contract (#87) provenance rides the OTel
// instrumentation scope, not an edge attribute, so the sink emits one ScopeLogs
// per method per batch (#253). The detector preserves Scope through the
// relationship fold and the delete (so a delete rides the same scope as its
// state); an empty Scope falls back to the generic entities scope. Values are
// the Scope* constants below, frozen with Toise.
type Entity struct {
	Type          string
	ID            map[string]any
	Attributes    map[string]any
	Relationships []Relationship
	Scope         string
	// ObservedAt is the producer-side observation time for this entity.
	// Zero means "observed now" — the detector/tracker stamps the current
	// tick. A source that re-uses a previous observation sets it to the
	// time of that original observation, so a replayed fact keeps its
	// original event_time. It is deliberately outside entity identity and
	// change hashing.
	ObservedAt time.Time
	// Cadence is the interval at which the asserting source actually
	// re-reads the fact. Zero means unknown or "this tick". It is also
	// deliberately outside identity and change hashing; it widens the
	// announced Event.Interval, but a cadence change is not an entity
	// content change.
	Cadence time.Duration
	// RetireByExpiry marks an entity read from a cache (an ARP or bridge
	// table) whose absence proves nothing: the tracker never emits a delete
	// for it, and the consumer retires it when the announced interval runs
	// out. Outside identity and change hashing.
	RetireByExpiry bool
	// ConfirmEvery, when set, spaces the re-emission of an unchanged state:
	// the tracker re-publishes it on a grid slot only once this long has
	// passed since it last published it. A change is still published at
	// once. Outside identity and change hashing.
	ConfirmEvery time.Duration
}

// NeighborLiveness is the interval announced on a neighbour read from a
// cache. A cache forgets an idle entry within minutes, so the neighbour is
// not re-asserted while idle; the consumer keeps it this long before
// expiring it.
const NeighborLiveness = 24 * time.Hour

// Scope* are the frozen instrumentation-scope names that carry an entity's
// discovery provenance on the wire (#253, contract #87). Each names the METHOD
// a fact was discovered by, not the probe: snmp_poll alone produces three
// (LLDP adjacency, the routing table, the IF-MIB inventory). A sink maps each
// to one OTel instrumentation scope (provider.Logger(name)), so a backend can
// attribute a fact to its method. Names are aligned with the Toise team; an
// entity that leaves Scope empty rides the generic entities scope.
const (
	ScopeSNMPLLDP     = "senhub-agent/snmp-lldp"     // reserved: LLDP neighbours are no longer built as devices
	ScopeSNMPRoute    = "senhub-agent/snmp-route"    // device routing table (network.route)
	ScopeSNMPIFMIB    = "senhub-agent/snmp-ifmib"    // device + IF-MIB ports/addresses
	ScopeSNMPFDB      = "senhub-agent/snmp-fdb"      // MACs a device learned in its bridge forwarding table (network.neighbor)
	ScopeSNMPARP      = "senhub-agent/snmp-arp"      // MACs known to a device only from its ARP table (network.neighbor)
	ScopeHostRoute    = "senhub-agent/host-route"    // host kernel routing table
	ScopeHostARP      = "senhub-agent/host-arp"      // host ARP/NDP neighbour inventory
	ScopeHostSvc      = "senhub-agent/host-svc"      // host listening-service inventory
	ScopeHostIface    = "senhub-agent/host-iface"    // host interface/address inventory
	ScopeHostDep      = "senhub-agent/host-dep"      // host outbound dependency flows
	ScopeHostSoftware = "senhub-agent/host-software" // host installed-software inventory
)

// Relationship is one embedded outgoing edge: its type plus the exact identity
// of the target entity. The source is implicit — the Entity that carries it.
// The embedded descriptor is bare (no edge attributes): a fact that must
// survive belongs on an entity, never on the edge.
type Relationship struct {
	Type       string         // relationship.type (runs_on, monitors, …)
	TargetType string         // target entity.type
	TargetID   map[string]any // target entity.id (exact identity)
	// Attributes are the edge's own scalar properties. Most edges have none:
	// runs_on and monitors are structural, and their meaning is entirely in
	// the pair they connect.
	//
	// same_as is the exception and the reason this exists. The consumer treats
	// an alias edge WITHOUT a valid confidence as inert — it collapses nothing
	// (ADR 0020) — so basis and confidence are not decoration, they are what
	// makes the edge do anything at all. Dropping them, which is what happened
	// before this field, produced an edge that travelled the whole wire and
	// then did nothing on arrival.
	Attributes map[string]any
}

// Relation is a directed edge a Source reports, resolved by the exact identity
// of each endpoint. The producer emits the source-endpoint entity in the same
// observation; the detector folds the relation onto that entity as an embedded
// Relationship before it reaches the wire. From* names the source endpoint,
// To* the target.
type Relation struct {
	Type       string
	FromType   string
	FromID     map[string]any
	ToType     string
	ToID       map[string]any
	Attributes map[string]any
}

// Event is one entity-state or entity-delete observation. Entity is always
// set. Time is the producer-side event_time. Interval, when non-zero, is the
// heartbeat period a consumer may use as a liveness backstop
// (Timestamp+Interval) on top of explicit deletes.
type Event struct {
	Kind     Kind
	Entity   *Entity
	Time     time.Time
	Interval time.Duration
	// DeleteReason is why this producer retired the entity (a Reason*
	// constant). Only meaningful on EntityDelete; empty elsewhere.
	DeleteReason string
}
