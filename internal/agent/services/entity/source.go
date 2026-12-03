package entity

import (
	"sync"
	"time"
)

// Observation is the set of entities and relations a Source currently sees.
// It carries identity + descriptive attributes. The detector stamps event_time
// and the liveness interval uniformly; a source that re-uses a previous read
// can set Entity.ObservedAt to that read's time, and zero means the detector's
// current tick. Returning a smaller set than last cycle is how a source signals
// that something it used to observe is gone (the tracker emits the delete).
type Observation struct {
	Entities  []Entity
	Relations []Relation
}

// Source observes a slice of the infrastructure graph — typically a probe
// reporting the systems it monitors (a db instance + the monitors edge, an
// SNMP-discovered device + its links). The detector calls Observe once per
// cycle and folds the result into the reconcile snapshot.
//
// Observe must return the COMPLETE current set the source sees (not a delta):
// the tracker diffs full snapshots. It is called from the detector goroutine
// and should not block.
//
// The boolean reports whether the observation is trustworthy this cycle.
// Returning ok=false means "my view failed transiently — keep my last good
// one": the detector then reuses the source's previous observation (bounded
// by a staleness TTL) instead of treating everything the source used to see
// as deleted. A transient SNMP timeout must not delete a whole device tree
// in the consumer (audit D3). An EMPTY observation with ok=true is the
// legitimate way to say "everything I watched is gone".
type Source interface {
	Observe() (Observation, bool)
}

// UnobservedSource is a Source that stops reporting part of what it watched
// because it can no longer look at it (a discovered device that no longer
// answers), not because it learned it is gone. Unobserved returns, once, the
// entities it dropped that way since the last call, so their removal reads as
// a silent producer: the agent stops re-asserting them without a delete, and
// the consumer expires them at the announced interval.
type UnobservedSource interface {
	Source
	Unobserved() []Entity
}

// DepartureSource is a Source that knows what an entity it stops listing
// means. A source reading a cache (ARP, NDP, a bridge table) never sees a
// neighbour leave: an absent entry was forgotten, and calling that a
// termination asserts an end nobody observed. DepartureReason returns the
// reason for e, or "" to keep the default.
type DepartureSource interface {
	Source
	DepartureReason(e Entity) string
}

// CadenceSource is a Source that reports the interval at which it actually
// re-reads what it observes. Some sources re-emit a cached view more often
// than they re-read the underlying facts; the announced interval must not
// claim a finer resolution than that read cadence.
type CadenceSource interface {
	Cadence() time.Duration
}

// sourceAs finds the optional interface T on src or on what it wraps.
func sourceAs[T any](src Source) (T, bool) {
	for src != nil {
		if t, ok := src.(T); ok {
			return t, true
		}
		u, ok := src.(interface{ Unwrap() Source })
		if !ok {
			break
		}
		src = u.Unwrap()
	}
	var zero T
	return zero, false
}

// registered pairs a Source with the registry id its detector-side caches
// key on. Ids are never reused, so a re-registered source starts clean.
type registered struct {
	id  uint64
	src Source
}

var (
	sourcesMu sync.RWMutex
	sources   []registered
	nextID    uint64
)

// RegisterSource adds a Source the detector will poll every cycle and
// returns the function that unregisters it. Probes register their entity
// source at startup and MUST call the returned function on shutdown —
// otherwise the source keeps heartbeating its cached topology forever
// (dead devices never expire in the consumer, reloads duplicate sources;
// audit D4). Process-global, mirroring the entity/log channels — there is
// one detector per agent. Nil-safe: a nil source returns a no-op.
func RegisterSource(s Source) (unregister func()) {
	if s == nil {
		return func() {}
	}
	sourcesMu.Lock()
	nextID++
	id := nextID
	sources = append(sources, registered{id: id, src: s})
	sourcesMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			sourcesMu.Lock()
			for i := range sources {
				if sources[i].id == id {
					sources = append(sources[:i], sources[i+1:]...)
					break
				}
			}
			sourcesMu.Unlock()
		})
	}
}

// RegisteredSourceCount reports how many entity sources are currently
// registered with the process-global detector registry. It exists so a
// cross-package reload test can assert there is exactly one strategy's worth
// of sources after a config-reload recreate — no overlap (the old instance
// left its sources behind) and no leak (#495).
func RegisteredSourceCount() int {
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	return len(sources)
}

// registeredSources returns a snapshot copy of the registered sources, safe
// to range over without holding the lock.
func registeredSources() []registered {
	sourcesMu.RLock()
	defer sourcesMu.RUnlock()
	cp := make([]registered, len(sources))
	copy(cp, sources)
	return cp
}

// WithScope stamps the given discovery-method scope (a Scope* constant) on
// every entity in the observation that does not already carry one, and returns
// the observation. A source that discovers everything by a single method calls
// this once at its Observe boundary; a source mixing methods (snmp_poll: LLDP /
// routing / IF-MIB) sets Entity.Scope per entity instead, and those keep their
// value. Provenance rides the entity, not the relation — edges are bare (#253,
// #87).
func (o Observation) WithScope(scope string) Observation {
	for i := range o.Entities {
		if o.Entities[i].Scope == "" {
			o.Entities[i].Scope = scope
		}
	}
	return o
}

