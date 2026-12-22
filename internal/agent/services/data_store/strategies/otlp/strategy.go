package otlp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/agentmetrics"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/types/datapoint"
)

// strategyName is the canonical identifier used in the data_store
// `endpoints:` configuration. Matches the operator-facing storage name.
const strategyName = "otlp"

// OTLPSyncStrategy implements data_store.SyncStrategy by exporting
// metrics and logs over OTLP/gRPC.
//
//   - Phase 1: lifecycle skeleton (config, gRPC client, shutdown)
//   - Phase 2 (this commit): metrics export — periodic push from a
//     strategy-local LWW store, resolved through otelmapper
//   - Phase 3: logs export from syslog + event probes
type OTLPSyncStrategy struct {
	agentConfig configuration.AgentConfiguration
	rawParams   map[string]interface{}
	cfg         Config
	logger      *logger.ModuleLogger

	// store holds the most recent value of every series flowing through
	// AddDataPoints; the push goroutine snapshots and ships it.
	store *metricStore

	// registry resolves probe types to YAML definitions consumed by
	// otelmapper.Resolve. Each strategy carries its own — definitions
	// are read-only after load and cheap enough to duplicate.
	registry otelmapper.DefinitionLookup

	// resource is the OTel Resource (service.name, service.instance.id,
	// service.version, deployment.environment, operator extras, plus the
	// agent-level global_tags) attached to every emitted batch.
	resource *resource.Resource
	// metricsResource is resource without service.version. A backend such
	// as VictoriaMetrics turns resource attributes into labels of every
	// series, so the build version there made every upgrade recreate every
	// series and broke each rate() across it. The version stays on logs and
	// traces, where it creates no series, and on senhub.agent.build.info.
	metricsResource *resource.Resource
	// osInfo holds the volatile OS attributes (os.version, os.build_id,
	// os.description) stripped from metricsResource; they are carried only
	// by senhub.agent.build_info so upgrades do not recreate every series.
	osInfo map[string]string

	// globalTagKeys is the set of agent-level global_tag keys. They are

	// carried on the Resource, so they are stripped from per-metric
	// attributes before export to avoid duplicating them on every series
	// (issue #202).
	globalTagKeys map[string]bool

	// globalTags is retained (beyond the built resource) so the span relay
	// can build its correlation enricher — it needs the tenant/site tags as
	// discrete values, not flattened into the resource (#294).
	globalTags map[string]string

	// startTime is the OTel `start_time_unix_nano` for cumulative
	// counters. Pinned at strategy.Start so all counters share the same
	// reference (standard OTel pattern — counter resets on agent
	// restart, which the consumer handles).
	startTime time.Time

	exporters *exporters

	// logs holds the SDK BatchProcessor + LoggerProvider + Logger
	// when Logs.Enabled. nil otherwise.
	logs     *logsPipeline
	logsPump *logsPump

	// logsReplayer retries the queued batches on its own clock.
	logsReplayer *logsReplayer

	// logsQueue is the on-disk dead-letter queue for the logs signal,
	// set when persistence is enabled and logs are emitted (#217).
	logsQueue *logsQueue
	// logExporter is the persistent decorator under the logs pipeline;
	// Shutdown tells it to stop trying a down backend.
	logExporter *persistentLogExporter

	// metricsHealth tracks the outcome of the metric pushes; Shutdown reads
	// it to decide whether a last export is worth attempting.
	metricsHealth metricsHealth

	// metricsChan, metricsReplayer are the on-disk queue of the metric push
	// requests and its retry clock; nil when the queue is off. tracesChan,
	// tracesReplayer are the same for the trace signal.
	metricsChan     *wireChannel
	metricsReplayer *wireReplayer
	tracesChan      *wireChannel
	tracesReplayer  *wireReplayer
	// logsRelayChan, logsRelayReplayer are the same for the relayed
	// (third-party) logs, which are verbatim requests and so cannot use the
	// SDK-record dead-letter queue.
	logsRelayChan     *wireChannel
	logsRelayReplayer *wireReplayer
	// spanExporter is what the trace pipeline exports through: the queue's
	// decorator when the queue is on, else the SDK exporter itself.
	spanExporter sdktrace.SpanExporter

	// entityPump emits entity/relation events on the OTLP log signal; the
	// entity Detector goroutine produces them. Both nil/zero unless
	// Entities.Enabled. entityDetectorCancel stops the detector,
	// entityDetectorWG waits for it.
	entityPump           *entityPump
	entityDetectorCancel context.CancelFunc
	// entitySourceUnregisters detach the strategy-owned entity sources
	// (hostnet, hostsvc) from the global registry on stop.
	entitySourceUnregisters []func()
	entityDetectorWG        sync.WaitGroup

	// traces holds the SDK BatchSpanProcessor + TracerProvider + Tracer
	// when Traces.Enabled. nil otherwise. The provider also gets
	// registered as the OTel global, so any code that resolves a tracer
	// via otel.Tracer() reaches this exporter.
	traces *tracesPipeline

	// spansRelay forwards RECEIVED spans (otlp_receiver → agentstate span
	// channel) verbatim to the traces endpoint. Independent of the SDK
	// tracesPipeline above (which exports the agent's own spans); both are
	// active when Traces.Enabled. nil otherwise.
	spansRelay *spansRelay

	// logsRelay forwards INGESTED logs (otlp_receiver → agentstate verbatim
	// log channel) to the logs endpoint with the emitting application's
	// Resource intact. Runs alongside logsPump, which carries the agent's
	// OWN records through the SDK pipeline; the two never see the same
	// record. Active when Logs.Enabled, nil otherwise.
	logsRelay *logsRelay

	// metricsRelay forwards INGESTED metrics (otlp_receiver → agentstate
	// verbatim metric channel) with the emitting application's Resource
	// intact. Its presence also switches AddDataPoints to skip
	// receiver-produced points, so an ingested point is exported once.
	metricsRelay *metricsRelay

	// enricher is the insert-if-absent relay enricher shared by both
	// relays, built lazily by relayEnricher().
	enricher *relayEnricher

	// pushTicker drives the metrics push cadence. nil before Start, nil
	// after Shutdown.
	pushTicker *time.Ticker
	// pushDone signals the push goroutine to exit. Closed by Shutdown.
	pushDone chan struct{}
	// pushCancel aborts a push already in flight. Only Shutdown calls it:
	// while the agent runs, a push must finish on its own.
	pushCancel context.CancelFunc
	// pushWG tracks the push goroutine for clean Shutdown.
	pushWG sync.WaitGroup

	// memLimiter polls the Go heap and sets a pressure flag the store
	// reads on the hot path. nil when both thresholds are disabled in
	// the YAML (cfg.MemoryLimit.SoftMiB == 0 && HardMiB == 0).
	memLimiter *memoryLimiter

	// chkpt persists the LWW store to disk periodically and restores
	// it at boot. nil when cfg.Persistence.Path is empty.
	chkpt *checkpointer

	startMu  sync.Mutex
	started  bool
	shutdown bool
	// runCtx is the lifecycle context Start received — the cancellation
	// root for the push loop, the memory-limiter poller, the
	// checkpointer and the entity detector. Guarded by startMu.
	runCtx context.Context

	// missingMappingWarned dedups the "metric has no OTel mapping"
	// warning. Same idea as the prometheus side — keyed by
	// "probe_type:metric_name" — so a single misconfigured probe does
	// not flood logs on every push tick.
	missingMappingWarned sync.Map

	// psReporter accounts for the records a consumer refuses on the
	// metrics rail. The logs rail has its own, on the exporter that owns
	// the dead-letter queue.
	psReporter *partialSuccessReporter
}

