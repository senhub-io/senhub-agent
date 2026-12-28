package otlp

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

// metricStore is the OTLP strategy's last-writer-wins (LWW) cache for
// the most recent value of every (probe, metric, tag-set) series. Each
// AddDataPoints call upserts; the periodic push goroutine snapshots and
// ships the current contents.
//
// Why a strategy-local store rather than reading from the http
// strategy's MetricCache: the OTLP strategy must not depend on http
// being configured. Operators may want OTLP-only deployments. Each
// strategy receives its own copy of every datapoint via the data_store
// router, so each can keep whatever shape of state it needs.
//
// Memory bound: one entry per distinct series. Cardinality is governed
// by:
//   - Probe YAML mappings (the otelmapper package collapses tag values
//     via the `_unmatched` fallback for `expand` mismatches).
//   - `maxEntries` cap (operator-tunable via `otlp.max_store_size`):
//     once the store reaches this many series, new series are dropped
//     and `senhub_agent_otlp_dropped_total{reason="store_cap"}` is
//     incremented. Updates of existing series never drop. 0 means
//     unbounded (the historical behaviour).
type metricStore struct {
	mu          sync.RWMutex
	entries     map[string]storedMetric
	maxEntries  int            // global cap; 0 = unbounded
	probeBudget int            // per-probe cap; 0 = unbounded
	probeCounts map[string]int // probe_name → currently active series count
	memGuard    *memoryLimiter // optional; nil = no memory limiter
	// cadence is how often each probe collects, by probe_name. It bounds
	// how long a probe's last value is re-published as current.
	cadence map[string]time.Duration
	// grace is added to a probe's cadence before its value stops being
	// vouched for: the push interval, so a run that lands just after a
	// push is not stamped stale for one cycle.
	grace time.Duration
	// keepalive is the interval after which a still-vouched gauge value
	// may be re-emitted with the export time. 0 disables keepalive.
	keepalive time.Duration
}

// storedMetric is one LWW slot — the metadata we need to feed
// otelmapper.Resolve plus the wall-clock time of the most recent
// observation (becomes the OTLP `time_unix_nano`).
type storedMetric struct {
	probeName  string
	probeType  string
	metricName string
	value      float64
	unit       string
	tags       map[string]string
	histogram  *datapoint.HistogramValue
	observedAt time.Time
	// receivedAt is when the store took the point, on the agent's clock.
	// observedAt may come from the source (a backup job's end time) and
	// cannot tell one probe run from the next; the arrival time can.
	receivedAt time.Time
	// restored marks an entry read back from the checkpoint and not
	// observed since: its producer may be gone, so its value is never
	// presented as current until a datapoint replaces it.
	restored bool
	// lastEmittedAt is the point time of the last successfully exported
	// point for this series. It drives keepalive interval calculation.
	lastEmittedAt time.Time
	// pending marks an entry that has received a datapoint since its
	// last successful emission. Pending entries are exported once at
	// their observedAt, regardless of vouching state.
	pending bool
	// Carried through the LWW slot, then copied into the export candidate's
	// CacheMetric. Purely typed passthrough, never a series key.
	description string
}

// exportCandidate is one stored series selected for export by snapshot.
type exportCandidate struct {
	Metric     otelmapper.CacheMetric
	At         time.Time
	Keepalive  bool
	key        string
	receivedAt time.Time
}

func newMetricStore() *metricStore {
	return &metricStore{entries: make(map[string]storedMetric), probeCounts: map[string]int{}, cadence: map[string]time.Duration{}}
}

// newMetricStoreWithCap returns a store that drops new series past
// maxEntries (global cap). Pass 0 for unbounded.
func newMetricStoreWithCap(maxEntries int) *metricStore {
	return &metricStore{
		entries:     make(map[string]storedMetric),
		maxEntries:  maxEntries,
		probeCounts: map[string]int{},
		cadence:     map[string]time.Duration{},
	}
}

