package agentstate

import (
	"sync"
	"sync/atomic"
	"time"
)

// OTLP push counters live here (not in the otlp strategy package) so
// the Prometheus exposition bridge can read them without creating an
// import cycle between the http strategy and the otlp strategy.
//
// All counters are monotonic uint64s incremented via atomic ops on
// the hot path (every push tick / every log record emitted). Reads
// are non-blocking via Load — safe from any goroutine.

var (
	otlpMetricsPushed         atomic.Uint64
	otlpLogsPushed            atomic.Uint64
	otlpSpansRelayed          atomic.Uint64 // received spans forwarded verbatim by the trace relay
	otlpLogsRelayed           atomic.Uint64 // ingested log records forwarded verbatim by the log relay
	otlpMetricsRelayed        atomic.Uint64 // ingested metric points forwarded verbatim by the metric relay
	otlpExportErrors          atomic.Uint64
	otlpStoreSize             atomic.Int64 // last reported gauge
	otlpLastExportDurationNs  atomic.Int64 // duration of the last successful export
	otlpExportDurationCountNs atomic.Uint64
	otlpExportDurationCalls   atomic.Uint64

	otlpCheckpointSize          atomic.Int64 // bytes of the last saved file
	otlpCheckpointLastSaveNanos atomic.Int64 // unix-nanos of the most recent successful save (0 = never)
	otlpCheckpointRestoredCount atomic.Int64 // entries restored at boot (0 = no restore happened)
	otlpCheckpointRestoredAtNs  atomic.Int64 // unix-nanos of the boot restore (0 = none)

	otlpSubBatchCount atomic.Int32 // number of sub-batches produced by the last push (1 if single-batch path)

	otlpLogsQueued       atomic.Uint64 // log records written to the on-disk dead-letter queue (cumulative)
	otlpLogsReplayed     atomic.Uint64 // log records re-emitted from the queue (cumulative)
	otlpLogsQueueRecords atomic.Int64  // log records currently on disk (gauge)
	otlpLogsQueueBytes   atomic.Int64  // bytes currently held by the queue (gauge)

	otlpEndpointSwitches    atomic.Uint64 // endpoint failover switches (cumulative)
	otlpActiveEndpointIndex atomic.Int64  // index of the OTLP endpoint currently in use (0 = primary)
)

// otlpCheckpointErrors is a per-stage counter (read/parse/encode/etc.)
// so operators can pinpoint which step of the save/load cycle is
// failing without parsing logs. Stages are stable enums set by the
// checkpoint package.
var otlpCheckpointErrors = struct {
	mu sync.RWMutex
	m  map[string]uint64
}{m: map[string]uint64{}}

// otlpDropped is a string-keyed counter (one per drop reason). The
// hot path (upsert at cap) acquires the mutex only on drop, so the
// happy path remains lock-free. Reasons are stable enums set by the
// strategy; keep the set small so dashboards can pivot on them.
var otlpDropped = struct {
	mu sync.RWMutex
	m  map[string]uint64
}{m: map[string]uint64{}}

// otlpExportErrorsBySignal breaks the export-error total down by signal
// ("metrics", "logs", "traces"), because a failing logs pipeline is
// invisible in a total dominated by healthy metric pushes — the exact
// blind spot of #820, where rejected log batches never moved any
// counter (#821). Same locking trade-off as otlpDropped: errors are
// rare, the mutex only costs on failure.
var otlpExportErrorsBySignal = struct {
	mu sync.RWMutex
	m  map[string]uint64
}{m: map[string]uint64{}}

// IncrementOTLPMetricsPushed records `n` metric records successfully
// exported in one batch. Called by the OTLP strategy after the
// exporter returns nil.
func IncrementOTLPMetricsPushed(n int) {
	if n <= 0 {
		return
	}
	otlpMetricsPushed.Add(uint64(n))
}