// NewOTLPSyncStrategy constructs (but does not start) the OTLP strategy.
// Returns an interface{} for symmetry with the existing strategy
// constructors that the data_store factory invokes.
//
// The constructor never blocks on the network; gRPC dialing is lazy and
// happens only on the first export attempt.
func NewOTLPSyncStrategy(
	agentConfig configuration.AgentConfiguration,
	params configuration.StorageConfigParams,
	baseLogger *logger.Logger,
) interface{} {
	moduleLogger := logger.NewModuleLogger(baseLogger, "strategy.otlp")

	cfg, err := ParseConfig(params)
	if err != nil {
		// Log here for visibility during startup; ValidateConfigParams
		// will be called by the data_store right after construction
		// and will surface the same error to the caller.
		moduleLogger.Warn().Err(err).Msg("OTLP config parse failed at construction; ValidateConfigParams will report it")
	}

	for _, path := range ignoredHeaders(params) {
		moduleLogger.Warn().Str("param", path).Msg("OTLP header ignored: its value is not text; quote it")
	}

	// Default service.instance.id from the agent key if the operator
	// didn't override it. The full key is used so distinct agents whose
	// keys share an 8-char prefix (e.g. "recette-030-zabbix" vs
	// "recette-030-vps") map to distinct service.instance.id / instance
	// labels instead of colliding on a truncated prefix.
	if cfg.Resource.ServiceInstance == "" {
		// An RFC 4122 UUID, as the semantic conventions ask, derived from
		// the key so it stays stable for the life of the key.
		cfg.Resource.ServiceInstance = configuration.AgentInstanceID(agentConfig.GetAuthenticationKey())
	}

	// Build optional memory limiter from config. Pass it to the store
	// so the upsert hot path can check its state without taking a
	// reference to the strategy.
	var ml *memoryLimiter
	if cfg.MemoryLimit.SoftMiB > 0 || cfg.MemoryLimit.HardMiB > 0 {
		soft := uint64(cfg.MemoryLimit.SoftMiB) * 1024 * 1024
		hard := uint64(cfg.MemoryLimit.HardMiB) * 1024 * 1024
		ml = newMemoryLimiter(soft, hard, cfg.MemoryLimit.CheckInterval)
	}

	store := newMetricStoreWithCap(cfg.MaxStoreSize).withFreshnessGrace(cfg.Metrics.Interval).withKeepalive(cfg.KeepaliveInterval)
	if cfg.MaxActiveSeriesPerProbe > 0 {
		store = store.withProbeBudget(cfg.MaxActiveSeriesPerProbe)
	}
	if ml != nil {
		store = store.withMemoryLimiter(ml)
	}

	globalTags := agentConfig.GetGlobalTags()
	globalTagKeys := make(map[string]bool, len(globalTags))
	for k := range globalTags {
		globalTagKeys[k] = true
	}

	// host.*/os.* on the resource so the agent's own metrics and logs carry the
	// same host.id as the host entity (entity↔telemetry correlation). Best-effort:
	// degrade to no host attrs rather than fail strategy construction.
	hostAttrs, hostErr := common.GetHostResourceAttributes()
	if hostErr != nil {
		moduleLogger.Warn().Err(hostErr).Msg("host resource attributes unavailable; OTLP resource omits host.id (entity↔telemetry correlation degraded)")
		hostAttrs = nil
	}

	s := &OTLPSyncStrategy{
		agentConfig: agentConfig,
		rawParams:   params,
		cfg:         cfg,
		logger:      moduleLogger,
		store:       store,
		registry:    transformers.SharedRegistry(baseLogger),

		resource:        buildResource(cfg.Resource, cliArgs.Version, hostAttrs, globalTags),
		metricsResource: buildResource(cfg.Resource, "", withoutVolatileOSAttrs(hostAttrs), globalTags),
		osInfo:          volatileOSAttrs(hostAttrs),
		globalTagKeys:   globalTagKeys,
		globalTags:      globalTags,
		memLimiter:      ml,
		psReporter:      newPartialSuccessReporter(moduleLogger, "export"),
	}

	if cfg.Persistence.Enabled && cfg.Persistence.Path != "" {
		s.chkpt = newCheckpointer(checkpointConfig{
			Path:     cfg.Persistence.Path,
			Interval: cfg.Persistence.Interval,
		}, store, moduleLogger)
	}

	return s
}

// GetStrategyName returns the strategy identifier used by the data_store
// router to match against probe `endpoints:` lists.
func (s *OTLPSyncStrategy) GetStrategyName() string {
	return strategyName
}

// GetStrategyParams returns the raw parameter map this strategy was
// constructed with — used by the data_store to detect configuration
// changes and recreate the strategy when they happen.
func (s *OTLPSyncStrategy) GetStrategyParams() map[string]interface{} {
	return s.rawParams
}

// ValidateConfigParams re-runs ParseConfig on the provided params. The
// data_store calls this right after construction — by re-parsing rather
// than caching the constructor's result, we surface validation errors
// even when the Storage list is replaced via remote config refresh.
func (s *OTLPSyncStrategy) ValidateConfigParams(params configuration.StorageConfigParams) error {
	_, err := ParseConfig(params)
	return err
}

