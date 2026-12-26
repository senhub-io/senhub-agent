package agentmetrics

import (
	"strconv"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/exporthook"
	"senhub-agent.go/internal/agent/services/license"
	"senhub-agent.go/internal/agent/services/logger"
)

// AgentMetricsSnapshot is a frozen-in-time view of the agent's own
// operational state. The bridge in package http populates this from the
// running strategy (cache stats, uptime, build info) and passes it to
// BuildAgentRecords, which converts each field into an otelmapper.OtelRecord ready
// for the serializer.
//
// Per IMPLEMENTATION-PLAN §9, agent self-metrics are ALWAYS emitted when
// the prometheus endpoint is enabled — they don't carry probe_* labels and
// are not subject to expose_host_metrics filtering (those control probe
// metrics, not agent metrics).
type AgentMetricsSnapshot struct {
	// StartTime is when the agent process started. Used to compute uptime.
	StartTime time.Time

	// Reader names the exposition path building these records
	// ("prometheus", "otlp"). Each reader has its own collect-lag window:
	// it sees the maximum since its own previous read.
	Reader string

	// CacheEntries is the total number of distinct time series in the
	// shared MetricCache (from MetricCache.GetCacheInfo().TotalMetrics).
	CacheEntries int

	// ProbesActive is the number of distinct probes that have emitted at
	// least one data point in the current cache window (from cache.ProbeCount).
	ProbesActive int

	// ProbesTotal is the number of probes the agent is currently running
	// (from the probes package's published active set).
	ProbesTotal int

	// ProbesHealthy is the number of running probes whose IsHealthy() is true.
	ProbesHealthy int

	// HTTPRequestsByEndpoint is a snapshot of (route template → request count).
	HTTPRequestsByEndpoint map[string]uint64

	// Build info — emitted as a gauge of value 1 with version+commit labels.
	BuildVersion string
	BuildCommit  string
	// OSInfo holds os.version, os.build_id and os.description. They change
	// on every OS update, so they ride on build_info, never on every series.
	OSInfo map[string]string
}

// BuildAgentRecords produces the otelmapper.OtelRecord set for the agent's own
// self-observability metrics. Always emitted regardless of probe state.
//
// Metric definitions (per IMPLEMENTATION-PLAN §9):
//   - senhub.agent.uptime_seconds (gauge, s)
//   - senhub.agent.cache.entries (gauge, {entry})
//   - senhub.agent.probes.active (gauge, {probe})
//   - senhub.agent.build.info (gauge, value=1, with version/commit labels)
//
// All metrics listed in IMPLEMENTATION-PLAN §9 are now wired (collect
// errors via agentstate.IncrementCollectErrors, http requests via the
// CountRequests middleware, probes.healthy via push-based
// agentstate.RecordProbeHealth from ProbePoller.collect).
//
// Probe scheduling self-metrics are also emitted from agentstate; the lag
// window is read and reset exactly once per exposition cycle.
// attrSenderService names the service that sent the records an OTLP
// receiver relayed, on the agent's own counters.
const attrSenderService = "senhub.otlp_receiver.sender.service.name"