// IncrementOTLPLogsPushed records one log record emitted by the SDK
// Logger. Called from the OTLP logs pipeline emit path. The SDK
// itself batches downstream — we count records, not batches, to
// match what the OTLP receiver eventually sees.
func IncrementOTLPLogsPushed() {
	otlpLogsPushed.Add(1)
}

// IncrementOTLPSpansRelayed records `n` received spans forwarded by the
// trace relay after the collector accepted the batch. Spans are the
// only signal with no success counter otherwise: the relay forwards
// raw proto outside the SDK exporters, so neither the metrics nor the
// logs counter covers it. Without this, an operator sees the receiver's
// ingest count rise with no way to tell a relayed span from one the
// relay never flushed.
func IncrementOTLPSpansRelayed(n int) {
	if n <= 0 {
		return
	}
	otlpSpansRelayed.Add(uint64(n))
}

// IncrementOTLPLogsRelayed records `n` ingested log records forwarded
// verbatim after the collector accepted the batch. Distinct from
// IncrementOTLPLogsPushed, which counts records the AGENT produced and
// emitted through the SDK pipeline: the two paths carry different
// Resources by design, so collapsing them would hide which identity a
// record left with.
func IncrementOTLPLogsRelayed(n int) {
	if n <= 0 {
		return
	}
	otlpLogsRelayed.Add(uint64(n))
}

// IncrementOTLPMetricsRelayed records `n` ingested metric points forwarded
// verbatim after the collector accepted the batch. Distinct from
// IncrementOTLPMetricsPushed, which counts points the agent re-encoded from
// its own store under the agent's Resource: an ingested point takes the
// relay instead, so one counter could not tell the two identities apart.
func IncrementOTLPMetricsRelayed(n int) {
	if n <= 0 {
		return
	}
	otlpMetricsRelayed.Add(uint64(n))
}

// OTLPSignals and OTLPDropReasons are the label values the export-error
// and drop counters can take. They are emitted from start at 0: a
// counter that appears only after its first increment leaves a dashboard
// empty on a healthy agent, and an empty panel reads as "no error" (#972).
var (
	OTLPSignals     = []string{"metrics", "logs", "traces"}
	OTLPDropReasons = []string{"store_cap", "probe_cardinality", "memory_soft_limit", "memory_hard_limit", "staleness", "logs_queue_full", "dropped_by_age", "metrics_queue_full", "metrics_dropped_by_age", "traces_queue_full", "traces_dropped_by_age", "queue_write_failed", "receiver_rejected", "record_too_large", "replay_timeout"}
)

// IncrementOTLPExportErrors records one failed export (after retry
// exhaustion) for one signal ("metrics", "logs", "traces"). The total
// stays for "any export failure" alerting; the per-signal breakdown is
// what localises a failing pipeline (#821).
func IncrementOTLPExportErrors(signal string) {
	if signal == "" {
		signal = "unknown"
	}
	otlpExportErrors.Add(1)
	otlpExportErrorsBySignal.mu.Lock()
	otlpExportErrorsBySignal.m[signal]++
	otlpExportErrorsBySignal.mu.Unlock()
}

// ResetOTLPExportErrorsBySignalForTest clears the per-signal counters so
// tests in other packages can assert on a known baseline. The total is
// left alone: it is a plain atomic other tests may legitimately read.
func ResetOTLPExportErrorsBySignalForTest() {
	otlpExportErrorsBySignal.mu.Lock()
	otlpExportErrorsBySignal.m = map[string]uint64{}
	otlpExportErrorsBySignal.mu.Unlock()
}

// GetOTLPExportErrorsBySignal returns a snapshot copy of the
// per-signal export-error counters, every known signal present from 0.
// Safe for the caller to mutate.
func GetOTLPExportErrorsBySignal() map[string]uint64 {
	otlpExportErrorsBySignal.mu.RLock()
	defer otlpExportErrorsBySignal.mu.RUnlock()
	out := make(map[string]uint64, len(otlpExportErrorsBySignal.m)+len(OTLPSignals))
	for _, k := range OTLPSignals {
		out[k] = 0
	}
	for k, v := range otlpExportErrorsBySignal.m {
		out[k] = v
	}
	return out
}