// Start brings the strategy online: builds the OTel SDK exporters and,
// when metrics are enabled, launches the periodic push goroutine.
// Idempotent — subsequent calls are no-ops while running. Once Shutdown
// has been called, Start returns an error rather than silently restarting.
// noticeEntitiesOff says, once per start, that this output sends no
// entities. Metrics and logs keep flowing without them, so a topology
// backend that stays empty would otherwise give no hint of the cause: a
// strategy file written by hand without signals.entities.enabled.
func (s *OTLPSyncStrategy) noticeEntitiesOff() {
	if s.cfg.Entities.Enabled {
		return
	}
	s.logger.Warn().
		Str("setting", "signals.entities.enabled").
		Msg("entity emission is off on this OTLP output: a topology backend receives no entities from this agent")
}

func (s *OTLPSyncStrategy) Start(ctx context.Context) error {
	agentstate.SeedExportSendFailed("otlp")
	s.startMu.Lock()
	defer s.startMu.Unlock()

	if s.started {
		return nil
	}
	if s.shutdown {
		return fmt.Errorf("strategy already shut down — cannot restart")
	}

	if ctx == nil {
		ctx = context.Background()
	}
	// runCtx is the lifecycle root for everything this strategy spawns
	// (memory limiter poller, checkpointer, entity emission). Cancelling
	// the agent context stops them without waiting for Shutdown.
	s.runCtx = ctx

	// Before the first exporter exists: the SDK reports a consumer's
	// partial rejection through the global error handler, and anything
	// the handler misses is lost to stderr (#819).
	installSDKErrorHandler(s.logger)

	buildCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	// The queues share one directory. A state directory the service account
	// cannot use is found here, once, and every signal keeps its SDK retry
	// instead of a queue that cannot write.
	exporterCfg := s.cfg
	queuesUsable := s.cfg.Persistence.anyQueue()
	if queuesUsable && (s.cfg.Metrics.Enabled || s.cfg.Logs.Enabled || s.cfg.Traces.Enabled) {
		if err := prepareQueueDir(s.cfg.Persistence.queueBase()); err != nil {
			s.logger.Warn().Err(err).Str("path", s.cfg.Persistence.queueBase()).
				Msg("OTLP queues disabled: the directory is not writable; failed log batches, metric pushes and trace spans are not kept across an outage")
			queuesUsable = false
			exporterCfg.Persistence.Enabled = false
			exporterCfg.Persistence.MetricsQueueEnabled = false
			exporterCfg.Persistence.TracesQueueEnabled = false
		}
	}

	exp, err := buildExporters(buildCtx, exporterCfg, s.logger)
	if err != nil {
		return fmt.Errorf("build exporters: %w", err)
	}
	s.exporters = exp
	s.startTime = time.Now()

	// Start the memory limiter poller before the metrics pusher so
	// the first cycle's upsert path sees an accurate state flag.
	if s.memLimiter != nil {
		s.memLimiter.start(ctx)
	}

	// Restore the LWW store from the on-disk checkpoint (if any)
	// before the first push so the consumer sees continuity across
	// restarts. Restore is best-effort: corrupt or missing files
	// start with an empty store and log a warn, no boot failure.
	if s.chkpt != nil {
		if n, err := s.chkpt.loadAndRestore(); err != nil {
			s.logger.Warn().Err(err).Msg("OTLP checkpoint restore failed; starting with empty store")
		} else if n > 0 {
			s.logger.Info().Int("entries", n).Msg("OTLP checkpoint restored")
		}
	}

	// Say once, at start, whether series eviction is on and how wide its
	// window is.
	//
	// With it OFF, a series whose producer disappears — a target removed
	// from a probe, a probe denied by licence — keeps being exported at
	// its last value with FRESH timestamps, forever, and a restart does
	// not clear it because the checkpoint restores it. The alert stays
	// red on something that no longer exists, and nothing in the agent
	// says why. That cost an operator a tcpdump and a hand-edited
	// checkpoint file to diagnose (#812). One line at start turns the
	// same question into a journal grep.
	if s.cfg.StalenessTTL <= 0 {
		s.logger.Warn().
			Msg("OTLP series eviction is DISABLED (staleness_ttl <= 0): a series whose producer disappears will be re-exported at its last value with fresh timestamps indefinitely, across restarts. Set staleness_ttl to re-enable.")
	} else {
		s.logger.Info().
			Dur("staleness_ttl", s.cfg.StalenessTTL).
			Msg("OTLP series eviction enabled")
		s.chkpt.start(ctx)
	}

	if queuesUsable {
		s.startMetricsQueue()
		s.startTracesQueue()
	}

	if s.cfg.Metrics.Enabled {
		s.startMetricsPusher()
	}

	// Durable dead-letter queue for the logs signal (#217): wrap the log
	// exporter so a failed export persists event-log records to disk for
	// replay at boot and on backend recovery. On by default, in the
	// state directory, whenever raw logs are emitted; entity events are a
	// re-emitted state stream and are not queued.
	if s.exporters.log != nil {
		s.exporters.log = newSplittingLogExporter(s.exporters.log, s.cfg.Logs.MaxExportBytes, s.logger)
	}
	var logExp *persistentLogExporter
	if queuePath := s.cfg.Persistence.logsQueuePath(); queuePath != "" && queuesUsable && s.cfg.Logs.Enabled && s.exporters.log != nil {
		s.logsQueue = newLogsQueue(queuePath, s.cfg.Persistence.LogsQueueMaxBytes, s.logger)
		s.logsQueue.setMaxAge(s.cfg.Persistence.LogsQueueMaxAge)
		s.logsQueue.announce()
		logExp = newPersistentLogExporter(s.exporters.log, s.logsQueue, s.logger)
		logExp.hints = s.exporters.sink("logs")
		s.exporters.log = logExp
		s.logExporter = logExp
	}
	if logExp == nil && s.exporters.log != nil {
		s.exporters.log = &reportingLogExporter{Exporter: s.exporters.log, reporter: s.psReporter}
	}

	// Entity events ride the log signal, so the pipeline (provider + both
	// loggers) is built when either logs or entities are enabled.
	if (s.cfg.Logs.Enabled || s.cfg.Entities.Enabled) && s.exporters.log != nil {
		s.logs = buildLogsPipeline(s.exporters.log, s.resource, s.cfg.Logs, cliArgs.Version)
	}

	// Wire queue replay to the pipeline: drain at boot and whenever the
	// backend recovers from a failed export.
	if logExp != nil && s.logs != nil {
		rp := newLogsReplayer(s.logsQueue, s.logs, logExp, s.logger)
		logExp.setOnRecovered(func() { _, _ = rp.replay() })
		logExp.setOnQueued(rp.kick)
		s.logsReplayer = rp
		rp.start()
		go func() { _, _ = rp.replay() }()
	}

	if s.cfg.Logs.Enabled && s.logs != nil {
		s.logsPump = newLogsPump(s.logs, s.cfg.Logs.BufferSize)
		s.logsPump.start()
	}
	if s.cfg.Entities.Enabled && s.logs != nil {
		s.startEntityEmission()
	}
	s.noticeEntitiesOff()

	if s.cfg.Traces.Enabled && s.exporters.trace != nil {
		spanExp := sdktrace.SpanExporter(s.exporters.trace)
		if s.spanExporter != nil {
			spanExp = s.spanExporter
		}
		s.traces = buildTracesPipeline(spanExp, s.resource, s.cfg.Traces, cliArgs.Version)
	}

	// Verbatim relay for INGESTED logs, gated by the same signals.logs
	// flag as the SDK pipeline above. Both run together and never see the
	// same record: the pump skips receiver-produced records, which travel
	// here instead so the emitting application's Resource survives.
	// Build failure is non-fatal for the same reason as the span relay.
	// Verbatim relay for INGESTED metrics, gated by signals.metrics. The
	// DataStore path is untouched for every non-OTLP sink; this only
	// changes what the OTLP output ships for received points.
	if s.cfg.Metrics.Enabled {
		relay, relayErr := newMetricsRelay(s.cfg, s.relayEnricher(), s.logger)
		if relayErr != nil {
			s.logger.Warn().Err(relayErr).Msg("OTLP metric relay unavailable; ingested metrics will be exported under the agent resource")
		} else {
			s.metricsRelay = relay
			relay.queue = s.metricsChan
			relay.start()
		}
	}

	if s.cfg.Logs.Enabled {
		relay, relayErr := newLogsRelay(s.cfg, s.relayEnricher(), s.logger)
		if relayErr != nil {
			s.logger.Warn().Err(relayErr).Msg("OTLP log relay unavailable; ingested logs will not be forwarded")
		} else {
			s.logsRelay = relay
			if queuesUsable && s.cfg.Persistence.logsQueuePath() != "" {
				s.startLogsRelayQueue(relay)
			}
			relay.start()
		}
	}

	// Relay for received spans, gated by the SAME signals.traces.enabled
	// flag as the SDK pipeline (no separate config key). Build failure is
	// non-fatal: the TLS/transport inputs were already validated by
	// buildExporters above, so a failure here is exotic and must not take
	// down the metrics/logs signals with it.
	if s.cfg.Traces.Enabled {
		relay, relayErr := newSpansRelay(s.cfg, s.relayEnricher(), s.logger)
		if relayErr != nil {
			s.logger.Warn().Err(relayErr).Msg("OTLP span relay unavailable; received spans will not be forwarded")
		} else {
			s.spansRelay = relay
			relay.queue = s.tracesChan
			relay.start()
		}
	}

	s.logger.Info().
		Bool("memory_limit_enabled", s.memLimiter != nil && s.memLimiter.enabled()).
		Int("memory_limit_soft_mib", s.cfg.MemoryLimit.SoftMiB).
		Int("memory_limit_hard_mib", s.cfg.MemoryLimit.HardMiB).
		Int("max_store_size", s.cfg.MaxStoreSize).
		Bool("persistence_enabled", s.chkpt != nil && s.chkpt.enabled()).
		Str("persistence_path", s.cfg.Persistence.Path).
		Dur("persistence_interval", s.cfg.Persistence.Interval).
		Str("endpoint", s.cfg.Endpoint).
		Str("protocol", s.cfg.Protocol).
		Bool("tls_enabled", s.cfg.TLS.Enabled).
		Bool("metrics_enabled", s.cfg.Metrics.Enabled).
		Str("metrics_endpoint", s.cfg.Metrics.ResolveEndpoint(s.cfg.Endpoint)).
		Dur("metrics_interval", s.cfg.Metrics.Interval).
		Bool("logs_enabled", s.cfg.Logs.Enabled).
		Str("logs_endpoint", s.cfg.Logs.ResolveEndpoint(s.cfg.Endpoint)).
		Int("logs_batch_size", s.cfg.Logs.BatchSize).
		Dur("logs_batch_timeout", s.cfg.Logs.BatchTimeout).
		Bool("traces_enabled", s.cfg.Traces.Enabled).
		Str("traces_endpoint", s.cfg.Traces.ResolveEndpoint(s.cfg.Endpoint)).
		Float64("traces_sample_ratio", s.cfg.Traces.SampleRatio).
		Str("compression", s.cfg.Compression).
		Dur("timeout", s.cfg.Timeout).
		Msg("OTLP strategy started")

	agentstate.SetOutputQueueReader(strategyName, s, s.queuePending)
	s.started = true
	return nil
}

