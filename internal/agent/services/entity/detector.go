package entity

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// reEmitTicks is how many ticks the Tracker suppresses an UNCHANGED state
// before re-publishing it (see NewTracker below, called with reEmitTicks×tick).
// The steady-state re-emission cadence is therefore reEmitTicks×tick — NOT one
// tick — and the liveness window must be sized against that effective cadence.
const reEmitTicks = 2

// livenessSlackOverReEmit sizes the Interval carried on each event as a multiple
// of the effective RE-EMISSION cadence (reEmitTicks×tick), so the consumer's
// expiry (last_seen + Interval) survives missed re-emissions.
//
// The earlier code multiplied the TICK by the slack factor, not the re-emission
// cadence. At 60s ticks the effective cadence is 120s, so the previous 5×tick
// gave a 300s window = only 2.5× the re-emit cadence: it survived ONE missed
// re-emission (next at ~240s) but not two (~360s > 300s), leaving zero
// tolerance for a second consecutive miss — and the whole entity stack of an
// intermittently-slow agent flapped (#454). Sizing against the effective
// cadence with a 3× slack absorbs two consecutive missed re-emissions before
// expiry. The topology consumer derives its expiry from this Interval with no
// hidden margin, so the value must carry the whole slack itself.
const livenessSlackOverReEmit = 3

// livenessSlackFactor is the resulting multiple of the TICK
// (reEmitTicks × livenessSlackOverReEmit): 6× at the 60s default → a 360s
// window, i.e. 3× the 120s re-emission cadence.
const livenessSlackFactor = reEmitTicks * livenessSlackOverReEmit

// reportInterval is the entity.report.interval the running detector
// announces, in nanoseconds; 0 before a detector starts.
var reportInterval atomic.Int64

// ReportInterval is the liveness interval announced on every entity: the
// consumer expires an entity not re-asserted within it, with no margin of
// its own. A producer holding an observation back must stay well inside it;
// 0 when no detector runs.
func ReportInterval() time.Duration {
	return time.Duration(reportInterval.Load())
}

// lastGoodTTL bounds how long the detector keeps serving a source's last
// good observation once Observe starts reporting failures (ok=false). A
// transient sweep failure must not delete a device tree in the consumer
// (audit D3); a source failing for longer than this is treated as truly
// silent — its entities are forgotten without a delete and the consumer
// expires them at the announced interval.
const lastGoodTTL = 15 * time.Minute

// At startup the agent's service.instance waits at most startupHoldTicks ticks
// for a source that has not answered yet: its relation set is the union of
// what every source claims, so a partial first report makes the consumer drop
// the late source's relations. Two ticks stay far below the announced
// liveness window (livenessSlackFactor ticks).
const startupHoldTicks = 2

// HostIdentityFunc resolves the current host identity. It may fail (e.g. the
// OS host info is briefly unavailable); the detector skips that cycle.
type HostIdentityFunc func() (HostIdentity, error)

// AgentIdentityFunc resolves the agent's own identity. It does not fail —
// the agent key and build version are known once configured.
type AgentIdentityFunc func() AgentIdentity

// Detector drives Lot 1 emission: on a fixed cadence it observes the host
// and the agent and publishes the foundation events (host + service.instance
// + runs_on). Re-emitting the same state each tick is the heartbeat — the
// consumer coalesces identical states (at-least-once is idempotent), and the
// carried Interval lets it expire the entity if heartbeats stop.
//
// Lot 1 has no disappearing entities (the host and the agent are always
// present while the agent runs), so no delete logic is needed yet; the full
// state/delete lifecycle tracker arrives with Lot 2 (probe targets that come
// and go).
type Detector struct {
	host           HostIdentityFunc
	agent          AgentIdentityFunc
	interval       time.Duration
	publish        func(Event)
	now            func() time.Time
	onOrphan       func([]Relation)
	onOrphanEntity func([]Entity)
	// onSlowCadence is told once per source and value about a cadence the
	// consumer will refuse.
	onSlowCadence func(cadence time.Duration)
	warnedCadence map[uint64]time.Duration
	onConflict    func(AttributeConflict)
	onMerge       func(Entity, int)
	// lastGood caches, per registered-source id, the most recent
	// observation reported with ok=true, so a transient failure serves
	// stale-but-real topology instead of an empty set (audit D3).
	lastGood map[uint64]cachedObservation
	// startedAt anchors the startup hold: the instant of the first
	// reconcile cycle.
	startedAt time.Time
	// hold tracks the monitors edges so a silently-expiring target keeps
	// its edge until the consumer expired the target itself (see
	// monitors_hold.go). Created at the first reconcile, where the restart
	// records are loaded.
	hold         *monitorsHold
	onHoldError  func(error)
	holdWarnOnce sync.Once
}