// otlpThrottled counts the exports a backend answered with a throttle
// hint (HTTP 429/503 with Retry-After, gRPC RetryInfo), by signal. A
// throttled backend is up and asking for less: its batches wait on disk and
// the retry clock honours the hint, so it is not an export error and is
// counted apart from them.
var otlpThrottled = struct {
	mu sync.RWMutex
	m  map[string]uint64
}{m: map[string]uint64{}}

// IncrementOTLPThrottled records one export the backend asked the agent to
// slow down on, for one signal ("metrics", "logs", "traces").
func IncrementOTLPThrottled(signal string) {
	if signal == "" {
		signal = "unknown"
	}
	otlpThrottled.mu.Lock()
	otlpThrottled.m[signal]++
	otlpThrottled.mu.Unlock()
}

// GetOTLPThrottledBySignal returns a snapshot copy of the throttle
// counters, every known signal present from 0.
func GetOTLPThrottledBySignal() map[string]uint64 {
	otlpThrottled.mu.RLock()
	defer otlpThrottled.mu.RUnlock()
	out := make(map[string]uint64, len(otlpThrottled.m)+len(OTLPSignals))
	for _, k := range OTLPSignals {
		out[k] = 0
	}
	for k, v := range otlpThrottled.m {
		out[k] = v
	}
	return out
}

// GetOTLPMetricsPushedTotal / GetOTLPLogsPushedTotal /
// GetOTLPSpansRelayedTotal / GetOTLPExportErrorsTotal are scrape-time
// accessors. Read once per scrape by the Prometheus bridge.
func GetOTLPMetricsPushedTotal() uint64  { return otlpMetricsPushed.Load() }
func GetOTLPLogsPushedTotal() uint64     { return otlpLogsPushed.Load() }
func GetOTLPSpansRelayedTotal() uint64   { return otlpSpansRelayed.Load() }
func GetOTLPLogsRelayedTotal() uint64    { return otlpLogsRelayed.Load() }
func GetOTLPMetricsRelayedTotal() uint64 { return otlpMetricsRelayed.Load() }
func GetOTLPExportErrorsTotal() uint64   { return otlpExportErrors.Load() }

// IncrementOTLPDropped records one OTLP datapoint dropped before the
// export call, labelled by reason ("store_cap" today; future reasons
// may include "queue_full", "memory_limit", "size_limit"). Reasons
// surface as the `reason` attribute on the
// `senhub.agent.otlp.dropped` counter — keep them stable and small.
func IncrementOTLPDropped(reason string) {
	AddOTLPDropped(reason, 1)
}

// AddOTLPDropped records n datapoints, records or spans dropped for one
// reason, under one lock: a queue evicting a file of tens of thousands of
// points counts them in one step.
func AddOTLPDropped(reason string, n int) {
	if n <= 0 {
		return
	}
	if reason == "" {
		reason = "unknown"
	}
	otlpDropped.mu.Lock()
	otlpDropped.m[reason] += uint64(n)
	otlpDropped.mu.Unlock()
}

// GetOTLPDroppedByReason returns a snapshot copy of the per-reason
// drop counters, every known reason present from 0. The map is safe to
// mutate by the caller.
func GetOTLPDroppedByReason() map[string]uint64 {
	otlpDropped.mu.RLock()
	defer otlpDropped.mu.RUnlock()
	out := make(map[string]uint64, len(otlpDropped.m)+len(OTLPDropReasons))
	for _, k := range OTLPDropReasons {
		out[k] = 0
	}
	for k, v := range otlpDropped.m {
		out[k] = v
	}
	return out
}

// IncrementOTLPLogsQueued records `n` log records written to the on-disk
// dead-letter queue after an export failure (durability for the logs
// signal when the backend is down — issue #217). Cumulative.
func IncrementOTLPLogsQueued(n int) {
	if n > 0 {
		otlpLogsQueued.Add(uint64(n))
	}
}