// startMetricsPusher launches the periodic push goroutine. Caller must
// hold startMu.
func (s *OTLPSyncStrategy) startMetricsPusher() {
	s.pushTicker = time.NewTicker(s.cfg.Metrics.Interval)
	s.pushDone = make(chan struct{})
	runCtx := s.runCtx
	// Not derived from runCtx, deliberately: an agent-wide cancellation
	// must not abort a push in flight. Shutdown cancels this one on its
	// own, because there the caller is a service manager holding a stop
	// budget.
	pushCtx, pushCancel := context.WithCancel(context.Background())
	s.pushCancel = pushCancel
	s.pushWG.Add(1)
	go func() {
		defer s.pushWG.Done()
		for {
			select {
			case <-s.pushDone:
				return
			case <-runCtx.Done():
				// Agent-wide cancellation without a Shutdown call
				// (strategy dropped from the config in the same
				// refresh that cancelled the context).
				return
			case <-s.pushTicker.C:
				// Not runCtx: an agent-wide cancellation ends the
				// loop, it must not abort a push already in flight
				// and drop the batch it carries. Shutdown is the one
				// exception, and it cancels pushCtx.
				s.pushPeriodic(pushCtx)
			}
		}
	}()
}

// pushPeriodic is the scheduled push driven by the metrics ticker.
// It includes the agent self-metrics in every batch so dashboards
// see continuous agent telemetry even when no probe data flowed in
// the current tick.
func (s *OTLPSyncStrategy) pushPeriodic(parent context.Context) {
	probesTotal, probesHealthy := agentstate.GetProbeCounts()
	agentRecords := agentmetrics.BuildAgentRecords(agentmetrics.AgentMetricsSnapshot{
		StartTime:     s.startTime,
		Reader:        "otlp",
		ProbesTotal:   probesTotal,
		ProbesHealthy: probesHealthy,
		BuildVersion:  cliArgs.Version,
		BuildCommit:   cliArgs.CommitHash,
		OSInfo:        s.osInfo,
	})

	s.doPush(parent, agentRecords)
}