type cachedObservation struct {
	obs Observation
	at  time.Time
}

// NewDetector builds a Detector. interval is the heartbeat cadence and is
// also carried on each event as the liveness backstop hint. publish defaults
// to PublishEvent and now to time.Now when nil (overridable in tests).
func NewDetector(host HostIdentityFunc, agent AgentIdentityFunc, interval time.Duration) *Detector {
	return &Detector{host: host, agent: agent, interval: interval}
}

// OnOrphanRelations registers a hook called with any relations that could not
// be folded onto a source entity this cycle (the source endpoint was absent
// from the observation). Nil-safe; used by the wiring layer to surface the
// producer bug via its logger.
func (d *Detector) OnOrphanRelations(fn func([]Relation)) {
	d.onOrphan = fn
}

// OnAttributeConflict registers a hook called for every attribute two
// sources reported with different values for the same entity in one cycle
// (see mergeDuplicates). Nil-safe; the wiring layer surfaces it as a
// warning.
func (d *Detector) OnAttributeConflict(fn func(AttributeConflict)) {
	d.onConflict = fn
}

// OnDuplicateMerged registers a hook called for every entity reported by
// more than one copy in a cycle, with the number of copies. Nil-safe.
func (d *Detector) OnDuplicateMerged(fn func(Entity, int)) {
	d.onMerge = fn
}

// OnOrphanEntities registers a hook called with any entity dropped before
// emission for carrying no relation at all (the anti-orphan guard; host is never
// dropped). Nil-safe; used by the wiring layer to surface the producer bug via
// its logger.
func (d *Detector) OnOrphanEntities(fn func([]Entity)) {
	d.onOrphanEntity = fn
}

// OnCadenceBeyondCeiling registers a hook called when a source reads slower
// than the consumer's longest accepted interval. The cadence is still
// announced as it is; this only makes the misconfiguration visible here too.
// Nil-safe.
func (d *Detector) OnCadenceBeyondCeiling(fn func(cadence time.Duration)) {
	d.onSlowCadence = fn
}

// Run emits the foundation once immediately, then on every interval tick,
// until the context is cancelled. Blocks; run it in its own goroutine.
func (d *Detector) Run(ctx context.Context) {
	publish := d.publish
	if publish == nil {
		publish = PublishEvent
	}
	now := d.now
	if now == nil {
		now = time.Now
	}

	// One Tracker for the detector's lifetime: it remembers the last-seen
	// set so it can emit deletes when an item disappears between cycles.
	// Suppress unchanged heartbeats for reEmitTicks ticks — this defines the
	// effective re-emission cadence the liveness window is sized against
	// (see livenessSlackOverReEmit).
	reportInterval.Store(int64(d.interval * livenessSlackFactor))
	tracker := NewTracker(publish, reEmitTicks*d.interval)
	joined, stop := NotifyOnSubscribe()
	defer stop()
	d.reconcile(tracker, now())

	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Persist the monitors-hold records with the current lastOK
			// values, so a restart bounds the hold from this write instead
			// of from the last structural change the file saw.
			d.saveMonitorsHold()
			return
		case <-ticker.C:
			d.reconcile(tracker, now())
		case <-joined:
			// A consumer that starts after the first cycle (the OTLP
			// output starting beside detection, or restarted by a
			// configuration change) has seen nothing: send it everything.
			tracker.Forget()
			d.reconcile(tracker, now())
		}
	}
}

// withSourceCadence stamps the source's actual read cadence onto a copy of
// each entity it asserted, unless the entity already carries a longer one. The source may cache and reuse the observation
// slice, so the entities are never mutated in place.
func withSourceCadence(o Observation, src Source) Observation {
	cadence := time.Duration(0)
	if cs, ok := sourceAs[CadenceSource](src); ok {
		cadence = cs.Cadence()
	}
	if cadence <= 0 || len(o.Entities) == 0 {
		return o
	}
	entities := make([]Entity, len(o.Entities))
	copy(entities, o.Entities)
	for i := range entities {
		// The source cadence only raises an entity's: one that announces a
		// longer life of its own, a neighbour read from a cache, keeps it.
		if entities[i].Cadence < cadence {
			entities[i].Cadence = cadence
		}
	}
	o.Entities = entities
	return o
}