// withFreshnessGrace sets the slack added to a probe's cadence before
// its last value stops being vouched for. Returns the store for chaining.
func (s *metricStore) withFreshnessGrace(d time.Duration) *metricStore {
	s.grace = d
	return s
}

// withKeepalive sets the interval after which a still-vouched gauge
// value may be re-emitted with the export time. 0 disables keepalive.
// Returns the store for chaining.
func (s *metricStore) withKeepalive(d time.Duration) *metricStore {
	s.keepalive = d
	return s
}

// noteProbeCadence records how often the named probe collects. A probe
// with no recorded cadence, or a cadence of zero, has its values
// exported at their measurement time only.
func (s *metricStore) noteProbeCadence(probeName string, interval time.Duration) {
	if probeName == "" {
		return
	}
	s.mu.Lock()
	s.cadence[probeName] = interval
	s.mu.Unlock()
}

// vouched says whether the producing probe still stands behind the
// stored value at instant now: the entry was observed by this process,
// the probe's cadence is known, and less than one and a half cadences
// plus the grace have elapsed since the observation. A vouched value is
// the probe's current reading between two runs, which a keepalive may
// export again; an unvouched one is a measurement of the past (#812,
// #890). A restored entry is never vouched.
func (s *metricStore) vouched(e storedMetric, now time.Time) bool {
	if e.restored {
		return false
	}
	interval := s.cadence[e.probeName]
	if interval <= 0 {
		return false
	}
	return now.Sub(e.observedAt) <= interval+interval/2+s.grace
}

// withProbeBudget sets the per-probe cardinality budget on top of any
// existing global cap. 0 means no per-probe budget. Returns the store
// for chaining.
func (s *metricStore) withProbeBudget(maxPerProbe int) *metricStore {
	s.probeBudget = maxPerProbe
	return s
}

// withMemoryLimiter attaches a memory limiter to the store. The
// limiter's poll loop must be started separately via memoryLimiter.start.
// Returns the store for chaining.
func (s *metricStore) withMemoryLimiter(ml *memoryLimiter) *metricStore {
	s.memGuard = ml
	return s
}

// upsert records a datapoint, replacing any prior observation for the
// same (probe_name, probe_type, metric_name, tag-set) tuple. Datapoints
// without probe identity are skipped — they cannot be routed through
// otelmapper.Resolve which keys on probe_type to find the YAML.
//
// When the store has reached maxEntries, NEW series are dropped and
// `senhub_agent_otlp_dropped_total{reason="store_cap"}` is incremented.
// Existing series continue to update — preferring continuity of known
// series over admitting unbounded new cardinality, which is the
// expected operator preference when a probe goes rogue on a label.
func (s *metricStore) upsert(dp datapoint.DataPoint) {
	s.upsertAt(dp, time.Now())
}