// pushDrain is the shutdown final push — emits only whatever probe
// data sits in the store, no agent records. Splitting from the
// periodic path keeps the shutdown sequence bounded: if the
// collector is unreachable when the agent is stopping, we don't
// generate fresh records that'll get stuck waiting for a dial that
// will never succeed.
func (s *OTLPSyncStrategy) pushDrain(parent context.Context) {
	s.doPush(parent, nil)
}

// doPush is the shared work: snapshot the store, resolve through
// otelmapper, push via the gRPC exporter. Errors are logged but
// never propagated — the next tick gets a fresh snapshot.
// Cumulative counter semantics mean the consumer sees no gap from
// a transient export failure (the next push carries the same or
// higher value).
//
// The push is wrapped in an OTel span so operators can correlate
// export latency / failure with the same observability backend that
// receives the metrics. The span is a no-op when traces are disabled
// (otel.Tracer returns the global noop tracer in that case).
func (s *OTLPSyncStrategy) doPush(parent context.Context, extraRecords []otelmapper.OtelRecord) {
	if s.exporters == nil || s.exporters.metric == nil {
		return
	}

	tracer := otel.Tracer(tracesScopeName)
	parent, span := tracer.Start(parent, "otlp.push.metrics") // Endpoint as attribute so split-backend configs (per-signal
	// override) show the actual target the span pushed to.
	// Set at start so it's present even if the push panics.

	span.SetAttributes(
		attribute.String("otlp.endpoint", s.cfg.Metrics.ResolveEndpoint(s.cfg.Endpoint)),
	)
	defer span.End()

	ctx, cancel := context.WithTimeout(parent, s.cfg.Timeout)
	defer cancel()

	now := time.Now()
	resolveOpts := otelmapper.ResolveOptions{IncludeProbeTags: true, ContractAttributes: !s.cfg.LegacyAttributes}

	// Evict series that stopped receiving datapoints before they get
	// re-exported with fresh timestamps as zombies (#308). Runs every
	// push cycle, so a removed or license-denied probe's series vanish
	// within one staleness window — checkpoint-restored entries
	// included (the next checkpoint save persists the shrunken store).
	if evicted := s.store.evictStale(now, s.cfg.StalenessTTL); evicted > 0 {
		for i := 0; i < evicted; i++ {
			agentstate.IncrementOTLPDropped("staleness")
		}
		s.logger.Info().
			Int("evicted", evicted).
			Dur("staleness_ttl", s.cfg.StalenessTTL).
			Msg("evicted stale series from the OTLP store (no datapoints within the staleness window)")
	}

	// Snapshot store cardinality before the push so the gauge reflects
	// the size that drove this batch — useful when correlating export
	// duration spikes with cardinality growth.
	agentstate.RecordOTLPStoreSize(s.store.size())

	exportStart := time.Now()
	count, err := pushMetrics(
		ctx,
		s.store,
		s.registry,
		s.metricsResource,
		"",
		s.startTime,
		now,
		resolveOpts,
		s.globalTagKeys,
		extraRecords,
		func(ctx context.Context, rm *metricdata.ResourceMetrics) error {
			// Datapoints the consumer refuses are counted and dropped from
			// the error: the push landed, and reporting it as a failed
			// export would hide a partial loss behind a total one (#819).
			return s.psReporter.reportRejections(s.exporters.metric.Export(ctx, rm))
		},
		s.warnMissingMappingOnce,
		s.cfg.MaxConcurrentExports,
	)
	exportDuration := time.Since(exportStart)
	span.SetAttributes(attribute.Int("otlp.records_count", count))
	if errors.Is(err, errExportQueued) {
		// The request is on disk, and the backend was not asked: this is
		// neither a delivery nor a new failure.
		span.SetStatus(codes.Error, "kept on disk for replay")
		s.logger.Debug().Dur("duration", exportDuration).Msg("OTLP metrics push kept on disk for replay")
		if s.metricsChan != nil && s.metricsChan.backendDown() {
			s.metricsHealth.markFailure()
		}
		return
	}
	if err != nil {
		// Span status is also exported via OTLP — redact the same way.
		redacted := redactSensitive(err.Error())
		span.RecordError(err)
		span.SetStatus(codes.Error, redacted)
		s.logger.Warn().Str("error", redacted).Dur("duration", exportDuration).Msg("OTLP metrics export failed")
		agentstate.IncrementOTLPExportErrors("metrics")
		agentstate.RecordExportFailure("otlp", redacted)
		// A push aborted by Shutdown says nothing about the collector.
		if parent.Err() == nil {
			s.metricsHealth.markFailure()
		}
		return
	}
	span.SetStatus(codes.Ok, "")
	if count > 0 {
		s.metricsHealth.markSuccess()
	}
	if count > 0 {
		agentstate.RecordExportSuccess("otlp")
		s.logger.Debug().Int("records_pushed", count).Dur("duration", exportDuration).Msg("OTLP metrics exported")
		agentstate.IncrementOTLPMetricsPushed(count)
		agentstate.RecordOTLPExportDuration(exportDuration)
	}
}

// warnMissingMappingOnce logs the "metric has no OTel mapping" warning
// at most once per (probe_type, metric_name) for the strategy's
// lifetime. Avoids log spam when an operator has a misconfigured probe.
func (s *OTLPSyncStrategy) warnMissingMappingOnce(m otelmapper.CacheMetric, err error) {
	key := m.ProbeType + ":" + m.MetricName
	if _, seen := s.missingMappingWarned.LoadOrStore(key, struct{}{}); seen {
		return
	}
	s.logger.Warn().
		Err(err).
		Str("probe_name", m.ProbeName).
		Str("probe_type", m.ProbeType).
		Str("metric_name", m.MetricName).
		Msg("Metric has no OTel mapping — not exported via OTLP. Add an otel: block to the probe YAML or otel.skip: true to silence.")
}