// IncrementOTLPLogsReplayed records `n` log records re-emitted from the
// dead-letter queue (at boot or on backend recovery).
func IncrementOTLPLogsReplayed(n int) {
	if n > 0 {
		otlpLogsReplayed.Add(uint64(n))
	}
}

// RecordOTLPLogsQueueSize publishes the current depth of the on-disk log
// dead-letter queue (records + bytes). Surfaces as the
// `senhub.agent.otlp.logs.queue` gauges.
func RecordOTLPLogsQueueSize(records int, bytes int64) {
	otlpLogsQueueRecords.Store(int64(records))
	otlpLogsQueueBytes.Store(bytes)
}

// OTLPQueuedSignals are the request queues besides the logs dead-letter
// queue: metrics, traces, and the relayed (third-party) logs, which are
// verbatim requests and cannot share the SDK-record format of that queue.
var OTLPQueuedSignals = []string{"metrics", "traces", "logs_relay"}

// otlpWireQueue is the depth and traffic of one signal's request queue.
type otlpWireQueue struct {
	queued   atomic.Uint64 // units written to the queue (cumulative)
	replayed atomic.Uint64 // units acknowledged after a replay (cumulative)
	records  atomic.Int64  // units currently on disk (gauge)
	bytes    atomic.Int64  // bytes currently held (gauge)
}

var otlpWireQueues = map[string]*otlpWireQueue{
	"metrics":    {},
	"traces":     {},
	"logs_relay": {},
}

// OTLPQueueStats is one signal's queue as the scrape sees it.
type OTLPQueueStats struct {
	Records, Bytes   int64
	Queued, Replayed uint64
}

func wireQueueFor(signal string) *otlpWireQueue { return otlpWireQueues[signal] }

// IncrementOTLPQueued records n units (data points for metrics, spans for
// traces) written to the signal's on-disk queue after a failed export.
func IncrementOTLPQueued(signal string, n int) {
	if q := wireQueueFor(signal); q != nil && n > 0 {
		q.queued.Add(uint64(n))
	}
}

// IncrementOTLPReplayed records n units acknowledged by the backend after
// being replayed from the signal's queue.
func IncrementOTLPReplayed(signal string, n int) {
	if q := wireQueueFor(signal); q != nil && n > 0 {
		q.replayed.Add(uint64(n))
	}
}

// RecordOTLPQueueSize publishes the current depth of a signal's queue.
func RecordOTLPQueueSize(signal string, records int, bytes int64) {
	if q := wireQueueFor(signal); q != nil {
		q.records.Store(int64(records))
		q.bytes.Store(bytes)
	}
}

// GetOTLPQueueStats returns one signal's queue depth and traffic.
func GetOTLPQueueStats(signal string) OTLPQueueStats {
	q := wireQueueFor(signal)
	if q == nil {
		return OTLPQueueStats{}
	}
	return OTLPQueueStats{Records: q.records.Load(), Bytes: q.bytes.Load(), Queued: q.queued.Load(), Replayed: q.replayed.Load()}
}

// GetOTLPLogsQueued* / GetOTLPLogsQueue* are scrape-time accessors.
func GetOTLPLogsQueuedTotal() uint64   { return otlpLogsQueued.Load() }
func GetOTLPLogsReplayedTotal() uint64 { return otlpLogsReplayed.Load() }
func GetOTLPLogsQueueRecords() int64   { return otlpLogsQueueRecords.Load() }
func GetOTLPLogsQueueBytes() int64     { return otlpLogsQueueBytes.Load() }

// IncrementOTLPEndpointSwitches records one failover switch (the active
// OTLP endpoint changed). RecordOTLPActiveEndpointIndex publishes which
// endpoint is currently serving (0 = primary, >0 = a fallback). Issue
// #217 resilience layer 2.
func IncrementOTLPEndpointSwitches()      { otlpEndpointSwitches.Add(1) }
func RecordOTLPActiveEndpointIndex(i int) { otlpActiveEndpointIndex.Store(int64(i)) }