func (s *metricStore) upsertAt(dp datapoint.DataPoint, receivedAt time.Time) {
	tagMap := flattenTags(dp.Tags)
	probeName := tagMap["probe_name"]
	probeType := tagMap["probe_type"]
	if probeName == "" || probeType == "" {
		return
	}

	key := storeKey(probeName, probeType, dp.Name, tagMap)

	when := dp.Timestamp
	if when.IsZero() {
		when = time.Now()
	}

	// Copy tags into a fresh map so later mutations to the source
	// can't reach inside our store. Cheap relative to the upsert path.
	tagsCopy := make(map[string]string, len(tagMap))
	for k, v := range tagMap {
		tagsCopy[k] = v
	}

	// Memory-pressure check FIRST — checked before the lock so it
	// doesn't contend with the read path under pressure. Lock-free
	// atomic load of the state flag set by the background poller.
	if s.memGuard != nil {
		switch s.memGuard.currentState() {
		case memoryHard:
			// Hard limit: drop everything to give the runtime a chance
			// to GC and recover. Drops are counted by reason so the
			// operator can see they are happening.
			agentstate.IncrementOTLPDropped("memory_hard_limit")
			return
		case memorySoft:
			// Soft limit: keep updating existing series, refuse new
			// series. This is consistent with the cardinality-cap
			// policy (preserve continuity of known series; cut off the
			// runaway-cardinality probe). The drop is recorded only if
			// we actually skip the upsert below.
			s.mu.RLock()
			_, exists := s.entries[key]
			s.mu.RUnlock()
			if !exists {
				agentstate.IncrementOTLPDropped("memory_soft_limit")
				return
			}
		}
	}

	s.mu.Lock()
	prev, exists := s.entries[key]
	if !exists {
		// Per-probe budget: each probe instance gets its own
		// cardinality cap. Protects a fleet from one rogue probe
		// stealing all of the global store slots from its peers.
		if s.probeBudget > 0 && s.probeCounts[probeName] >= s.probeBudget {
			s.mu.Unlock()
			agentstate.IncrementOTLPDropped("probe_cardinality")
			return
		}
		// Global cap: total store size across all probes.
		if s.maxEntries > 0 && len(s.entries) >= s.maxEntries {
			s.mu.Unlock()
			agentstate.IncrementOTLPDropped("store_cap")
			return
		}
		s.probeCounts[probeName]++
	}

	lastEmittedAt := time.Time{}
	if exists {
		lastEmittedAt = prev.lastEmittedAt
	}

	s.entries[key] = storedMetric{
		probeName:     probeName,
		probeType:     probeType,
		metricName:    dp.Name,
		value:         dp.Value,
		unit:          tagMap["unit"],
		tags:          tagsCopy,
		histogram:     dp.Histogram,
		observedAt:    when,
		receivedAt:    receivedAt,
		lastEmittedAt: lastEmittedAt,
		pending:       true,
		description:   dp.Description,
	}
	s.mu.Unlock()
}

// retireSuperseded drops, for each probe that just delivered a batch,
// the series its previous runs reported and this one did not. A probe
// whose target went down keeps running and reports only that the target
// is down; its other series were still inside the vouching window and
// went on being exported as current for minutes (#951). A run
// supersedes the one before it: a series received more than half a
// cadence before the batch belongs to an earlier run. Batches of one
// run arrive seconds apart and are never mistaken for two runs. A probe
// with no known cadence is left alone.
func (s *metricStore) retireSuperseded(probes map[string]bool, arrival time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	retired := 0
	for k, e := range s.entries {
		if !probes[e.probeName] {
			continue
		}
		interval := s.cadence[e.probeName]
		if interval <= 0 || arrival.Sub(e.receivedAt) <= interval/2 {
			continue
		}
		delete(s.entries, k)
		if s.probeCounts[e.probeName] > 0 {
			s.probeCounts[e.probeName]--
		}
		retired++
	}
	return retired
}

// probeSeriesCount returns the current number of distinct series held
// for the given probe_name. Used by tests and by self-metrics for
// per-probe cardinality visibility.
func (s *metricStore) probeSeriesCount(probeName string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.probeCounts[probeName]
}

// snapshotForCheckpoint returns the store contents as JSON-shaped
// entrySnapshot values, ready for the checkpointer to serialize, and
// a list of metric names that were skipped because they contained a
// non-finite float (NaN or ±Inf). The tag map is shared by reference —
// the caller must treat it as read-only.
func (s *metricStore) snapshotForCheckpoint() (entries []entrySnapshot, skipped []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries = make([]entrySnapshot, 0, len(s.entries))
	skipped = make([]string, 0)
	for _, e := range s.entries {
		if !finiteEntry(e.value, e.histogram) {
			skipped = append(skipped, e.metricName)
			continue
		}
		entries = append(entries, entrySnapshot{
			ProbeName:  e.probeName,
			ProbeType:  e.probeType,
			MetricName: e.metricName,
			Value:      e.value,
			Unit:       e.unit,
			Tags:       e.tags,
			Histogram:  e.histogram,
			ObservedAt: e.observedAt,
		})
	}
	return entries, skipped
}