// AddDataPoints stores the latest value for each series in the
// strategy-local LWW cache. The push goroutine reads from this cache
// every Metrics.Interval. Datapoints without probe identity are
// silently dropped (they cannot be routed through otelmapper).
func (s *OTLPSyncStrategy) AddDataPoints(data []datapoint.DataPoint) error {
	arrival := time.Now()
	probes := map[string]bool{}
	defer func() {
		if len(probes) > 0 {
			s.store.retireSuperseded(probes, arrival)
		}
	}()
	for _, dp := range data {
		// Points ingested from a third-party application take the verbatim
		// relay instead (metrics_relay.go), which ships them under the
		// EMITTER's Resource. Storing them here as well would export the
		// same point twice — once more under the agent's Resource, putting
		// two values of service.name in one export. Skipped only when the
		// relay is actually draining; with no relay the store stays the
		// route, so nothing is lost.
		if s.metricsRelay != nil && dataPointTag(dp, tagProbeType) == relayedProbeType {
			continue
		}
		s.store.upsertAt(dp, arrival)
		if name := dataPointTag(dp, "probe_name"); name != "" {
			probes[name] = true
		}
	}
	return nil
}

// NoteProbeCadence records how often a probe collects, so its last
// value is exported as current between two runs and as a past
// measurement once the probe stopped observing it (#890).
func (s *OTLPSyncStrategy) NoteProbeCadence(probeName string, interval time.Duration) {
	s.store.noteProbeCadence(probeName, interval)
}

// tagProbeType is the datapoint tag carrying the producing probe's type,
// set by BaseProbe.EnrichDataPointsWithProbeName.
const tagProbeType = "probe_type"

// relayedProbeType is the producer whose datapoints travel the verbatim
// relay rather than this strategy's store.
const relayedProbeType = "otlp_receiver"

// dataPointTag returns the effective value of one tag, or "" when absent.
// The last occurrence wins, matching how the metric store flattens tags, so
// the skip test and the probes set agree with the series actually stored.
func dataPointTag(dp datapoint.DataPoint, key string) string {
	for i := len(dp.Tags) - 1; i >= 0; i-- {
		if dp.Tags[i].Key == key {
			return dp.Tags[i].Value
		}
	}
	return ""
}

// agentSelfIdentity builds the identity of the agent's own service.instance
// entity. service.name always names the SERVICE: the operator's
// resource.service.name override stays a telemetry-grouping knob, and letting
// it leak here made every host publish a different service.name for the same
// agent software, breaking any fleet inventory filtered on it (#825). The
// host is already carried by the runs_on edge and service.instance.id.
func agentSelfIdentity(cfg Config) entity.AgentIdentity {
	return entity.AgentIdentity{
		InstanceID:     cfg.Resource.ServiceInstance,
		ServiceName:    DefaultServiceName,
		ServiceVersion: cliArgs.Version,
	}
}

// startEntityEmission wires the entity pump: the OTLP consumer of the
// neutral entity-event channel, which encodes each event as a log
// record.
//
// It no longer builds the Detector. Producing the events is the job of
// the entitydetect service, which runs whatever outputs are configured —
// leaving it here made the whole rail conditional on OTLP being present,
// so an agent deployed for another output registered entity sources that
// nothing polled (#932). The channel fans out, so this pump is one
// subscriber among however many there are.
func (s *OTLPSyncStrategy) startEntityEmission() {
	s.entityPump = newEntityPump(s.logs, s.cfg.Entities.BufferSize, s.cfg.Entities.RedactAttributes, s.logger)
	s.entityPump.start()
}

// exporterShutdownBudget caps the final drain and the closing of the
// exporters. Past it, whatever is still queued is lost either way. It
// is a variable so a test can shorten it.
//
// Five seconds, because a container runtime kills the agent ten seconds
// after the stop signal: measured, a collector that did not answer held
// the stop for 10.6 s, and the kill turned a clean stop into a failed
// unit.
var exporterShutdownBudget = 5 * time.Second

// boundFlushContext limits the final flush to exporterShutdownBudget,
// whatever longer deadline the caller allows.
func boundFlushContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if deadline, hasDeadline := ctx.Deadline(); !hasDeadline || time.Until(deadline) > exporterShutdownBudget {
		return context.WithTimeout(ctx, exporterShutdownBudget)
	}
	return ctx, func() {}
}

// logsShutdownFlushBudget is the fixed share of the stop budget the logs
// hand-off to the disk queue may use.
const logsShutdownFlushBudget = time.Second

// flushLogsToQueue stops what feeds and replays the logs pipeline, then
// shuts the pipeline down with the exporter in stopping mode: a backend that
// is down or unproven is not tried, so the SDK's pending batch is written to
// the queue and replayed at the next boot. A no-op without the queue; the
// ordinary drain below then handles the pipeline.
func (s *OTLPSyncStrategy) flushLogsToQueue() {
	if s.logs == nil || s.logExporter == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), logsShutdownFlushBudget)
	defer cancel()
	if s.logsReplayer != nil {
		s.logsReplayer.stop()
		s.logsReplayer = nil
	}
	if s.logsPump != nil {
		s.logsPump.stop(ctx)
		s.logsPump = nil
	}
	before, _ := s.logsQueue.pending()
	lostBefore := s.logExporter.lostRecords.Load()
	s.logExporter.beginShutdown(logsShutdownFlushBudget)
	err := s.logs.shutdown(ctx)
	after, _ := s.logsQueue.pending()
	reportLogsHandoff(s.logger, after-before, s.logExporter.lostRecords.Load()-lostBefore, err)
	s.logs = nil
}

// reportLogsHandoff says what became of the logs held in memory at stop.
// The SDK reports its own deadline when the stop budget ends even though the
// exporter already wrote everything to the queue, so that error alone is not
// a loss: only records that could not be written are.
func reportLogsHandoff(log *logger.ModuleLogger, kept int, lost int64, err error) {
	if log == nil {
		return
	}
	if lost > 0 {
		log.Warn().Err(err).Int64("records_lost", lost).Int("records_kept", kept).
			Msg("OTLP logs hand-off to the disk queue failed; some log records are lost")
		return
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		log.Warn().Err(err).Int("records_kept", kept).Msg("OTLP logs pipeline shutdown failed")
		return
	}
	if kept > 0 {
		log.Info().Int("records", kept).Msgf("%d log records kept on disk for the next start", kept)
	}
}