// reconcile observes the host + agent at instant ts and feeds the resulting
// snapshot to the tracker, which emits state (heartbeat) + any deletes. A
// failure to read host identity skips this cycle rather than emitting a host
// entity with an empty id.
func (d *Detector) reconcile(t *Tracker, ts time.Time) {
	h, err := d.host()
	if err != nil || h.ID == "" {
		return
	}
	a := d.agent()
	if a.InstanceID == "" {
		return
	}
	if d.startedAt.IsZero() {
		d.startedAt = ts
	}
	// Tick at d.interval; emit a slacked Interval (livenessSlackOverReEmit× the
	// effective re-emission cadence, = livenessSlackFactor× the tick) so a late
	// heartbeat does not expire a live entity on the consumer (#454).
	interval := d.interval * livenessSlackFactor

	// Foundation (host + service.instance + runs_on) plus everything the
	// registered sources observe this cycle (probe-monitored systems), merged
	// so a relation can resolve its source endpoint against any entity seen
	// this cycle.
	obs := DetectFoundation(h, a)
	if d.lastGood == nil {
		d.lastGood = map[uint64]cachedObservation{}
	}
	// reasons collects why an entity is about to disappear, for the cases the
	// detector can explain. The tracker sees only absence and would otherwise
	// call every one of them a termination — including the ones below where
	// nothing is known about the resource at all (#806). A silent producer's
	// entities carry the internal reasonForget: no delete is emitted for them,
	// the consumer expires them at the announced interval.
	reasons := map[string]string{}
	// fresh collects the monitors edges sources asserted with ok=true THIS
	// cycle: the hold's clock runs on fresh answers only, not on replays of
	// the lastGood cache.
	fresh := map[string]bool{}
	regs := registeredSources()
	live := make(map[uint64]bool, len(regs))
	var pending bool
	for _, r := range regs {
		live[r.id] = true
		o, ok := r.src.Observe()
		if !ok {
			if _, answered := d.lastGood[r.id]; !answered {
				pending = true
			}
		}
		if dep, isD := sourceAs[DepartureSource](r.src); isD {
			for _, e := range d.lastGood[r.id].obs.Entities {
				if reason := dep.DepartureReason(e); reason != "" {
					reasons[entityKey(e.Type, e.ID)] = reason
				}
			}
		}
		if u, isU := sourceAs[UnobservedSource](r.src); isU {
			// A source that can no longer read part of its view says those
			// entities are unobserved, not gone — the snmp_poll case of a
			// device that went silent after three sweeps. Mark them forget:
			// the agent stops re-asserting them and the consumer expires
			// them at the announced interval; no delete is emitted.
			markForget(reasons, u.Unobserved())
		}
		switch {
		case ok:
			d.lastGood[r.id] = cachedObservation{obs: o, at: ts}
			for _, rel := range o.Relations {
				if rel.Type == RelMonitors {
					fresh[edgeKey(rel)] = true
				}
			}
		default:
			if cached, has := d.lastGood[r.id]; has && ts.Sub(cached.at) < lastGoodTTL {
				// Transient failure: keep the consumer's view of this
				// slice of the graph until the TTL says it is real.
				o = cached.obs
				// A replayed fact keeps the time it was originally
				// observed. An entity that already carries an older
				// ObservedAt keeps that older time.
				// Stamped on a copy: the cached slice is shared with the
				// source, whose next good read must come back as fresh.
				replayed := make([]Entity, len(o.Entities))
				copy(replayed, o.Entities)
				for i := range replayed {
					if replayed[i].ObservedAt.IsZero() {
						replayed[i].ObservedAt = cached.at
					}
				}
				o.Entities = replayed
			} else {
				// Failing beyond the TTL (or never succeeded): the empty
				// set flows through and the entities vanish from this
				// cycle's snapshot — but silently. We stopped hearing from
				// this slice of the graph; the consumer expires it at the
				// announced interval (silent producer), no delete.
				markForget(reasons, cached.obs.Entities)
				o = Observation{}
			}
		}
		o = withSourceCadence(o, r.src)
		d.reportSlowCadence(r.id, r.src)
		obs = obs.merge(o)
	}
	// Drop caches of unregistered sources so a stopped probe's topology
	// expires instead of being served forever (audit D4). This is the one
	// case that still deletes: the source itself was unregistered — its
	// probe stopped or was removed from the configuration — so THIS PRODUCER
	// really stopped observing, and the entities retire as unmonitored.
	unreg := map[string]bool{}
	for id, cached := range d.lastGood {
		if !live[id] {
			markUnmonitored(reasons, cached.obs.Entities)
			for _, rel := range cached.obs.Relations {
				if rel.Type == RelMonitors {
					unreg[edgeKey(rel)] = true
				}
			}
			delete(d.lastGood, id)
		}
	}
	// Monitors-edge hold: a target gone silent keeps its monitors edge on the
	// agent's service.instance until the consumer has expired the target, so
	// the edge's removal is not read as the agent no longer monitoring it. Created
	// at the first cycle, where the previous process's records are loaded.
	if d.hold == nil {
		d.hold = newMonitorsHold(ts, d.interval, d.warnHold)
	}
	obs = d.hold.apply(obs, fresh, unreg, reasons, ts, d.interval)
	// The host's governance descends to what the sources placed here:
	// its location to everything local, its ownership to the types an
	// operator reasons about. Nothing remote inherits either.
	obs = inheritHostGovernance(obs, h.ID, h.Governance)
	// Fold each relation onto its source entity (embedded entity.relationships)
	// before the tracker, so the tracker reconciles entities only.
	obs = obs.mergeDuplicates(d.onConflict, d.onMerge)
	entities, orphans := obs.foldRelationships()
	if len(orphans) > 0 && d.onOrphan != nil {
		d.onOrphan(orphans)
	}
	// Invariant: never publish an unanchored node. Drop any entity with no
	// relation (host excepted) before it reaches the wire. One that was
	// published before and is dropped now lost its anchor, not its existence.
	kept, unanchored := dropOrphanEntities(entities, d.onOrphanEntity)
	for i := range unanchored {
		reasons[entityKey(unanchored[i].Type, unanchored[i].ID)] = ReasonParentRemoved
	}
	// A source that has never answered yet would leave its relations out of
	// the agent's service.instance, the entity every source attaches to, and
	// have the consumer retract them: hold that entity only. Every other
	// entity keeps its heartbeat, so a hold after an outage cannot push them
	// past their liveness window.
	if pending && ts.Sub(d.startedAt) < startupHoldTicks*d.interval {
		kept = withoutAgentInstance(kept, a.InstanceID)
	}
	t.Reconcile(stateEvents(kept, ts, interval), ts, reasons)
}