// finiteEntry reports whether value and all floating-point fields of the
// optional histogram are finite (not NaN or ±Inf).
func finiteEntry(value float64, h *datapoint.HistogramValue) bool {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return false
	}
	if h != nil {
		if h.Sum != nil && (math.IsNaN(*h.Sum) || math.IsInf(*h.Sum, 0)) {
			return false
		}
		if h.Min != nil && (math.IsNaN(*h.Min) || math.IsInf(*h.Min, 0)) {
			return false
		}
		if h.Max != nil && (math.IsNaN(*h.Max) || math.IsInf(*h.Max, 0)) {
			return false
		}
		for _, b := range h.ExplicitBounds {
			if math.IsNaN(b) || math.IsInf(b, 0) {
				return false
			}
		}
	}
	return true
}

// restoreFromSnapshot replaces the store contents with the given
// entries. Used at agent boot when a persistent checkpoint is loaded.
// Bypasses the upsert hot-path checks (cardinality cap, probe budget,
// memory limiter) — restoring a snapshot is a privileged path that
// trusts whatever was last successfully persisted. Probe counts are
// rebuilt to match. Restored entries are marked pending so each restored
// series is emitted once at its observedAt before being silenced until a
// fresh datapoint replaces it.
func (s *metricStore) restoreFromSnapshot(entries []entrySnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]storedMetric, len(entries))
	s.probeCounts = map[string]int{}
	for _, e := range entries {
		if e.ProbeName == "" || e.ProbeType == "" {
			continue
		}
		key := storeKey(e.ProbeName, e.ProbeType, e.MetricName, e.Tags)
		s.entries[key] = storedMetric{
			probeName:  e.ProbeName,
			probeType:  e.ProbeType,
			metricName: e.MetricName,
			value:      e.Value,
			unit:       e.Unit,
			tags:       e.Tags,
			histogram:  e.Histogram,
			observedAt: e.ObservedAt,
			restored:   true,
			pending:    true,
		}
		s.probeCounts[e.ProbeName]++
	}
}

// snapshot returns the export candidates for one push cycle. A pending
// entry — one that received a datapoint since its last successful
// emission — is emitted once at its observedAt. A non-pending, vouched
// gauge entry whose last emitted point is older than the keepalive
// interval is emitted as a keepalive candidate with the export time;
// the caller drops the candidates its mapping does not resolve to a
// gauge, which the store cannot tell from a sum. A histogram is never
// a candidate. Everything else is omitted.
func (s *metricStore) snapshot(now time.Time) []exportCandidate {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cands := make([]exportCandidate, 0, len(s.entries))
	for key, e := range s.entries {
		switch {
		case e.pending:
			cands = append(cands, e.candidate(key, e.observedAt, false))
		case s.keepalive > 0 && e.histogram == nil && s.vouched(e, now) && now.Sub(e.lastEmittedAt) >= s.keepalive:
			cands = append(cands, e.candidate(key, now, true))
		}
	}
	return cands
}

func (e storedMetric) candidate(key string, at time.Time, keepalive bool) exportCandidate {
	return exportCandidate{
		Metric: otelmapper.CacheMetric{
			ProbeName:   e.probeName,
			ProbeType:   e.probeType,
			MetricName:  e.metricName,
			Value:       e.value,
			Unit:        e.unit,
			Tags:        e.tags,
			Histogram:   e.histogram,
			Description: e.description,
		},
		At:         at,
		Keepalive:  keepalive,
		key:        key,
		receivedAt: e.receivedAt,
	}
}

// markEmitted records the successful emission of candidates produced by
// snapshot. Keepalive candidates only update lastEmittedAt; new
// measurement candidates also clear pending, but only when the stored
// entry has not been replaced since the snapshot was taken.
func (s *metricStore) markEmitted(cands []exportCandidate) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, c := range cands {
		e, ok := s.entries[c.key]
		if !ok {
			continue
		}

		e.lastEmittedAt = c.At
		if !c.Keepalive && e.receivedAt.Equal(c.receivedAt) {
			e.pending = false
		}
		s.entries[c.key] = e
	}
}