func (s *OTLPSyncStrategy) Shutdown(ctx context.Context) error {
	s.startMu.Lock()
	defer s.startMu.Unlock()

	if s.shutdown {
		return nil
	}
	s.shutdown = true
	s.started = false
	agentstate.ClearOutputQueueReader(strategyName, s)

	// First of all, before anything slower can spend the stop budget: hand
	// the log records still held in memory to the disk queue.
	s.flushLogsToQueue()
	s.stopWireQueues()

	// Stop the periodic ticker and wait for the goroutine to exit. We
	// do this BEFORE the final push to avoid a race where both the
	// timer-driven push and the shutdown-driven push overlap on the
	// same exporter.
	if s.pushTicker != nil {
		s.pushTicker.Stop()
		close(s.pushDone)
		// A collector that drops packets rather than refusing them
		// leaves an export in flight until its own timeout, a minute by
		// default. Waiting for that spends the whole stop budget the
		// service manager gives the agent, on a batch that is about to
		// fail anyway. The drain below gets its own bounded attempt.
		if s.pushCancel != nil {
			s.pushCancel()
		}
		s.pushWG.Wait()
	}

	// Stop the memory limiter poller. Safe even if start() was never
	// called (stop becomes a no-op via the once-guard).
	if s.memLimiter != nil {
		s.memLimiter.stop()
	}

	// Stop the checkpointer — performs a final synchronous save so
	// graceful shutdown preserves the latest state. Same once-guard
	// pattern as memLimiter.
	if s.chkpt != nil {
		s.chkpt.stop()
	}

	// Stop entity emission: cancel the Detector (producer) and wait, then
	// stop the pump (consumer). Producer-before-consumer so no event is
	// published after the channel subscription is gone.
	if s.entityDetectorCancel != nil {
		s.entityDetectorCancel()
		s.entityDetectorWG.Wait()
	}
	// Unregister the strategy-owned sources so a strategy restart does not
	// duplicate them and a stopped strategy stops heartbeating (audit D4).
	for _, unreg := range s.entitySourceUnregisters {
		unreg()
	}
	s.entitySourceUnregisters = nil
	if s.entityPump != nil {
		s.entityPump.stop(ctx)
	}

	if s.logsReplayer != nil {
		s.logsReplayer.stop()
		s.logsReplayer = nil
	}

	// Stop the logs pump and unsubscribe from agentstate. The
	// LoggerProvider's Shutdown (called below via s.logs.shutdown)
	// drains the BatchProcessor, so any records still queued in the
	// SDK will be flushed before the gRPC connection closes.
	if s.logsPump != nil {
		s.logsPump.stop(ctx)
	}

	// Stop the span relay: cancels the drain goroutine, unsubscribes from
	// agentstate, flushes the pending batch best-effort, and closes its
	// own transport (independent of s.exporters).
	if s.spansRelay != nil {
		s.spansRelay.stop(ctx)
	}
	if s.logsRelay != nil {
		s.logsRelay.stop(ctx)
	}
	if s.metricsRelay != nil {
		s.metricsRelay.stop(ctx)
	}

	if s.exporters == nil {
		return nil
	}

	// A last push to a collector that is not answering is worth a few
	// seconds, not the whole stop budget: the caller's deadline is the
	// time the service manager gives the entire agent, and spending it
	// here is what made systemctl stop take the best part of a minute.
	backendDown := s.metricsHealth.backendDown(s.cfg.Metrics.Interval)
	ctx, cancel := boundFlushContext(ctx)
	defer cancel()
	if backendDown {
		// A collector known to be down is not tried again: closing the
		// exporters gets the same short bound the logs hand-off uses.
		var cancelShort context.CancelFunc
		ctx, cancelShort = context.WithTimeout(ctx, logsShutdownFlushBudget)
		defer cancelShort()
	}
	seriesBefore := s.store.size()

	// Drain — final push of whatever sits in the store. Failures here
	// are best-effort: we still want to close the exporters even if
	// the last push fails (collector down, etc.).
	if s.exporters.metric != nil && s.cfg.Metrics.Enabled && (!backendDown || s.metricsChan != nil) {
		s.pushDrain(ctx)
	}

	// Drain the log pipeline before shutting down the gRPC exporter.
	// The provider.Shutdown call flushes any queued records via the
	// BatchProcessor, then shuts down the underlying exporter — so
	// the subsequent exporters.shutdown will see an already-closed
	// log exporter (its second Shutdown is a no-op per SDK semantics).
	if s.logs != nil {
		if err := s.logs.shutdown(ctx); err != nil {
			s.logger.Warn().Err(err).Msg("OTLP logs pipeline shutdown failed")
		}
	}

	// Same drain pattern for traces: provider.Shutdown flushes the
	// BatchSpanProcessor before closing the underlying exporter.
	if s.traces != nil {
		if err := s.traces.shutdown(ctx); err != nil {
			s.logger.Warn().Err(err).Msg("OTLP traces pipeline shutdown failed")
		}
	}

	err := s.exporters.shutdown(ctx)
	if err = reportMetricsFinalFlush(s.logger, backendDown, seriesBefore, s.store.size(), exporterShutdownBudget, ctx.Err(), err); err != nil {
		return err
	}
	if backendDown {
		return nil
	}

	s.logger.Info().Int("series_in_store", s.store.size()).Msg("OTLP strategy shut down cleanly")
	return nil
}

// Config returns the parsed configuration. Read-only access for
// upcoming Phase 3 integration code that needs to know intervals,
// resource attrs, etc.
func (s *OTLPSyncStrategy) Config() Config {
	return s.cfg
}

// relayEnricher builds the shared insert-if-absent enricher for BOTH relays,
// once per strategy. Relay identity for the telemetry.relay.* set (#698) is
// sourced from the host identity (gopsutil), NOT the operator-overridable
// Resource, so relay.host.id is char-identical to this agent's host entity
// identity; instance.id is the agent's service.instance.id. A transient
// host-info failure yields an empty host.id and the relay set is simply
// omitted.
//
// The on/off switch comes from the relay-level `relay.enrichment` key, which
// names what it actually governs. `signals.traces.relay_enrichment` is still
// honoured when the relay key is unset, because a host that turned it off there
// meant "do not enrich what I relay" and that intent survives the rename (#766).
func (s *OTLPSyncStrategy) relayEnricher() *relayEnricher {
	if s.enricher != nil {
		return s.enricher
	}
	var relayHostID, relayHostName string
	if hi, hiErr := common.GetHostIdentity(); hiErr == nil {
		relayHostID, relayHostName = hi.ID, hi.Name
	}
	s.enricher = buildRelayEnricher(s.cfg.Relay.Enrichment, s.cfg.Traces, s.globalTags, s.cfg.Resource.Environment, relayHostID, relayHostName, s.cfg.Resource.ServiceInstance)
	return s.enricher
}