// GetOTLPEndpointSwitchesTotal / GetOTLPActiveEndpointIndex are
// scrape-time accessors.
func GetOTLPEndpointSwitchesTotal() uint64 { return otlpEndpointSwitches.Load() }
func GetOTLPActiveEndpointIndex() int64    { return otlpActiveEndpointIndex.Load() }

// RecordOTLPStoreSize is called by the OTLP strategy after every
// snapshot to publish the current cardinality of the strategy-local
// metric store. Surfaces as the `senhub.agent.otlp.store_size` gauge.
func RecordOTLPStoreSize(n int) {
	otlpStoreSize.Store(int64(n))
}

// GetOTLPStoreSize returns the most recently reported store size.
func GetOTLPStoreSize() int64 { return otlpStoreSize.Load() }

// RecordOTLPExportDuration records the duration of one successful
// OTLP metric export. Maintains a simple running mean alongside the
// last-observed value so a single histogram-emit path can pick either.
// (We don't ship a real histogram yet — out of scope for Tier 1 — but
// the average + last is enough for operator alerts of the form
// "export is taking 30 s when it used to take 1 s".)
func RecordOTLPExportDuration(d time.Duration) {
	otlpLastExportDurationNs.Store(int64(d))
	otlpExportDurationCountNs.Add(uint64(d))
	otlpExportDurationCalls.Add(1)
}

// GetOTLPLastExportDuration returns the duration of the most recent
// successful export.
func GetOTLPLastExportDuration() time.Duration {
	return time.Duration(otlpLastExportDurationNs.Load())
}

// GetOTLPMeanExportDuration returns the all-time mean of successful
// export durations. Returns 0 before the first call.
func GetOTLPMeanExportDuration() time.Duration {
	calls := otlpExportDurationCalls.Load()
	if calls == 0 {
		return 0
	}
	total := otlpExportDurationCountNs.Load()
	return time.Duration(total / calls)
}

// IncrementOTLPCheckpointErrors records one failed checkpoint
// operation, attributed by stage ("read", "parse", "version_mismatch",
// "mkdir", "create_tmp", "encode", "fsync", "close", "rename").
// Operators alert on this rising — a stuck checkpoint means the
// agent has lost restart-resilience even though the in-memory store
// keeps working.
func IncrementOTLPCheckpointErrors(stage string) {
	if stage == "" {
		stage = "unknown"
	}
	otlpCheckpointErrors.mu.Lock()
	otlpCheckpointErrors.m[stage]++
	otlpCheckpointErrors.mu.Unlock()
}

// GetOTLPCheckpointErrorsByStage returns a snapshot map of error
// counts per stage. Safe to mutate.
func GetOTLPCheckpointErrorsByStage() map[string]uint64 {
	otlpCheckpointErrors.mu.RLock()
	defer otlpCheckpointErrors.mu.RUnlock()
	out := make(map[string]uint64, len(otlpCheckpointErrors.m))
	for k, v := range otlpCheckpointErrors.m {
		out[k] = v
	}
	return out
}

// RecordOTLPCheckpointSize updates the gauge tracking the size in
// bytes of the most recently saved checkpoint file. Surfaces as
// `senhub.agent.otlp.checkpoint.size_bytes`.
func RecordOTLPCheckpointSize(b int64) {
	if b < 0 {
		b = 0
	}
	otlpCheckpointSize.Store(b)
}

// GetOTLPCheckpointSize returns the last reported file size in bytes.
func GetOTLPCheckpointSize() int64 { return otlpCheckpointSize.Load() }

// RecordOTLPCheckpointLastSave updates the timestamp (unix-nanos) of
// the most recent successful save. Pass 0 to reset.
func RecordOTLPCheckpointLastSave(ns int64) { otlpCheckpointLastSaveNanos.Store(ns) }