func BuildAgentRecords(snap AgentMetricsSnapshot) []otelmapper.OtelRecord {
	uptime := time.Since(snap.StartTime).Seconds()

	delivered, dropped, queued, capacity := entity.EventStats()
	records := []otelmapper.OtelRecord{
		{
			Name:        "senhub.agent.uptime_seconds",
			Unit:        "s",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       uptime,
			Description: "SenHub agent uptime in seconds since process start.",
		},
		{
			Name:        "senhub.agent.cache.entries",
			Unit:        "{entry}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(snap.CacheEntries),
			Description: "Number of distinct time series held in the shared metric cache.",
		},
		{
			Name:        "senhub.agent.probes.active",
			Unit:        "{probe}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(snap.ProbesActive),
			Description: "Number of probes that have emitted at least one data point in the cache window.",
		},
		{
			Name:        "senhub.agent.probe.count",
			Unit:        "{probe}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(snap.ProbesTotal),
			Description: "Number of probes the agent is currently running (from configuration).",
		},
		{
			Name:       "senhub.agent.probes.healthy",
			Unit:       "{probe}",
			Type:       "gauge",
			Attributes: map[string]string{},
			Value:      float64(snap.ProbesHealthy),
			Description: "Number of running probes whose last collect cycle succeeded. " +
				"Probes that have not yet completed their first cycle (or whose " +
				"collection happens via a callback rather than a scheduler) are " +
				"NOT counted as healthy until they explicitly publish their state.",
		},
		{
			Name:        "senhub.agent.probes.target_down",
			Unit:        "{probe}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetProbeTargetDownCount()),
			Description: "Number of running probes whose last check found the target failing. Such a probe still counts in senhub.agent.probes.healthy: it runs, and what it watches does not answer.",
		},
		// Read directly from agentstate (like the OTLP counters below)
		// rather than through the snapshot, so every exposition bridge
		// picks it up without plumbing changes. Nonzero means a probe is
		// shipping datapoints with no transformer YAML — no unit
		// injection, no corrections.
		{
			Name:        "senhub.agent.transformer.fallback",
			Unit:        "{datapoint}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetTransformerFallbacksTotal()),
			Description: "Cumulative count of datapoints processed without a transformer YAML definition (legacy fallback: no unit injection, no unit corrections).",
		},
	}

	// Probe collection errors — one record per (probe, reason). Emitted
	// only once an error has occurred, same emitted-when-touched shape as
	// the other per-reason counters below (#646). Both labels are bounded:
	// `probe` is the probe TYPE (registry-bounded), `reason` a fixed enum
	// (collect / timeout / route). Sum across labels for the old total.
	for key, n := range agentstate.GetCollectErrorsByLabel() {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.collect.errors",
			Unit: "{error}",
			Type: "counter",
			Attributes: map[string]string{
				"probe":  key.Probe,
				"reason": key.Reason,
			},
			Value:       float64(n),
			Description: "Cumulative count of probe collection errors since agent start, by probe type and reason (collect, timeout, route).",
		})
	}

	// Probe scheduling self-metrics. The lag window is read-and-reset here
	// (as opposed to a getter) per reader, so each emission window captures
	// the max between two BuildAgentRecords calls of the same reader; keys
	// survive the reset so a probe that missed a window reports 0 instead
	// of disappearing.
	records = append(records, otelmapper.OtelRecord{
		Name:        "senhub.agent.collect.in_flight",
		Unit:        "{collection}",
		Type:        "gauge",
		Attributes:  map[string]string{},
		Value:       float64(agentstate.CollectionsInFlight()),
		Description: "Number of probe collections running at this instant.",
	})

	lagWindow := agentstate.TakeCollectLagWindow(snap.Reader)
	for probe, seconds := range lagWindow {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.collect.lag",
			Unit: "s",
			Type: "gauge",
			Attributes: map[string]string{
				"probe_name": probe.Name,
				"probe_type": probe.Type,
			},
			Value:       seconds,
			Description: "Maximum, over the window since the previous read of agent metrics by the same reader (Prometheus scrape or OTLP push), of the actual start of a probe collection minus its planned start, by probe instance. 0 when no collection started in the window.",
		})
	}

	for probe, n := range agentstate.GetCollectOverruns() {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.collect.overruns",
			Unit: "{collection}",
			Type: "counter",
			Attributes: map[string]string{
				"probe_name": probe.Name,
				"probe_type": probe.Type,
			},
			Value:       float64(n),
			Description: "Cumulative count of collections that ran past their interval, by probe instance, whether or not they reached their deadline. Such a collection is not cut at the interval and not run twice: the scheduler makes no further call of that probe until it returns.",
		})
	}

	for probe, seconds := range agentstate.GetFirstCollectionDelays() {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.probe.first_collection.delay",
			Unit: "s",
			Type: "gauge",
			Attributes: map[string]string{
				"probe_name": probe.Name,
				"probe_type": probe.Type,
			},
			Value:       seconds,
			Description: "Time from the process start to the end of the first collection of the probe, by probe instance. Recorded once per process and per probe instance, then emitted unchanged.",
		})
	}

	// Masked secrets — one record per (probe, rule), emitted only once a
	// rule has masked something. `probe` is the producing probe instance
	// and `rule` a preset rule or an operator-chosen rule name, both
	// bounded by the configuration.
	for _, c := range agentstate.LogRedactedCounts() {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.logs.redacted",
			Unit: "{occurrence}",
			Type: "counter",
			Attributes: map[string]string{
				"probe": c.Probe,
				"rule":  c.Rule,
			},
			Value:       float64(c.Count),
			Description: "Cumulative count of secret occurrences masked in log records before any output received them, by producing probe and masking rule.",
		})
	}

	// HTTP requests by endpoint — one otelmapper.OtelRecord per (route template) pair.
	// Endpoint label keeps cardinality bounded to the number of registered routes.
	for endpoint, count := range snap.HTTPRequestsByEndpoint {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.http.requests",
			Unit: "{request}",
			Type: "counter",
			Attributes: map[string]string{
				"endpoint": endpoint,
			},
			Value:       float64(count),
			Description: "Lifetime count of HTTP requests served per route template.",
		})
	}

	// OTLP push self-metrics — counters about the OTLP strategy's
	// own activity. Per IMPLEMENTATION-PLAN §7, exposed on the
	// Prometheus path only (not pushed via OTLP itself) to avoid
	// feedback loops where a failing OTLP export emits metrics that
	// also need to go through OTLP.
	//
	// Always emitted, even when the OTLP strategy is not configured:
	// counters at 0 communicate "no activity" clearly, and the
	// dashboards using these metrics handle the all-zero case
	// gracefully.
	records = append(records,
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.metrics.pushed",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPMetricsPushedTotal()),
			Description: "Cumulative count of metric records successfully pushed via OTLP/gRPC.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.pushed",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsPushedTotal()),
			Description: "Cumulative count of log records emitted via OTLP/gRPC.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.spans.relayed",
			Unit:        "{span}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPSpansRelayedTotal()),
			Description: "Cumulative count of received spans forwarded verbatim by the trace relay. Pairs with the receiver's ingested{signal=traces} counter: equal totals mean every ingested span left the agent.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.relayed",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsRelayedTotal()),
			Description: "Cumulative count of ingested log records forwarded verbatim, with the emitting application's Resource preserved. Distinct from logs.pushed, which counts records the agent itself produced.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.metrics.relayed",
			Unit:        "{point}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPMetricsRelayedTotal()),
			Description: "Cumulative count of ingested metric points forwarded verbatim, with the emitting application's Resource preserved. Distinct from metrics.pushed, which counts points re-encoded from the agent's own store.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.dropped_log_records",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetDroppedLogRecordsTotal()),
			Description: "Cumulative count of log records dropped due to subscriber backpressure on the agent log channel.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.self_logs.published",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(logger.SelfLogsPublished()),
			Description: "Cumulative count of the agent's own warnings and errors published on its log rail.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.self_logs.dropped",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(logger.SelfLogsDropped()),
			Description: "Cumulative count of the agent's own warnings and errors dropped by the self-log rate limit.",
		},
		// The entity-event hand-off is reported with the OpenTelemetry SDK
		// processor metrics: it is a log processor queue in all but name
		// (entity events travel as OTLP log records), and a standard
		// dashboard reads these names.
		otelmapper.OtelRecord{
			Name:        "senhub.agent.entity.attribute.conflicts",
			Unit:        "{conflict}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(entity.AttributeConflictsTotal()),
			Description: "Entity attributes two sources of this agent reported with different values in one cycle; each is a defect to fix, the kept value is chosen by scope order.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.entity.duplicates.merged",
			Unit:        "{entity}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(entity.DuplicatesMergedTotal()),
			Description: "Entity copies merged into another copy of the same entity because several sources of this agent reported it in one cycle.",
		},
		entityProcessed(delivered, ""),
		entityProcessed(dropped, "queue_full"),
		otelmapper.OtelRecord{
			Name:        "otel.sdk.processor.log.queue.size",
			Unit:        "{log_record}",
			Type:        "updowncounter",
			Attributes:  entityChannelComponent(),
			Value:       float64(queued),
			Description: "Entity events waiting in the hand-off to the OTLP exporter.",
		},
		otelmapper.OtelRecord{
			Name:        "otel.sdk.processor.log.queue.capacity",
			Unit:        "{log_record}",
			Type:        "updowncounter",
			Attributes:  entityChannelComponent(),
			Value:       float64(capacity),
			Description: "Entity events the hand-off to the OTLP exporter can hold (signals.entities.buffer_size).",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.dropped_span_batches",
			Unit:        "{batch}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetDroppedSpanBatchesTotal()),
			Description: "Cumulative count of received span batches dropped due to backpressure on the agent span channel (the trace relay could not keep up).",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.keepalive_points",
			Unit:        "{point}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPKeepalivePointsTotal()),
			Description: "Cumulative count of gauge points exported again at export time because their probe, which runs less often than keepalive_interval, still vouched for the value.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.buffer.fill_ratio",
			Unit:        "1",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       agentstate.LogChannelFillRatio(),
			Description: "Highest fill ratio (0..1) across all active log channel subscriptions at scrape time. Approaches 1 means the consumer is falling behind producers.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.store_size",
			Unit:        "{series}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPStoreSize()),
			Description: "Number of distinct series held in the OTLP strategy's last-writer-wins metric store at the last push.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.export.duration",
			Unit:        "s",
			Type:        "gauge",
			Attributes:  map[string]string{"window": "last"},
			Value:       agentstate.GetOTLPLastExportDuration().Seconds(),
			Description: "Wall-clock duration of the most recent successful OTLP metrics export.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.export.duration",
			Unit:        "s",
			Type:        "gauge",
			Attributes:  map[string]string{"window": "mean"},
			Value:       agentstate.GetOTLPMeanExportDuration().Seconds(),
			Description: "All-time mean of successful OTLP metrics export durations.",
		},
	)

	// Export-error counters — one OTel metric with a `signal` attribute
	// (metrics / logs / traces). The total is the sum over signals; the
	// breakdown exists because a failing logs pipeline was invisible in
	// a total dominated by healthy metric pushes (#821). Every signal is
	// emitted from start, at 0 until it fails: an absent series left the
	// dashboards of healthy agents empty (#972).
	for signal, n := range agentstate.GetOTLPExportErrorsBySignal() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.export.errors",
			Unit:        "{error}",
			Type:        "counter",
			Attributes:  map[string]string{"signal": signal},
			Value:       float64(n),
			Description: "Cumulative count of OTLP exports that failed after retries were exhausted, by signal.",
		})
	}

	// Throttle counter: the backend answered with a hint to slow down
	// (Retry-After, RetryInfo). Not an outage and not an export error: the
	// batch waits on disk and the retry clock honours the hint.
	for signal, n := range agentstate.GetOTLPThrottledBySignal() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.throttled",
			Unit:        "{response}",
			Type:        "counter",
			Attributes:  map[string]string{"signal": signal},
			Value:       float64(n),
			Description: "Cumulative OTLP exports the backend answered with a throttle hint (HTTP 429/503 Retry-After, gRPC RetryInfo), by signal. The agent kept the data on disk and waited; this is not counted as an export error.",
		})
	}

	// Configured-but-not-running strategies. A gauge at 1 while the
	// strategy fails to start, gone once it runs: the agent stays up and
	// its other outputs keep working, so without this the only trace of
	// a dead output is one ERR line at boot (#826). Both labels are
	// bounded (strategy names and a fixed reason enum).
	for name, f := range agentstate.GetStrategyFailures() {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.strategy.failed",
			// No unit: the Prometheus serializer reserves the "_ratio"
			// suffix for the OTel unit "1", and a boolean state named
			// strategy_failed_ratio reads as a proportion of something.
			Unit: "",
			Type: "gauge",
			Attributes: map[string]string{
				"strategy": name,
				"reason":   f.Reason,
			},
			Value:       1,
			Description: "Set to 1 while a configured strategy is not running, by strategy and reason (unknown_type, create, invalid_config, start). No series means every configured strategy started.",
		})
	}

	// Configuration watch. A gauge at 1 while the agent is running
	// without one, gone once it has it. The agent collects and exports
	// normally in that state, so nothing else would show it — and the
	// host most likely to be in it is a host whose logs you are no
	// longer reading (#850).
	if watch := agentstate.GetConfigWatchDisabled(); watch != nil {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.config.watch.disabled",
			Unit: "",
			Type: "gauge",
			Attributes: map[string]string{
				"reason": watch.Reason,
			},
			Value:       1,
			Description: "Set to 1 while the agent is not watching its configuration, by reason (watcher_unavailable, path_not_watched). A configuration change then needs an agent restart to apply. No series means the configuration is watched.",
		})
	}

	// Per-reason drop counters — emitted as a single OTel metric with
	// `reason` attribute. Operators alert on this rising. Every known
	// reason is emitted from start at 0 (agentstate.OTLPDropReasons).
	for reason, n := range agentstate.GetOTLPDroppedByReason() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.dropped",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{"reason": reason},
			Value:       float64(n),
			Description: "Cumulative count of OTLP records dropped before export, by reason (store_cap, queue_full, …).",
		})
	}

	// Self-update rejections — artifact verification refused an update
	// (signature, version or edition of the file). A nonzero value is a
	// mis-published release or an attempted supply-chain tamper (#266);
	// operators should alert on this rising.
	for reason, n := range agentstate.GetUpdateRejectedByReason() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.update.rejected",
			Unit:        "{attempt}",
			Type:        "counter",
			Attributes:  map[string]string{"reason": reason},
			Value:       float64(n),
			Description: "Cumulative count of self-update attempts refused by artifact verification, by reason.",
		})
	}

	// Update availability — 1 when the release server offers a version
	// newer than the running one. On Linux the daemon does not install
	// itself: this is what tells an operator a host is waiting on a
	// deploy. Absent until the first check completes (e.g. while
	// auto_update is disabled).
	if offered, newer, known := agentstate.GetUpdateAvailability(); known {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.update.available",
			Unit:        "{status}",
			Type:        "gauge",
			Attributes:  map[string]string{"version": offered},
			Value:       map[bool]float64{true: 1, false: 0}[newer],
			Description: "1 when the release server offers a version newer than the running one, 0 when the agent is up to date.",
		})
	}

	// License rejection state — a configured licence the validator refused,
	// labelled by reason (validation_failed, binding_mismatch,
	// expired_no_grace). 1 means the agent is silently degraded to free tier
	// despite a licence being configured; 0 after a licence validates. Always
	// emitted so dashboards can alert on `senhub.agent.license.invalid > 0`
	// instead of the rejection hiding in a single log line (#486). A host with
	// no licence configured never sets this, so the gauge stays absent there.
	for reason, n := range agentstate.GetLicenseInvalidByReason() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.license.invalid",
			Unit:        "{status}",
			Type:        "gauge",
			Attributes:  map[string]string{"reason": reason},
			Value:       float64(n),
			Description: "1 when a configured license was rejected and the agent degraded to free tier (by reason: validation_failed, binding_mismatch, expired_no_grace); 0 once a license validates. Absent when no license is configured.",
		})
	}

	// The auto-update setting in force, so a dashboard shows what the
	// updater is actually doing: a server directive hides the local file's
	// enabled flag, and only this view says so.
	if s, ok := agentstate.GetUpdateSetting(); ok {
		records = append(records, otelmapper.OtelRecord{
			Name: "senhub.agent.update.info",
			Unit: "",
			Type: "gauge",
			Attributes: map[string]string{
				"enabled":      strconv.FormatBool(s.Enabled),
				"include_beta": strconv.FormatBool(s.IncludeBeta),
				"target":       s.Target,
				"source":       s.Source,
			},
			Value:       1,
			Description: "Automatic update setting in force (gauge always 1): enabled, include_beta, target (latest or a pinned version) and source (local file or a server directive).",
		})
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.update.paused",
			Unit:        "{status}",
			Type:        "gauge",
			Value:       boolGauge(s.Paused),
			Description: "1 while an extension has suspended the periodic update check, 0 otherwise.",
		})
	}

	// Time remaining on the licence in force (#858). The sensor publishes the
	// evaluated InForce once per change; readers here never revalidate.
	if f, ok := license.Current(); ok {
		if d, ok := f.ExpiresIn(time.Now()); ok {
			platform := ""
			if f.License != nil {
				platform = f.License.Platform
			}
			records = append(records, otelmapper.OtelRecord{
				Name:        "senhub.agent.license.expires_in",
				Unit:        "s",
				Type:        "gauge",
				Attributes:  map[string]string{"state": string(f.State), "platform": platform},
				Value:       d.Seconds(),
				Description: "Seconds until the licence in force expires; negative during the grace period. state is valid or grace; platform names the delegating platform, empty for a root-signed licence.",
			})
		}
	}

	// HTTP MetricCache drop counters — same emitted-only-when-touched
	// shape as senhub.agent.otlp.dropped above. Today the only reason
	// is `http_cache_cap` (cardinality cap on the shared cache, #281).
	for reason, n := range agentstate.GetHTTPCacheDroppedByReason() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.cache.dropped",
			Unit:        "{datapoint}",
			Type:        "counter",
			Attributes:  map[string]string{"reason": reason},
			Value:       float64(n),
			Description: "Cumulative count of datapoints refused by the shared HTTP metric cache, by reason (http_cache_cap, …).",
		})
	}

	// Push-buffer drop counters (senhub cloud / PRTG push, #267) —
	// same emitted-only-when-touched shape as the cache counter above.
	for strategy, n := range agentstate.GetPushBufferDropped() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.push.buffer.dropped",
			Unit:        "{datapoint}",
			Type:        "counter",
			Attributes:  map[string]string{"strategy": strategy},
			Value:       float64(n),
			Description: "Cumulative count of oldest datapoints dropped by a bounded push buffer at its cap, by strategy.",
		})
	}

	// Export send-failure counters (#287). A sink whose backlog is still
	// under its cap sheds nothing while failing every send, so the drop
	// counter above stays flat through an outage — this is the series
	// that moves. One increment per failed attempt, not per datapoint.
	for _, f := range agentstate.GetExportSendFailed() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.export.send.failed",
			Unit:        "{attempt}",
			Type:        "counter",
			Attributes:  map[string]string{"strategy": f.Strategy, "reason": f.Reason},
			Value:       float64(f.Count),
			Description: "Cumulative count of failed delivery attempts by a push strategy, by strategy and reason (transport: batch kept and retried; validation/configuration: batch dropped).",
		})
	}

	// The success side of the counter above: one increment per delivered
	// batch. Together they give the success ratio of an output, which
	// neither counter alone does.
	for _, s := range agentstate.GetExportSuccesses() {
		attrs := map[string]string{"strategy": s.Strategy}
		if s.Signal != "" {
			attrs["signal"] = s.Signal
		}
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.export.sent",
			Unit:        "{batch}",
			Type:        "counter",
			Attributes:  attrs,
			Value:       float64(s.Count),
			Description: "Cumulative count of batches a push strategy delivered successfully, by strategy and signal. With senhub.agent.export.send.failed it gives the success ratio of an output.",
		})
	}

	// Export rejection counters (#819). Distinct from the failure counter
	// above and not derivable from it: the export SUCCEEDED, the consumer
	// answered OK, and it kept only part of what it was given. Nothing on
	// the failure path moves, so this is the only series that shows the
	// loss from the producing host.
	for _, rj := range agentstate.GetExportRejected() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.export.rejected",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{"strategy": rj.Strategy, "signal": rj.Signal},
			Value:       float64(rj.Count),
			Description: "Cumulative count of records refused by a consumer through an OTLP partial success, by strategy and signal. These records are lost — the export reported no error and they are not retried.",
		})
	}

	// OTLP receiver ingest counters — items accepted per signal
	// (metrics=emitted internal datapoints after family expansion,
	// logs=records, traces=spans). Emitted only once the receiver has
	// taken traffic on a signal.
	for signal, n := range agentstate.GetOTLPReceiverIngestedBySignal() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp_receiver.ingested",
			Unit:        "{item}",
			Type:        "counter",
			Attributes:  map[string]string{"signal": signal},
			Value:       float64(n),
			Description: "Cumulative count of items accepted by the OTLP receiver, by signal (metrics: emitted internal datapoints after family expansion, e.g. a summary expands to count/sum/quantile points; logs: records; traces: spans).",
		})
	}
	// OTLP receiver drop counters — items the receiver discarded, by signal
	// and reason (no_sink: logs/traces with no export strategy to relay to;
	// unmapped: a metric with an unrecognized/unset data type).
	for key, n := range agentstate.GetOTLPReceiverDroppedBySignal() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp_receiver.dropped",
			Unit:        "{item}",
			Type:        "counter",
			Attributes:  map[string]string{"signal": key.Signal, "reason": key.Reason},
			Value:       float64(n),
			Description: "Cumulative count of items the OTLP receiver discarded, by signal and reason (no_sink, unmapped).",
		})
	}
	records = appendOTLPReceiverRefused(records)

	// Host-join coverage of what the receiver relays. The total and the
	// share still lacking host.id are two series rather than a ratio, so
	// a rule keeps its denominator when traffic drops to zero; origin
	// tells the expected gap (remote senders are never stamped) from a
	// defect (a local socket should never leave one without).
	for key, c := range agentstate.GetOTLPReceiverCoverage() {
		// The sending service is not this agent's service.name: named so,
		// it overrode the resource's service.name=senhub-agent in the
		// backend and the agent's own counters read as the sender's.
		attrs := map[string]string{"signal": key.Signal, "origin": key.Origin, attrSenderService: key.Service}
		records = append(records,
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp_receiver.received",
				Unit:        "{record}",
				Type:        "counter",
				Attributes:  attrs,
				Value:       float64(c.Received),
				Description: "Cumulative count of records the OTLP receiver relayed, by signal, origin (uds, tcp_loopback, remote) and sending service.",
			},
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp_receiver.received.without_host_id",
				Unit:        "{record}",
				Type:        "counter",
				Attributes:  attrs,
				Value:       float64(c.WithoutHostID),
				Description: "Cumulative count of relayed records that still carried no host.id once the receiver was done with them. Expected on origin=remote; a defect on uds.",
			})
	}

	// Checkpoint self-metrics. These are emitted regardless of whether
	// persistence is enabled — the size+age gauges read 0 when disabled
	// (distinguishable from "never saved" only by also checking the
	// errors counter for nonzero values, which always start at 0
	// regardless). Operators rely on these to detect a stuck
	// checkpoint (size_bytes flat for hours, errors rising).
	records = append(records,
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.checkpoint.size",
			Unit:        "By",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPCheckpointSize()),
			Description: "Size in bytes of the most recently written OTLP checkpoint file. 0 when persistence disabled or no save has succeeded yet.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.checkpoint.last_save_age",
			Unit:        "s",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       agentstate.GetOTLPCheckpointLastSaveAge().Seconds(),
			Description: "Seconds since the most recent successful OTLP checkpoint save. 0 when persistence disabled or no save has succeeded yet.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.checkpoint.restored_entries",
			Unit:        "{series}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPCheckpointRestoredCount()),
			Description: "Number of entries restored from the OTLP checkpoint at the last agent boot. 0 means no restore (no file present, persistence disabled, or fresh install).",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.parallel.sub_batches",
			Unit:        "{batch}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPSubBatchCount()),
			Description: "Number of sub-batches the most recent OTLP push fanned out across. 1 means the single-batch path (max_concurrent_exports=1 or cycle below threshold); >1 means per-probe parallel export fired.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.queue.records",
			Unit:        "{record}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsQueueRecords()),
			Description: "Event-log records currently held in the on-disk dead-letter queue (awaiting replay). 0 when the backend is healthy or persistence is disabled.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.queue.bytes",
			Unit:        "By",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsQueueBytes()),
			Description: "Bytes currently held by the on-disk logs dead-letter queue.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.queued",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsQueuedTotal()),
			Description: "Cumulative event-log records written to the dead-letter queue after a failed export.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.logs.replayed",
			Unit:        "{record}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPLogsReplayedTotal()),
			Description: "Cumulative event-log records re-emitted from the dead-letter queue at boot or on backend recovery.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.active_endpoint_index",
			Unit:        "{index}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPActiveEndpointIndex()),
			Description: "Index of the OTLP endpoint currently serving exports: 0 = primary, >0 = a configured fallback (endpoint failover, #217). Always 0 when no fallback_endpoints are configured.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.endpoint_switches",
			Unit:        "{switch}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(agentstate.GetOTLPEndpointSwitchesTotal()),
			Description: "Cumulative endpoint failover switches (the active OTLP endpoint changed). Rising means the primary is flapping.",
		},
	)
	for _, signal := range agentstate.OTLPQueuedSignals {
		q := agentstate.GetOTLPQueueStats(signal)
		attrs := map[string]string{"signal": signal}
		records = append(records,
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp.queue.records",
				Unit:        "{record}",
				Type:        "gauge",
				Attributes:  attrs,
				Value:       float64(q.Records),
				Description: "Data points (metrics) or spans (traces) currently held in the signal's on-disk queue, awaiting replay. 0 when the backend is healthy or the queue is off.",
			},
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp.queue.bytes",
				Unit:        "By",
				Type:        "gauge",
				Attributes:  attrs,
				Value:       float64(q.Bytes),
				Description: "Bytes currently held by the signal's on-disk queue.",
			},
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp.queue.queued",
				Unit:        "{record}",
				Type:        "counter",
				Attributes:  attrs,
				Value:       float64(q.Queued),
				Description: "Cumulative data points or spans written to the signal's queue after a failed export.",
			},
			otelmapper.OtelRecord{
				Name:        "senhub.agent.otlp.queue.replayed",
				Unit:        "{record}",
				Type:        "counter",
				Attributes:  attrs,
				Value:       float64(q.Replayed),
				Description: "Cumulative data points or spans the backend acknowledged after a replay from the signal's queue.",
			},
		)
	}
	for stage, n := range agentstate.GetOTLPCheckpointErrorsByStage() {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.otlp.checkpoint.errors",
			Unit:        "{error}",
			Type:        "counter",
			Attributes:  map[string]string{"stage": stage},
			Value:       float64(n),
			Description: "Cumulative count of OTLP checkpoint operation failures, by stage (read, parse, version_mismatch, mkdir, create_tmp, encode, fsync, close, rename).",
		})
	}

	// Process self-monitoring — calqued on Grafana Alloy's resources
	// mixin so operators recognize the names. Captured at scrape time
	// via agentstate.GetProcessSnapshot() (cross-OS, ~µs cost).
	proc := agentstate.GetProcessSnapshot()
	records = append(records,
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.cpu.time",
			Unit:        "s",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       proc.CPUSecondsTotal,
			Description: "Cumulative CPU time consumed by the agent process since startup, in seconds.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.memory.resident",
			Unit:        "By",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(proc.ResidentMemoryBytes),
			Description: "Resident set size of the agent process, in bytes (OS-reported VmRSS / WorkingSetSize). 0 if the running OS exposes no such counter.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.memory.heap",
			Unit:        "By",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(proc.HeapBytes),
			Description: "Go runtime heap memory currently allocated for objects, in bytes. Useful with process.memory.resident to spot heap-vs-OS memory leaks.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.goroutines",
			Unit:        "{goroutine}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(proc.Goroutines),
			Description: "Number of goroutines currently running in the agent process. Monotonic growth typically indicates a goroutine leak.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.gc.cycles",
			Unit:        "{cycle}",
			Type:        "counter",
			Attributes:  map[string]string{},
			Value:       float64(proc.GCCyclesTotal),
			Description: "Cumulative number of Go garbage collection cycles. Rate over time exposes GC pressure.",
		},
		otelmapper.OtelRecord{
			Name:        "senhub.agent.process.open_fds",
			Unit:        "{fd}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(proc.OpenFDs),
			Description: "Open file descriptors / Windows handles for the agent process. 0 if the running OS exposes no such counter.",
		},
	)

	// Build info — gauge of value 1 with version + commit labels. Standard
	// Prometheus pattern for static metadata that lets dashboards and
	// alerting rules join on the build dimension via group_left.
	if snap.BuildVersion != "" || snap.BuildCommit != "" {
		buildAttrs := map[string]string{}
		if snap.BuildVersion != "" {
			buildAttrs["version"] = snap.BuildVersion
		}
		if snap.BuildCommit != "" {
			buildAttrs["commit"] = snap.BuildCommit
		}
		for k, v := range snap.OSInfo {
			buildAttrs[k] = v
		}
		records = append(records, otelmapper.OtelRecord{

			Name: "senhub.agent.build_info",
			// Empty unit: by Prometheus convention, *_info metrics carry
			// metadata via labels and have no unit suffix. Compatible with
			// node_exporter_build_info, prometheus_build_info, etc.
			Unit:        "",
			Type:        "gauge",
			Attributes:  buildAttrs,
			Value:       1,
			Description: "SenHub agent build information (gauge always 1; version and commit as labels).",
		})
	}

	for _, r := range exporthook.SelfRecords(time.Now()) {
		attrs := r.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		records = append(records, otelmapper.OtelRecord{
			Name:        r.Name,
			Unit:        r.Unit,
			Type:        r.Type,
			Attributes:  attrs,
			Value:       r.Value,
			Description: r.Description,
		})
	}

	// Lazily computed by the discover service and injected via
	// SetUncoveredServicesSource. Read non-blocking on every scrape; each
	// gauge is omitted when discovery has produced no fresh value. The
	// unknown gauge keeps the uncovered one honest: with too little
	// privilege, uncovered falls to 0 while unknown rises.
	if v, ok := uncoveredServices(); ok {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.services.uncovered",
			Unit:        "{service}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(v),
			Description: "Number of listening services on this host that a probe could monitor but none is configured to. A gauge; absent when discovery has produced no fresh value.",
		})
	}
	if v, ok := unknownServices(); ok {
		records = append(records, otelmapper.OtelRecord{
			Name:        "senhub.agent.services.unknown",
			Unit:        "{service}",
			Type:        "gauge",
			Attributes:  map[string]string{},
			Value:       float64(v),
			Description: "Number of listening services whose owning process could not be read for lack of privilege. A nonzero value means the uncovered count is a floor: run the agent with more privilege to classify them.",
		})
	}

	return records
}

// entityChannelComponent names the entity-event hand-off the way the SDK
// self-observability conventions name a component.
func entityChannelComponent() map[string]string {
	return map[string]string{
		"otel.component.type": "senhub_entity_channel",
		"otel.component.name": "senhub_entity_channel/0",
	}
}

// entityProcessed is otel.sdk.processor.log.processed for the entity
// hand-off: without error.type for the events handed over, with
// error.type="queue_full" for those dropped because the buffer stayed
// full, as the convention requires of a log processor.
func entityProcessed(n uint64, errorType string) otelmapper.OtelRecord {
	attrs := entityChannelComponent()
	if errorType != "" {
		attrs["error.type"] = errorType
	}
	return otelmapper.OtelRecord{
		Name:        "otel.sdk.processor.log.processed",
		Unit:        "{log_record}",
		Type:        "counter",
		Attributes:  attrs,
		Value:       float64(n),
		Description: "Entity events handed to the OTLP exporter; with error.type, those dropped instead.",
	}
}