// merge folds another observation into this one. The detector merges the
// foundation and every source into a single per-cycle observation so a
// relation can resolve its source endpoint against any entity seen this cycle,
// not only the ones from the same source.
func (o Observation) merge(other Observation) Observation {
	o.Entities = append(o.Entities, other.Entities...)
	o.Relations = append(o.Relations, other.Relations...)
	return o
}

// foldRelationships attaches each relation to its source entity (matched by
// the relation's From endpoint = an entity's type+identity) as an embedded
// Relationship, and returns the entities with their relationship sets filled.
// The embedded descriptor is bare: only the target type+id survive — an edge
// attribute that must persist belongs on an entity, not the wire (re-homing
// the currently-dropped host/SNMP edge attributes is tracked in #239).
//
// A relation whose source entity is absent from the set is returned as an
// orphan rather than silently dropped (every producer is expected to emit the
// source endpoint in the same cycle; an orphan is a producer bug worth
// surfacing).
func (o Observation) foldRelationships() (entities []Entity, orphans []Relation) {
	entities = make([]Entity, len(o.Entities))
	copy(entities, o.Entities)

	idx := make(map[string]int, len(entities))
	for i := range entities {
		entities[i].Relationships = nil
		idx[entityKey(entities[i].Type, entities[i].ID)] = i
	}
	seen := make(map[string]bool, len(o.Relations))
	for _, r := range o.Relations {
		i, ok := idx[entityKey(r.FromType, r.FromID)]
		if !ok {
			orphans = append(orphans, r)
			continue
		}
		// Two sources can state the same relation; one descriptor carries it.
		rk := entityKey(r.FromType, r.FromID) + "\x00" + r.Type + "\x00" + entityKey(r.ToType, r.ToID)
		if seen[rk] {
			continue
		}
		seen[rk] = true
		entities[i].Relationships = append(entities[i].Relationships, Relationship{
			Type:       r.Type,
			TargetType: r.ToType,
			TargetID:   r.ToID,
			Attributes: r.Attributes,
		})
	}
	return entities, orphans
}

// dropOrphanEntities enforces the graph invariant that every entity carries at
// least one relation: a node with neither an outgoing relationship of its own
// nor an incoming one (it is some other entity's relationship target) is
// unanchored and useless to a consumer, so it is removed before emission rather
// than published as a floating node.
//
// The host entity is the single exception: it is the infrastructure root, so it
// is legitimately standalone on a host-only agent and is otherwise referenced by
// its children (process/db/... runs_on host). Dropped entities are reported to
// onOrphan (when set) so the drop is observable, never silent.
func dropOrphanEntities(entities []Entity, onOrphan func([]Entity)) (kept, dropped []Entity) {
	referenced := make(map[string]bool, len(entities))
	for i := range entities {
		for _, rel := range entities[i].Relationships {
			referenced[entityKey(rel.TargetType, rel.TargetID)] = true
		}
	}
	kept = make([]Entity, 0, len(entities))
	for i := range entities {
		e := entities[i]
		if e.Type == "host" || len(e.Relationships) > 0 || referenced[entityKey(e.Type, e.ID)] {
			kept = append(kept, e)
			continue
		}
		dropped = append(dropped, e)
	}
	if len(dropped) > 0 && onOrphan != nil {
		onOrphan(dropped)
	}
	return kept, dropped
}

// ConsumerIntervalCeiling is the longest announced interval the consumer
// accepts (frozen on its side: it tells us before moving it). A cadence beyond it is still announced as it is: shortening it
// would make the consumer expire an entity that is fine, silently, while the
// real value gets refused and counted there as a producer defect. The
// detector reports it locally as well (OnCadenceBeyondCeiling).
const ConsumerIntervalCeiling = 7 * 24 * time.Hour

// stateEvents stamps entities into state events at instant ts with the given
// liveness interval, widened by each entity's actual source cadence.
func stateEvents(entities []Entity, ts time.Time, interval time.Duration) []Event {
	out := make([]Event, len(entities))
	for i := range entities {
		e := entities[i]
		eventTime := ts
		if !e.ObservedAt.IsZero() {
			eventTime = e.ObservedAt
		}
		announced := interval
		if e.Cadence > announced {
			announced = e.Cadence
		}
		out[i] = Event{Kind: EntityState, Entity: &e, Time: eventTime, Interval: announced}
	}
	return out
}

// resetSourcesForTest clears registered sources. Test-only.
func resetSourcesForTest() {
	sourcesMu.Lock()
	sources = nil
	sourcesMu.Unlock()
}

// ResetForTest clears the process-global entity state (registered sources and
// event-channel subscribers). Exported so cross-package reload tests can start
// from a clean registry; not for production use.
func ResetForTest() {
	resetSourcesForTest()
	resetEventChannelForTest()
}