// GetOTLPCheckpointLastSaveAge returns the time elapsed since the
// most recent successful save. Returns 0 when no save has occurred
// (e.g. checkpoint disabled).
func GetOTLPCheckpointLastSaveAge() time.Duration {
	ns := otlpCheckpointLastSaveNanos.Load()
	if ns == 0 {
		return 0
	}
	return time.Since(time.Unix(0, ns))
}

// RecordOTLPCheckpointRestored records the number of entries restored
// from a checkpoint at boot. Called once on Start when a checkpoint
// is found and successfully parsed.
func RecordOTLPCheckpointRestored(n int) {
	if n < 0 {
		n = 0
	}
	otlpCheckpointRestoredCount.Store(int64(n))
	otlpCheckpointRestoredAtNs.Store(time.Now().UnixNano())
}

// GetOTLPCheckpointRestoredCount returns the number of entries
// restored at the last agent boot. 0 means no restore happened
// (either no checkpoint file or a fresh start).
func GetOTLPCheckpointRestoredCount() int64 {
	return otlpCheckpointRestoredCount.Load()
}

// RecordOTLPSubBatchCount records the number of sub-batches the last
// push fanned out across. 1 means the single-batch path was taken
// (small cycle or max_concurrent_exports=1); >1 means the parallel
// per-probe split fired. Surfaces as
// `senhub.agent.otlp.parallel.sub_batches` so operators can see when
// the parallel path is active and how it scales with load.
func RecordOTLPSubBatchCount(n int) {
	if n < 1 {
		n = 1
	}
	otlpSubBatchCount.Store(int32(n))
}

// GetOTLPSubBatchCount returns the last reported sub-batch count.
func GetOTLPSubBatchCount() int32 { return otlpSubBatchCount.Load() }

// LogChannelFillRatio returns the highest fill ratio (0..1) across
// all currently-subscribed log channels. Used by the Prometheus
// bridge to expose senhub.agent.otlp.buffer.fill_ratio.
//
// Returns 0 when there are no subscribers — distinguishable from a
// non-zero "everything's full" state because no consumer means no
// production-time backpressure to worry about.
//
// Why max-across-subs rather than sum: the alert pattern is "is any
// consumer falling behind?" — one slow consumer doesn't average out
// with a fast one. Max captures the worst case.
func LogChannelFillRatio() float64 {
	logCh.mu.RLock()
	defer logCh.mu.RUnlock()
	var max float64
	for _, sub := range logCh.subs {
		c := cap(sub.ch)
		if c == 0 {
			continue
		}
		r := float64(len(sub.ch)) / float64(c)
		if r > max {
			max = r
		}
	}
	return max
}

// ResetOTLPCountersForTest is the exported gate for in-process tests
// living outside the agentstate package (e.g. the http strategy tests
// that hit /info/otlp). Keeps tests isolated from counter state
// leaked by prior runs in the same `go test` process. Production code
// must never call this — the name carries the warning.
func ResetOTLPCountersForTest() {
	resetOTLPCountersForTest()
}

// resetOTLPCountersForTest is the standard reset pattern used by
// other agentstate counters. Tests in the same package call it
// directly; cross-package callers go through ResetOTLPCountersForTest.
func resetOTLPCountersForTest() {
	otlpMetricsPushed.Store(0)
	otlpLogsPushed.Store(0)
	otlpExportErrors.Store(0)
	otlpStoreSize.Store(0)
	otlpLastExportDurationNs.Store(0)
	otlpExportDurationCountNs.Store(0)
	otlpExportDurationCalls.Store(0)
	otlpDropped.mu.Lock()
	otlpDropped.m = map[string]uint64{}
	otlpDropped.mu.Unlock()
	otlpCheckpointSize.Store(0)
	otlpCheckpointLastSaveNanos.Store(0)
	otlpCheckpointRestoredCount.Store(0)
	otlpCheckpointRestoredAtNs.Store(0)
	otlpCheckpointErrors.mu.Lock()
	otlpCheckpointErrors.m = map[string]uint64{}
	otlpCheckpointErrors.mu.Unlock()
	otlpSubBatchCount.Store(0)
}