// markUnmonitored records that every entity a source used to report is about
// to vanish because the agent stopped observing it — the source was
// unregistered (its probe stopped, or was removed from the configuration) —
// and the delete must not read as the resource going away. An entity another
// source still reports this cycle is not deleted at all, so a stale mark for
// it is inert.
func markUnmonitored(reasons map[string]string, entities []Entity) {
	for i := range entities {
		reasons[entityKey(entities[i].Type, entities[i].ID)] = ReasonUnmonitored
	}
}

// markForget records that every entity a silent source used to report is
// about to vanish without a delete: the agent stops re-asserting it and the
// consumer expires it at the announced interval (silent-producer cause). The
// tracker sees reasonForget and forgets the key without publishing. An entity
// another source still reports this cycle is not absent at all, so a stale
// mark for it is inert.
func markForget(reasons map[string]string, entities []Entity) {
	for i := range entities {
		reasons[entityKey(entities[i].Type, entities[i].ID)] = reasonForget
	}
}

// reportSlowCadence tells the hook about a source reading slower than the
// consumer accepts, once per source and value.
func (d *Detector) reportSlowCadence(id uint64, src Source) {
	cs, ok := sourceAs[CadenceSource](src)
	if !ok || d.onSlowCadence == nil {
		return
	}
	c := cs.Cadence()
	if c <= ConsumerIntervalCeiling {
		return
	}
	if d.warnedCadence == nil {
		d.warnedCadence = map[uint64]time.Duration{}
	}
	if d.warnedCadence[id] == c {
		return
	}
	d.warnedCadence[id] = c
	d.onSlowCadence(c)
}

// withoutAgentInstance returns entities without the agent's own
// service.instance.
func withoutAgentInstance(entities []Entity, instanceID string) []Entity {
	out := make([]Entity, 0, len(entities))
	for _, e := range entities {
		if e.Type == TypeServiceInstance && e.ID["service.instance.id"] == instanceID {
			continue
		}
		out = append(out, e)
	}
	return out
}