// size reports the current number of stored series; used by tests and
// self-observability.
func (s *metricStore) size() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}

// flattenTags converts the datapoint's tag list into a map. Later tags
// with the same key overwrite earlier ones — same precedence as the
// existing http strategy's MetricCache. A private tag is routing for the
// legacy PRTG push (prtg_metric_id and its [name] template) and never
// becomes an attribute.
func flattenTags(tagList []tags.Tag) map[string]string {
	out := make(map[string]string, len(tagList))
	for _, t := range tagList {
		if t.Private {
			continue
		}
		out[t.Key] = t.Value
	}
	return out
}

// storeKey produces a stable, unique string for a (probe_name,
// probe_type, metric_name, tags) tuple. Built by sorting tag keys to
// make the key deterministic regardless of tag-list ordering.
func storeKey(probeName, probeType, metricName string, tagMap map[string]string) string {
	keys := make([]string, 0, len(tagMap))
	for k := range tagMap {
		// Skip the systematic identity tags — they're already in the
		// fixed prefix. Keeping them in the suffix would be redundant
		// and just bloats the key.
		if k == "probe_name" || k == "probe_type" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.Grow(len(probeName) + len(probeType) + len(metricName) + 32)
	b.WriteString(probeName)
	b.WriteByte('|')
	b.WriteString(probeType)
	b.WriteByte('|')
	b.WriteString(metricName)
	for _, k := range keys {
		b.WriteByte('|')
		b.WriteString(escapeStoreKeyPart(k))
		b.WriteByte('=')
		b.WriteString(escapeStoreKeyPart(tagMap[k]))
	}
	return b.String()
}

// escapeStoreKeyPart keeps storeKey injective under its `|`/`=` separators so
// two distinct externally-controlled tag sets cannot alias onto one series.
// The fast-path leaves separator-free values byte-identical, so ordinary keys
// (and their checkpoint continuity) are unchanged.
func escapeStoreKeyPart(s string) string {
	if !strings.ContainsAny(s, `\|=`) {
		return s
	}
	return strings.NewReplacer(`\`, `\\`, "|", `\|`, "=", `\=`).Replace(s)
}

// evictStale removes every entry whose last datapoint is older than ttl
// at instant now, returning how many were evicted. Without this, a
// series restored from the checkpoint after its producer disappeared
// (probe removed from config, license denied) re-exports forever with
// fresh timestamps — indistinguishable from live data downstream — and
// a large dead store burns CPU on every cycle (#308). ttl <= 0 disables
// eviction.
func (s *metricStore) evictStale(now time.Time, ttl time.Duration) int {
	if ttl <= 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	evicted := 0
	for key, e := range s.entries {
		if now.Sub(e.observedAt) <= ttl {
			continue
		}
		delete(s.entries, key)
		if s.probeCounts[e.probeName] > 0 {
			s.probeCounts[e.probeName]--
			if s.probeCounts[e.probeName] == 0 {
				delete(s.probeCounts, e.probeName)
			}
		}
		evicted++
	}
	return evicted
}

// forgetProbes drops every series and the cadence of the named probes,
// matched case-folded: the data store reports configured names in
// lower case while the series carry the name as the probe stamped it.
func (s *metricStore) forgetProbes(probeNames []string) {
	gone := make(map[string]bool, len(probeNames))
	for _, n := range probeNames {
		gone[strings.ToLower(n)] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, e := range s.entries {
		if gone[strings.ToLower(e.probeName)] {
			delete(s.entries, key)
		}
	}
	for name := range s.probeCounts {
		if gone[strings.ToLower(name)] {
			delete(s.probeCounts, name)
		}
	}
	for name := range s.cadence {
		if gone[strings.ToLower(name)] {
			delete(s.cadence, name)
		}
	}
}