// processUsername names the account the daemon runs under, for the operator
// message that explains why a rail is empty. Best effort: an unresolvable uid
// is reported as the number, which still tells the operator it is not root.
// dependsOnBlindMessage explains a dependency rail that can see sockets and
// name none of their owners.
//
// The privilege answer is only half of it, and telling it to an operator who
// already runs as root sends them to do what they are doing. Mapping a socket
// to its owner reads /proc/<pid>/fd; unreadable is one reason, ABSENT is
// another. A container that shares another's network namespace sees that
// namespace's whole socket table while its /proc holds only its own
// processes, so the owners do not exist in this agent's view at all and no
// privilege can conjure them. Reproduced on a real host: two containers
// sharing a network namespace, agent as root, every socket unattributable.
func dependsOnBlindMessage(euid int) string {
	const common = "depends_on is enabled but this agent cannot attribute any socket to its owning process; " +
		"mapping a socket to its owner reads /proc/<pid>/fd. "

	if euid == 0 {
		return common +
			"This agent already runs as root, so privileges are not the cause: the owning processes are not " +
			"visible to it at all. That is what a shared network namespace looks like from inside a container — " +
			"the socket table belongs to the namespace, the processes belong to their own. " +
			"Run the agent in the same PID namespace as the processes it should attribute, or leave " +
			"entities.depends_on_enabled off; no dependency edge can be produced as it stands."
	}
	return common +
		"/proc/<pid>/fd is owner-only, so a daemon running as another user sees every other service's " +
		"connections with no owner. No dependency edge can be produced for services owned by another user. " +
		"Run the agent as root for this rail, or leave entities.depends_on_enabled off."
}

func processUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return strconv.Itoa(os.Getuid())
}

// ForgetProbes drops the stored values of probes that stopped running,
// so the next push no longer exports them.
func (s *OTLPSyncStrategy) ForgetProbes(probeNames []string) {
	s.store.forgetProbes(probeNames)
}

// startMetricsQueue keeps the metric pushes the backend did not take on disk
// and replays them, in order, when it answers again. A push is a request of
// the SDK exporter; the queue stores it as built, so replayed points keep
// their own start and end times and the store, which only feeds new pushes,
// is neither read nor written by a replay.
func (s *OTLPSyncStrategy) startMetricsQueue() {
	path := s.cfg.Persistence.metricsQueuePath()
	if path == "" || !s.cfg.Metrics.Enabled || s.exporters.metric == nil {
		return
	}
	q := newWireQueue(metricsQueueKind, path, s.cfg.Persistence.MetricsQueueMaxBytes, s.logger)
	q.setMaxAge(s.cfg.Persistence.MetricsQueueMaxAge)
	q.announce()
	ch := newWireChannel("metrics", q, true, false, s.logger)
	if window := 3 * s.cfg.Metrics.Interval; window > ch.recentSuccess {
		ch.recentSuccess = window
	}
	ch.hints = s.exporters.sink("metrics")
	s.exporters.metric = newPersistentMetricExporter(s.exporters.metric, ch)
	s.metricsChan = ch
	s.metricsReplayer = s.startWireReplayer(ch)
}

// startTracesQueue is startMetricsQueue for the span export.
func (s *OTLPSyncStrategy) startTracesQueue() {
	path := s.cfg.Persistence.tracesQueuePath()
	if path == "" || !s.cfg.Traces.Enabled || s.exporters.trace == nil {
		return
	}
	q := newWireQueue(tracesQueueKind, path, s.cfg.Persistence.TracesQueueMaxBytes, s.logger)
	q.setMaxAge(s.cfg.Persistence.TracesQueueMaxAge)
	q.announce()
	ch := newWireChannel("traces", q, false, true, s.logger)
	ch.hints = s.exporters.sink("traces")
	s.spanExporter = newPersistentSpanExporter(s.exporters.trace, ch)
	s.tracesChan = ch
	s.tracesReplayer = s.startWireReplayer(ch)
}

// startLogsRelayQueue keeps the relayed log batches the backend did not take
// on disk, in a queue of their own next to the logs dead-letter queue, and
// replays them in order through the relay's own forwarder. It is sized and
// aged by the logs queue settings.
func (s *OTLPSyncStrategy) startLogsRelayQueue(relay *logsRelay) {
	q := newWireQueue(logsRelayQueueKind, s.cfg.Persistence.logsQueuePath(), s.cfg.Persistence.LogsQueueMaxBytes, s.logger)
	q.setMaxAge(s.cfg.Persistence.LogsQueueMaxAge)
	q.announce()
	ch := newWireChannel("logs_relay", q, false, false, s.logger)
	ch.successKey = "otlp/logs"
	ch.replaySend = relay.replay
	relay.queue = ch
	s.logsRelayChan = ch
	s.logsRelayReplayer = s.startWireReplayer(ch)
}

// startWireReplayer starts the retry clock of one queue and replays what the
// previous run left behind.
func (s *OTLPSyncStrategy) startWireReplayer(ch *wireChannel) *wireReplayer {
	rp := newWireReplayer(ch, s.logger)
	rp.guard = newHeadGuard(replayExportTimeout, replayTimeoutCap(s.cfg.Timeout))
	ch.setOnRecovered(func() { _, _ = rp.replay() })
	ch.setOnQueued(rp.kick)
	rp.start()
	go func() { _, _ = rp.replay() }()
	return rp
}

// stopWireQueues ends the replay of the metrics and traces queues and tells
// their exporters to stop trying a backend that is down or unproven: what is
// exported from here on goes to disk and is replayed at the next start.
func (s *OTLPSyncStrategy) stopWireQueues() {
	for _, side := range []struct {
		ch *wireChannel
		rp **wireReplayer
	}{{s.metricsChan, &s.metricsReplayer}, {s.tracesChan, &s.tracesReplayer}, {s.logsRelayChan, &s.logsRelayReplayer}} {
		if side.ch == nil {
			continue
		}
		if *side.rp != nil {
			(*side.rp).stop()
			*side.rp = nil
		}
		side.ch.beginShutdown(logsShutdownFlushBudget)
	}
}
