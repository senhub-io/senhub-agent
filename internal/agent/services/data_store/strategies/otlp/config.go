// Package otlp implements the OTLP export strategy for SenHub Agent.
//
// The strategy ships metrics (sourced from the same MetricCache as the
// Prometheus exposition, resolved through the neutral otelmapper package)
// and logs (sourced from a pub/sub log channel populated by syslog and
// event probes) over OTLP to any conformant OTLP receiver — an OTel
// collector or an OTLP-native backend.
//
// The transport is selectable via `protocol: grpc | http`, mirroring
// the two transports defined by the OpenTelemetry protocol spec. gRPC
// is the default. See client.go for the exporter wiring.
//
// Phase 1 (this commit) only wires up configuration parsing, the gRPC
// exporter clients, and the strategy lifecycle. Metrics export lands in
// Phase 2; logs export in Phase 3.
package otlp

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/governance"
	"senhub-agent.go/internal/agent/services/instanceid"
)

// Default values mirror the OTel SDK defaults wherever one exists, so an
// operator who provides only `endpoint` gets behavior identical to the
// official collector. Where the SDK has no default (signal interval, log
// buffer size), we pick conservative values.
const (
	// No default endpoint on purpose: silently shipping metrics/logs to
	// localhost when an operator forgets to set `endpoint:` is a much
	// worse failure mode than refusing to start. Always require it.
	DefaultCompression = "gzip"
	// DefaultProtocol is the OTLP transport. The OTel spec defines two:
	// "grpc" (OTLP/gRPC) and "http" (OTLP/HTTP protobuf). "grpc" is the
	// historical — and pre-0.2.x only — behaviour, kept as the default
	// so existing deployments are unchanged. "http" is used to push to
	// any OTLP/HTTP receiver directly (e.g. a backend that ingests
	// OTLP/HTTP on its native /opentelemetry endpoints).
	DefaultProtocol = "grpc"
	// DefaultTimeout bounds a single OTLP export call. The OTel SDK uses
	// it as the gRPC context deadline. 60 s is generous enough to absorb
	// batches of 1000+ datapoints from the larger probes (IBM i with
	// its 29 collectors produced batches of ~2000 datapoints during
	// 0.1.93-beta validation; the previous 10 s default timed out
	// consistently, silently grew the export buffer cumulatively, and
	// looked like a probe stall from the operator perspective). Keep
	// it ≤ probe interval so a misconfigured endpoint surfaces quickly
	// without piling more datapoints on the buffer.
	DefaultTimeout            = 60 * time.Second
	DefaultMetricsInterval    = 30 * time.Second
	DefaultMetricsTemporality = "cumulative"
	DefaultLogsBatchSize      = 1000
	DefaultLogsBatchTimeout   = 5 * time.Second
	DefaultLogsBufferSize     = 10000
	DefaultEntitiesInterval   = 60 * time.Second
	DefaultEntitiesBufferSize = 256
	DefaultDependsOnDebounce  = 3
	// DefaultMaxStoreSize caps the OTLP strategy's metric-store
	// cardinality. 50 000 distinct series is comfortable for typical
	// SenHub agent profiles (host + 1-3 vendor probes ≈ 1-5 k series);
	// the cap fires for runaway-cardinality bugs (e.g. a probe emitting
	// per-request unique IDs as labels) before they OOM the agent.
	// Operators expecting >50 k series should bump this in YAML.
	DefaultMaxStoreSize = 50000

	// DefaultMaxActiveSeriesPerProbe is the per-probe cardinality
	// budget. Each probe instance (matched by probe_name) gets at most
	// this many distinct series before the limiter drops new ones with
	// `reason="probe_cardinality"`. Default 10 000 matches a heavy
	// vendor probe (IBM i ≈ 2k series, NetScaler with many vservers
	// ≈ 5k, headroom for spikes). 0 disables the per-probe budget
	// and falls back to MaxStoreSize alone.
	DefaultMaxActiveSeriesPerProbe = 10000

	// DefaultStalenessTTL is how long a stored series may go without a
	// new datapoint before the store evicts it instead of re-exporting
	// it with fresh timestamps forever (#308 zombie series: a probe
	// removed from config or denied by license left its checkpoint-
	// restored series exporting indefinitely, indistinguishable from
	// live data downstream). 10 minutes covers the slowest shipping
	// probe cadences (ibmi 120s, snmp topology sweeps) with margin.
	// 0 disables staleness eviction.
	DefaultStalenessTTL = 10 * time.Minute

	// DefaultKeepaliveInterval is how long a gauge its probe still
	// vouches for may go without an exported point before its current
	// value is exported again. It stays under the five-minute lookback
	// Prometheus and VictoriaMetrics apply by default, so a probe that
	// runs less often stays visible between two runs. 0 exports each
	// measurement once.
	DefaultKeepaliveInterval = 4 * time.Minute

	// Memory-limiter defaults. Soft and hard limits are measured
	// against runtime.MemStats.HeapAlloc (Go heap currently allocated,
	// not RSS — see memory_limiter.go for the rationale). The
	// soft/hard split mirrors the OTel Collector memory_limiter
	// processor's `limit_mib` / `spike_limit_mib` pair: soft refuses
	// new series, hard refuses everything and forces a GC. Operators
	// can disable each independently by setting it to 0.
	DefaultMemoryLimitSoftMiB     = 200
	DefaultMemoryLimitHardMiB     = 400
	DefaultMemoryLimitCheckPeriod = 5 * time.Second

	// Persistence defaults. The LWW store is checkpointed to disk every
	// CheckpointInterval when `persistence.path` is set (opt-in, for
	// back-compat). The logs dead-letter queue is on by default, in the
	// agent state directory.
	DefaultPersistenceInterval = 30 * time.Second

	// DefaultLogsQueueMaxAge is how long a failed log batch waits on disk
	// before the sweep drops it. The metrics and traces queues keep their
	// requests as long for the same reason: a day is what an outage the
	// operator has not yet noticed can last over a weekend night.
	DefaultLogsQueueMaxAge    = 24 * time.Hour
	DefaultMetricsQueueMaxAge = 24 * time.Hour
	DefaultTracesQueueMaxAge  = 24 * time.Hour

	// defaultLogsQueueSubdir is the directory, under the state directory,
	// that holds the queue when persistence.path is not set.
	defaultLogsQueueSubdir = "otlp-queue"

	// DefaultMaxConcurrentExports controls how many OTLP gRPC Export
	// calls can fire in parallel during one push cycle when the
	// strategy splits a large snapshot into per-probe sub-batches.
	// 4 is the sweet spot for the typical "1-5 probes × few-k series"
	// profile — splits the work but doesn't fan out so wide that
	// gRPC connection-level contention overwhelms otelcol-side
	// receivers. Set to 1 to disable splitting (back-compat single
	// gRPC Export per cycle, exactly as 0.1.93-beta pre-tier-2d).
	// Larger fleets can bump.
	DefaultMaxConcurrentExports = 4

	// SplitBatchThreshold gates the parallel-export path. Below this
	// many resolved records, splitting is pure overhead — encoding a
	// dozen series in a single batch is faster than spinning up 4
	// goroutines + 4 protobuf encoders. Above the threshold, the
	// per-probe split pays for itself.
	SplitBatchThreshold       = 100
	DefaultTracesBatchSize    = 512
	DefaultTracesBatchTimeout = 5 * time.Second
	DefaultTracesBufferSize   = 2048
	DefaultTracesSampleRatio  = 1.0
	DefaultRetryInitial       = 5 * time.Second
	DefaultRetryMax           = 30 * time.Second
	DefaultRetryMaxElapsed    = 1 * time.Minute
	DefaultServiceName        = "senhub-agent"
	DefaultLegacyAttributes   = true
)

// TLSConfig mirrors the relevant subset of crypto/tls + grpc credentials
// options. Empty fields fall back to system defaults / SDK defaults.
type TLSConfig struct {
	Enabled            bool   // default true; explicitly set false for plaintext localhost
	InsecureSkipVerify bool   // default false; opt-in for self-signed certs in test
	CAFile             string // path to PEM CA bundle for verifying the server
	CertFile           string // path to client cert (mTLS) — optional
	KeyFile            string // path to client key  (mTLS) — optional
}

// RetryConfig mirrors the OTLP SDK retry block one-to-one. The SDK accepts
// `false` on Enabled to skip retries; we surface the same knob.
type RetryConfig struct {
	Enabled         bool
	InitialInterval time.Duration
	MaxInterval     time.Duration
	MaxElapsedTime  time.Duration
}

// SignalTransport holds the per-signal transport overrides. Each
// signal block (metrics/logs/traces) can override the root endpoint,
// headers, and TLS — matching the OTel SDK convention of
// OTEL_EXPORTER_OTLP_{METRICS,LOGS,TRACES}_ENDPOINT (etc.) taking
// precedence over OTEL_EXPORTER_OTLP_ENDPOINT.
//
// All fields are optional. When a field is zero/empty/nil, the signal
// inherits the corresponding root-level value. Headers replace (not
// merge with) root headers when set — mirrors SDK semantics where
// OTEL_EXPORTER_OTLP_METRICS_HEADERS fully overrides
// OTEL_EXPORTER_OTLP_HEADERS rather than being unioned.
type SignalTransport struct {
	Endpoint string
	Headers  map[string]string
	// TLS is a pointer so we can distinguish "not set, inherit root"
	// (nil) from "explicit zero value" (e.g., TLS disabled at signal
	// level even when root has it enabled).
	TLS *TLSConfig
}

// MetricsSignal holds metrics-specific knobs.
type MetricsSignal struct {
	SignalTransport
	Enabled     bool
	Interval    time.Duration
	Temporality string // "cumulative" | "delta"
}

// LogsSignal holds logs-specific knobs.
type LogsSignal struct {
	SignalTransport
	Enabled      bool
	BatchSize    int
	BatchTimeout time.Duration
	BufferSize   int // bounded queue; drop-oldest beyond this
	// MaxExportBytes bounds one export's estimated size; larger batches
	// are cut between records. 0 selects DefaultLogsMaxExportBytes.
	MaxExportBytes int
}

// EntitiesSignal holds entity-event emission knobs. Entity events are
// carried on the OTLP log signal (they are log records), so this signal
// reuses the log exporter/transport — it has no endpoint/batch knobs of its
// own. Disabled by default: emitting entity events is a deliberate opt-in
// for an entity-aware backend, not something to switch on for every logs
// consumer.
type EntitiesSignal struct {
	Enabled bool
	// Interval is the heartbeat cadence: every entity/relation is re-emitted
	// each interval (at-least-once, idempotent) and the interval travels on
	// each event as the consumer's liveness backstop.
	Interval   time.Duration
	BufferSize int
	// DependsOnDebounce is how many consecutive scrapes a peer endpoint must
	// persist before its outbound depends_on edge is emitted — the line between
	// a durable dependency and ephemeral flow. The effective latency to surface
	// a dependency is DependsOnDebounce x Interval, so lowering it trades
	// durability for responsiveness. Must be >= 1.
	DependsOnDebounce int
	// DependsOnEnabled gates the outbound dependency source (hostdep). Off by
	// default — mapping a host's outbound connections can be privacy-sensitive,
	// so it is opt-in (#213).
	DependsOnEnabled bool
	// DependsOnExcludeCIDRs drops dependency flows whose peer address falls in
	// any of these ranges (operator privacy filter).
	DependsOnExcludeCIDRs []*net.IPNet
	// RedactAttributes is the set of descriptive attribute keys DROPPED from
	// every entity event before encoding (operator privacy filter, #682).
	// Drop, not mask: entity.state is a full state, so a dropped key simply
	// never appears on the wire — a literal placeholder would poison the
	// graph with a fake shared value. Applies to Entity.Attributes only;
	// identity keys are refused at parse time and relationship descriptors
	// are untouched. Empty by default (all attributes ship).
	RedactAttributes map[string]struct{}
	// Governance is the operator metadata stamped on this host's entity
	// (owner/criticality/location/lifecycle/labels). Empty by default.
	Governance governance.Governance
}

// TracesSignal holds traces-specific knobs. Disabled by default — the
// agent does not auto-instrument itself yet; this block is plumbing
// for explicit span emission by future code or third-party libraries
// that resolve via otel.GetTracerProvider().
type TracesSignal struct {
	SignalTransport
	Enabled      bool
	BatchSize    int
	BatchTimeout time.Duration
	BufferSize   int
	// SampleRatio is the head sampling ratio (0.0 = drop all, 1.0 =
	// keep all). Applied via sdktrace.ParentBased(TraceIDRatioBased).
	SampleRatio float64
	// RelayEnrichment inserts the agent's tenancy context (tenant/site/
	// deployment.environment, insert-if-absent, from global_tags) onto
	// RELAYED spans so third-party app traces join the agent's own infra
	// telemetry in the backend (#294). Standard / operator keys only — no
	// product-namespaced attributes (a relayed-by marker is deferred to
	// #698). Default true; set false for a verbatim pass-through relay.
	// Never overwrites the emitting app's own identity attributes.
	RelayEnrichment bool
	// RelayTenantOverrides swap the default insert-if-absent tag set for
	// relayed spans whose Resource matches a rule — the shared-gateway case
	// where one agent relays traffic for several end-clients.
	RelayTenantOverrides []TraceTenantOverride
}

// TraceTenantOverride assigns a tag set to relayed spans whose Resource
// attribute MatchKey equals MatchValue (e.g. service.namespace = "client-b").
// The tags are inserted only when the emitter didn't set the key.
type TraceTenantOverride struct {
	MatchKey   string
	MatchValue string
	Tags       map[string]string
}

// ResourceConfig holds the OTel Resource attributes attached to every
// emitted record. service.name and service.instance.id default from the
// agent identity if not set.
type ResourceConfig struct {
	ServiceName     string
	ServiceInstance string
	Environment     string
	// Extra holds free-form additional resource attributes (any keys the
	// operator wants to attach beyond the well-known ones).
	Extra map[string]string
}

// Config is the fully-parsed, validated configuration for the OTLP strategy.
// Populated by ParseConfig; consumed by the strategy and exporter wiring.
// RelayConfig groups the settings that govern telemetry the agent RELAYS —
// what an application pushed into the otlp_receiver and the agent forwards —
// as opposed to telemetry the agent produces itself.
//
// It exists because the enrichment switch was introduced under
// signals.traces.relay_enrichment, back when only traces were relayed. Logs and
// metrics were added to the same contract later, so that key silently governs
// all three: turning it off "for traces" turned it off for everything (#766).
// A setting whose name names one signal must not decide three.
type RelayConfig struct {
	// Enrichment inserts the agent's tenancy context (tenant, site,
	// deployment.environment) and the telemetry.relay.* identity onto relayed
	// telemetry, insert-if-absent, never overwriting the sender's own
	// identity. Default true; set false for a verbatim pass-through relay.
	Enrichment bool
	// enrichmentSet records whether the operator stated a value here, so the
	// deprecated signals.traces.relay_enrichment only applies when they did
	// not.
	enrichmentSet bool
}

type Config struct {
	Endpoint string
	// Relay governs telemetry the agent forwards on behalf of an application.
	Relay RelayConfig
	// FallbackEndpoints are standby OTLP ingresses tried in order when the
	// primary Endpoint is failing (#217 resilience layer 2). Empty = no
	// failover (single endpoint). The agent prefers the primary and falls
	// back on a failed export, returning to the primary automatically once
	// it recovers (a per-endpoint cooldown avoids re-probing a dead one
	// every cycle).
	FallbackEndpoints []string
	// FailoverCooldown overrides how long a failed endpoint is skipped;
	// zero keeps the default. Not read from the configuration file: tests
	// shorten it so a failover round trip fits in a fraction of a second.
	FailoverCooldown time.Duration
	// Protocol selects the OTLP transport: "grpc" (default) or "http",
	// the two transports defined by the OTel protocol spec. It applies
	// to all three signals — a per-signal override is not supported
	// because mixing transports against one endpoint is a
	// configuration mistake far more often than an intent.
	Protocol string
	// URLPathPrefix is prepended to the standard OTLP/HTTP signal paths
	// (/v1/metrics, /v1/logs, /v1/traces) when Protocol is "http". Empty
	// means the standard paths, which is what a collector serves.
	//
	// It exists for backends that expose OTLP under a base path rather
	// than at the root — Dynatrace serves it at /api/v2/otlp — because
	// the endpoint field is a host:port and cannot carry a path (#823).
	// Meaningless over gRPC, where the "path" is the service method, so
	// it is rejected at parse time rather than silently ignored.
	URLPathPrefix string
	// IdleConnTimeout closes an idle HTTP connection after this long,
	// before an ingress load balancer resets it under us.
	//
	// The logs pipeline is sparse enough for its connection to sit idle
	// across a typical LB idle timeout, while the metrics pipeline pushes
	// every 30s and never idles — which is why rejected batches only ever
	// appeared on /v1/logs. Closing first turns a reset discovered
	// mid-request into a clean reconnect. 0 keeps the Go default (90s).
	// OTLP/HTTP only: gRPC keepalive is a different mechanism.
	IdleConnTimeout time.Duration
	Headers         map[string]string
	// Tenant is an ergonomic shortcut for the X-Scope-OrgID request header —
	// the de-facto multi-tenant routing key across Mimir/Loki/Tempo and
	// VictoriaMetrics (#240). It is applied to every signal. An explicit
	// X-Scope-OrgID in `headers:` wins (the field is a shortcut, not an
	// override). Independent of the license — ingest tenancy is an edge/auth
	// concern, not a paid-probe gate.
	Tenant      string
	TLS         TLSConfig
	Compression string
	Timeout     time.Duration
	Retry       RetryConfig
	Metrics     MetricsSignal
	Logs        LogsSignal
	Entities    EntitiesSignal
	Traces      TracesSignal
	Resource    ResourceConfig
	// MaxStoreSize bounds the OTLP strategy's in-memory metric store
	// (the last-writer-wins cache of every distinct series since the
	// last successful export). Once the store reaches this many series,
	// new series are dropped and `senhub.agent.otlp.dropped` is
	// incremented with `reason="store_cap"`. Existing series continue
	// to update normally — known series are preferred over admitting
	// unbounded new cardinality, which protects the agent from a probe
	// that goes rogue on a high-cardinality label (e.g. unique IDs as
	// tag values). 0 = unbounded (the historical default).
	MaxStoreSize int
	// MaxActiveSeriesPerProbe bounds the number of distinct series a
	// single probe instance (matched by probe_name) can register in the
	// store. When a probe hits its budget, new series are dropped with
	// `senhub.agent.otlp.dropped{reason="probe_cardinality"}` and
	// existing series keep updating. 0 = no per-probe budget; series
	// admission is then governed only by MaxStoreSize. Stacks on top
	// of MaxStoreSize — first whichever fires wins.
	MaxActiveSeriesPerProbe int
	// StalenessTTL evicts series that received no datapoint for this
	// long (see DefaultStalenessTTL). 0 disables eviction.
	StalenessTTL time.Duration
	// LegacyAttributes keeps the pre-contract point attributes (host, os,
	// platform, probe_name, probe_type) and a single scope. Turning it off
	// moves every one of them at once, since each renamed label is a new
	// series: on by default in the release that introduces it, off by
	// default once the dual-write window closes.
	LegacyAttributes bool
	// KeepaliveInterval re-exports a vouched gauge whose last exported
	// point is older than this (see DefaultKeepaliveInterval). 0
	// disables it.
	KeepaliveInterval time.Duration
	// MemoryLimit defines the circuit-breaker thresholds for the OTLP
	// strategy's metric store. A background poller reads Go heap
	// pressure every CheckInterval; when soft is hit, new series are
	// dropped (existing keep updating); when hard is hit, all writes
	// are dropped and a GC is forced to try to recover. 0 disables
	// each threshold independently.
	MemoryLimit MemoryLimitConfig
	// Persistence configures the optional on-disk LWW checkpoint that
	// the strategy writes periodically and restores at boot. When
	// disabled (Persistence.Path == ""), the strategy behaves exactly
	// as before — store lives entirely in memory.
	Persistence PersistenceConfig
	// MaxConcurrentExports caps how many OTLP gRPC Export calls fire
	// in parallel during one push cycle. When > 1 (default 4) and
	// the resolved record count exceeds SplitBatchThreshold, the
	// strategy partitions records by probe_name and dispatches each
	// partition to its own goroutine sharing the single gRPC client
	// (HTTP/2 multiplexes streams over one connection). Set to 1 to
	// disable the parallel path entirely (back-compat single-batch
	// export). Lower values mean fewer in-flight goroutines but
	// longer cycles; higher values mean more parallelism but more
	// chance of overwhelming the receiver.
	MaxConcurrentExports int
}

// PersistenceConfig opts into the on-disk LWW checkpoint. The agent
// writes the metric store snapshot to Path/snapshot.json every
// Interval and restores it at boot. Survives routine restarts,
// upgrades, OOM kills, and OS reboots — at the cost of one disk
// write per Interval. Atomic write via .tmp + rename.
type PersistenceConfig struct {
	// Enabled turns the logs dead-letter queue (and the checkpoint, when
	// Path is set) on or off. Default true.
	Enabled bool
	// Path is an explicit directory. Empty = no checkpoint, and the logs
	// queue lives under the agent state directory.
	Path     string
	Interval time.Duration // save cadence; falls back to default if 0
	// LogsQueueMaxAge drops queued batches older than this. 0 = no age
	// limit (only the byte cap applies).
	LogsQueueMaxAge time.Duration
	// LogsQueueMaxBytes caps the on-disk dead-letter queue for the logs
	// signal (#217). 0 = built-in default (128 MiB). Beyond it the oldest
	// batches are evicted (reason="logs_queue_full").
	LogsQueueMaxBytes int64

	// MetricsQueueEnabled and TracesQueueEnabled switch one signal's queue
	// off while the others stay on (SENHUB_METRIC_QUEUE, SENHUB_TRACE_QUEUE).
	// Default true; Enabled above is the master switch.
	MetricsQueueEnabled bool
	TracesQueueEnabled  bool
	// MetricsQueueMaxBytes caps the metrics request queue; 0 = built-in
	// default (256 MiB). Beyond it the oldest requests are evicted
	// (reason="metrics_queue_full").
	MetricsQueueMaxBytes int64
	// MetricsQueueMaxAge drops queued requests older than this; 0 = no age
	// limit (reason="metrics_dropped_by_age").
	MetricsQueueMaxAge time.Duration
	// TracesQueueMaxBytes caps the traces request queue; 0 = built-in
	// default (64 MiB), reason="traces_queue_full".
	TracesQueueMaxBytes int64
	// TracesQueueMaxAge is the traces counterpart, reason="traces_dropped_by_age".
	TracesQueueMaxAge time.Duration
}

// MemoryLimitConfig configures the OTLP strategy's heap pressure
// circuit breaker. Modelled on the OTel Collector memory_limiter
// processor (limit_mib + spike_limit_mib), but applied per-strategy
// rather than agent-wide because the OTLP metric store is the only
// unbounded heap consumer in the data path.
type MemoryLimitConfig struct {
	SoftMiB       int           // 0 disables
	HardMiB       int           // 0 disables
	CheckInterval time.Duration // poll cadence; falls back to default if 0
}

// ResolveEndpoint returns the endpoint to use for this signal: the
// signal-specific override when set, else the root endpoint.
func (t SignalTransport) ResolveEndpoint(rootEndpoint string) string {
	if t.Endpoint != "" {
		return t.Endpoint
	}
	return rootEndpoint
}

// ResolveHeaders returns the headers to use for this signal. When the
// signal sets its own headers, they FULLY replace the root headers
// (matches OTel SDK env-var semantics). Returns rootHeaders otherwise.
func (t SignalTransport) ResolveHeaders(rootHeaders map[string]string) map[string]string {
	if t.Headers != nil {
		return t.Headers
	}
	return rootHeaders
}

// xScopeOrgIDHeader is the de-facto multi-tenant routing header used across
// Mimir/Loki/Tempo and VictoriaMetrics. The `tenant` config field is sugar for
// it (#240).
const xScopeOrgIDHeader = "X-Scope-OrgID"

// validateHeaderValue rejects control characters (CR/LF and other <0x20 / 0x7f)
// that would break HTTP/gRPC header framing or allow header injection.
func validateHeaderValue(v string) error {
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("value contains a control character (0x%02x); it must be a plain header token", r)
		}
	}
	return nil
}

// withTenantHeader returns headers with X-Scope-OrgID set from tenant, unless an
// explicit header of that name (case-insensitive) is already present — the
// explicit header wins, the field is only a shortcut. The input map is never
// mutated (a signal may share the root headers map); a copy is returned when
// the header is added.
func withTenantHeader(headers map[string]string, tenant string) map[string]string {
	if tenant == "" {
		return headers
	}
	for k := range headers {
		if strings.EqualFold(k, xScopeOrgIDHeader) {
			return headers
		}
	}
	out := make(map[string]string, len(headers)+1)
	for k, v := range headers {
		out[k] = v
	}
	out[xScopeOrgIDHeader] = tenant
	return out
}

// ResolveTLS returns the TLS config to use for this signal. When the
// signal has its own TLS block (non-nil pointer), it fully overrides
// the root TLS. Returns rootTLS otherwise.
func (t SignalTransport) ResolveTLS(rootTLS TLSConfig) TLSConfig {
	if t.TLS != nil {
		return *t.TLS
	}
	return rootTLS
}

// defaultConfig returns a Config with all defaults applied.
func defaultConfig() Config {
	return Config{
		Headers: map[string]string{},
		TLS: TLSConfig{
			Enabled: true,
		},
		Protocol:    DefaultProtocol,
		Compression: DefaultCompression,
		Timeout:     DefaultTimeout,
		Retry: RetryConfig{
			Enabled:         true,
			InitialInterval: DefaultRetryInitial,
			MaxInterval:     DefaultRetryMax,
			MaxElapsedTime:  DefaultRetryMaxElapsed,
		},
		Metrics: MetricsSignal{
			Enabled:     true,
			Interval:    DefaultMetricsInterval,
			Temporality: DefaultMetricsTemporality,
		},
		Logs: LogsSignal{
			Enabled:      true,
			BatchSize:    DefaultLogsBatchSize,
			BatchTimeout: DefaultLogsBatchTimeout,
			BufferSize:   DefaultLogsBufferSize,

			MaxExportBytes: DefaultLogsMaxExportBytes,
		},
		Entities: EntitiesSignal{
			Enabled:           false,
			Interval:          DefaultEntitiesInterval,
			BufferSize:        DefaultEntitiesBufferSize,
			DependsOnDebounce: DefaultDependsOnDebounce,
		},
		Traces: TracesSignal{
			// RelayEnrichment default true — see parseSignals for the
			// explicit-false override (defaults are applied before parse).
			// Disabled by default — opt-in plumbing. Operators
			// enable explicitly when they want span export.
			Enabled:         false,
			BatchSize:       DefaultTracesBatchSize,
			BatchTimeout:    DefaultTracesBatchTimeout,
			BufferSize:      DefaultTracesBufferSize,
			SampleRatio:     DefaultTracesSampleRatio,
			RelayEnrichment: true,
		},
		Resource: ResourceConfig{
			ServiceName: DefaultServiceName,
			Extra:       map[string]string{},
		},
		MaxStoreSize:            DefaultMaxStoreSize,
		MaxActiveSeriesPerProbe: DefaultMaxActiveSeriesPerProbe,
		StalenessTTL:            DefaultStalenessTTL,
		LegacyAttributes:        DefaultLegacyAttributes,
		KeepaliveInterval:       DefaultKeepaliveInterval,
		MemoryLimit: MemoryLimitConfig{
			SoftMiB:       DefaultMemoryLimitSoftMiB,
			HardMiB:       DefaultMemoryLimitHardMiB,
			CheckInterval: DefaultMemoryLimitCheckPeriod,
		},
		Persistence: PersistenceConfig{
			Enabled:             true,
			Path:                "",
			Interval:            DefaultPersistenceInterval,
			LogsQueueMaxAge:     DefaultLogsQueueMaxAge,
			MetricsQueueEnabled: true,
			TracesQueueEnabled:  true,
			MetricsQueueMaxAge:  DefaultMetricsQueueMaxAge,
			TracesQueueMaxAge:   DefaultTracesQueueMaxAge,
		},
		MaxConcurrentExports: DefaultMaxConcurrentExports,
	}
}

// ParseConfig parses a StorageConfigParams map (raw YAML) into a typed
// Config and validates it. Returns the first error encountered.
func ParseConfig(params configuration.StorageConfigParams) (Config, error) {
	cfg := defaultConfig()

	var rootSchemeTLS *bool
	if v, ok := params["endpoint"].(string); ok && v != "" {
		v = expandEnv(v)
		hostPort, schemeTLS, err := splitEndpointScheme(v)
		if err != nil {
			return cfg, fmt.Errorf("endpoint: %w", err)
		}
		cfg.Endpoint = hostPort
		rootSchemeTLS = schemeTLS
	}

	var fallbackSchemes []fallbackEndpointScheme
	if raw, ok := params["fallback_endpoints"].([]interface{}); ok {
		for _, item := range raw {
			s, ok := item.(string)
			if !ok {
				return cfg, fmt.Errorf("fallback_endpoints entries must be strings")
			}
			s = expandEnv(strings.TrimSpace(s))
			if s == "" {
				continue
			}
			hostPort, schemeTLS, err := splitEndpointScheme(s)
			if err != nil {
				return cfg, fmt.Errorf("fallback_endpoints: %w", err)
			}
			if schemeTLS != nil {
				fallbackSchemes = append(fallbackSchemes, fallbackEndpointScheme{entry: s, tls: schemeTLS})
			}
			cfg.FallbackEndpoints = append(cfg.FallbackEndpoints, hostPort)
		}
	}

	if v, ok := params["protocol"].(string); ok && v != "" {
		cfg.Protocol = v
	}
	// `http/protobuf` is the value the OTel spec env var
	// (OTEL_EXPORTER_OTLP_PROTOCOL) uses; accept it as an alias and
	// normalize to the file-config-ergonomic `http`. `http/json` is
	// not supported — the SDK exporters we wire emit protobuf.
	if cfg.Protocol == "http/protobuf" {
		cfg.Protocol = "http"
	}
	switch cfg.Protocol {
	case "grpc", "http":
	default:
		return cfg, fmt.Errorf("protocol must be 'grpc' or 'http' (alias 'http/protobuf'), got %q", cfg.Protocol)
	}

	if v, ok := params["url_path_prefix"].(string); ok && v != "" {
		prefix := strings.TrimRight(v, "/")
		if !strings.HasPrefix(prefix, "/") {
			return cfg, fmt.Errorf("url_path_prefix must start with '/', got %q", v)
		}
		if cfg.Protocol != "http" {
			return cfg, fmt.Errorf("url_path_prefix requires protocol 'http' (the gRPC transport addresses services, not URL paths), got protocol %q", cfg.Protocol)
		}
		cfg.URLPathPrefix = prefix
	}

	if v, ok := params["idle_conn_timeout"]; ok {
		str, isStr := v.(string)
		if !isStr {
			return cfg, fmt.Errorf("idle_conn_timeout must be a duration string (e.g. \"45s\"), got %T", v)
		}
		d, err := time.ParseDuration(str)
		if err != nil {
			return cfg, fmt.Errorf("idle_conn_timeout: %w", err)
		}
		if d < 0 {
			return cfg, fmt.Errorf("idle_conn_timeout must be >= 0 (0 = Go default), got %s", d)
		}
		if d > 0 && cfg.Protocol != "http" {
			return cfg, fmt.Errorf("idle_conn_timeout requires protocol 'http' (gRPC connection keepalive is a separate mechanism), got protocol %q", cfg.Protocol)
		}
		cfg.IdleConnTimeout = d
	}

	if v, ok := params["compression"].(string); ok && v != "" {
		cfg.Compression = v
	}
	switch cfg.Compression {
	case "gzip", "none":
	default:
		return cfg, fmt.Errorf("compression must be 'gzip' or 'none', got %q", cfg.Compression)
	}

	if v, ok := params["timeout"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid timeout: %w", err)
		}
		cfg.Timeout = d
	}

	if v, ok := readInt(params["max_store_size"]); ok {
		if v < 0 {
			return cfg, fmt.Errorf("max_store_size must be >= 0 (0 = unbounded), got %d", v)
		}
		cfg.MaxStoreSize = v
	}

	if v, ok := readInt(params["max_active_series_per_probe"]); ok {
		if v < 0 {
			return cfg, fmt.Errorf("max_active_series_per_probe must be >= 0 (0 = unbounded), got %d", v)
		}
		cfg.MaxActiveSeriesPerProbe = v
	}

	if v, ok := params["legacy_attributes"].(bool); ok {
		cfg.LegacyAttributes = v
	}
	if raw, ok := params["staleness_ttl"]; ok {
		str, isStr := raw.(string)
		if !isStr {
			return cfg, fmt.Errorf("staleness_ttl must be a duration string (e.g. \"10m\"), got %T", raw)
		}
		d, err := time.ParseDuration(str)
		if err != nil {
			return cfg, fmt.Errorf("staleness_ttl: %w", err)
		}
		if d < 0 {
			return cfg, fmt.Errorf("staleness_ttl must be >= 0 (0 disables eviction), got %s", d)
		}
		cfg.StalenessTTL = d
	}

	if raw, ok := params["keepalive_interval"]; ok {
		str, isStr := raw.(string)
		if !isStr {
			return cfg, fmt.Errorf("keepalive_interval must be a duration string (e.g. \"4m\"), got %T", raw)
		}
		d, err := time.ParseDuration(str)
		if err != nil {
			return cfg, fmt.Errorf("keepalive_interval: %w", err)
		}
		if d < 0 {
			return cfg, fmt.Errorf("keepalive_interval must be >= 0 (0 disables the keepalive), got %s", d)
		}
		cfg.KeepaliveInterval = d
	}

	if err := parseMemoryLimit(params["memory_limit"], &cfg.MemoryLimit); err != nil {
		return cfg, fmt.Errorf("memory_limit: %w", err)
	}

	if err := parsePersistence(params["persistence"], &cfg.Persistence); err != nil {
		return cfg, fmt.Errorf("persistence: %w", err)
	}
	if err := applyLogQueueEnv(&cfg.Persistence); err != nil {
		return cfg, err
	}

	if v, ok := readInt(params["max_concurrent_exports"]); ok {
		if v < 1 {
			return cfg, fmt.Errorf("max_concurrent_exports must be >= 1 (1 = no parallelism), got %d", v)
		}
		if v > 64 {
			return cfg, fmt.Errorf("max_concurrent_exports must be <= 64 to bound goroutine fan-out, got %d", v)
		}
		cfg.MaxConcurrentExports = v
	}

	if hdrs := readStringMap(params["headers"]); hdrs != nil {
		// Expand ${env:VAR} references so bearer tokens / API keys can
		// be loaded from environment (systemd EnvironmentFile on Linux,
		// service env vars on Windows) instead of living in the config
		// file in plaintext. Same syntax as the OTel collector.
		cfg.Headers = expandEnvMap(hdrs)
	}

	// tenant / org_id: ergonomic shortcut for the X-Scope-OrgID header (#240).
	// Accept either key; `tenant` wins if both are set.
	if v, ok := params["tenant"].(string); ok && v != "" {
		cfg.Tenant = expandEnv(v)
	} else if v, ok := params["org_id"].(string); ok && v != "" {
		cfg.Tenant = expandEnv(v)
	}
	if cfg.Tenant != "" {
		if err := validateHeaderValue(cfg.Tenant); err != nil {
			return cfg, fmt.Errorf("tenant: %w", err)
		}
	}

	if err := parseTLS(params["tls"], &cfg.TLS); err != nil {
		return cfg, fmt.Errorf("tls: %w", err)
	}
	if rootSchemeTLS != nil {
		if tlsEnabledExplicit(params["tls"]) {
			if *rootSchemeTLS != cfg.TLS.Enabled {
				return cfg, fmt.Errorf("endpoint scheme implies TLS=%v but tls.enabled is %v; drop the scheme or set tls.enabled: %v", *rootSchemeTLS, cfg.TLS.Enabled, *rootSchemeTLS)
			}
		} else {
			cfg.TLS.Enabled = *rootSchemeTLS
		}
	}
	for _, fallback := range fallbackSchemes {
		if *fallback.tls != cfg.TLS.Enabled {
			return cfg, fmt.Errorf("fallback_endpoints entry %q: scheme implies TLS=%v but tls.enabled resolves to %v; drop the scheme or make them agree", fallback.entry, *fallback.tls, cfg.TLS.Enabled)
		}
	}
	if err := parseRetry(params["retry"], &cfg.Retry); err != nil {
		return cfg, fmt.Errorf("retry: %w", err)
	}
	if err := parseSignals(params["signals"], cfg.TLS.Enabled, &cfg.Metrics, &cfg.Logs, &cfg.Traces, &cfg.Entities); err != nil {
		return cfg, fmt.Errorf("signals: %w", err)
	}
	if err := parseRelay(params["relay"], &cfg.Relay); err != nil {
		return cfg, fmt.Errorf("relay: %w", err)
	}
	// Reconcile the relay-level switch with the deprecated per-signal one.
	// Must run AFTER both parses: the traces default is true, so reading it
	// before parseRelay would make "unset" indistinguishable from "on".
	cfg.Relay.Enrichment = resolveRelayEnrichment(cfg.Relay, cfg.Traces)
	if err := parseResource(params["resource"], &cfg.Resource); err != nil {
		return cfg, fmt.Errorf("resource: %w", err)
	}

	// Endpoint validation runs last so per-signal overrides can satisfy
	// the requirement when the root is omitted. The root endpoint is
	// only mandatory when at least one enabled signal lacks its own.
	if err := validateEndpoints(cfg); err != nil {
		return cfg, err
	}

	if err := validateAuthHeaders(cfg); err != nil {
		return cfg, err
	}

	return cfg, nil
}

// validateAuthHeaders fails fast when an operator EXPLICITLY sets an
// Authorization header that resolves to a blank or scheme-only value.
// A configured-but-empty bearer token is a silent-data-loss trap: the
// operator intends an authenticated export, the credential resolves to
// "" (e.g. an unset ${env:VAR} with no default), and the receiver
// rejects every batch — indistinguishable from a healthy sink until
// someone notices the data never arrived. Authentication stays OPTIONAL
// for unauthenticated local OTLP: the check only fires when the header
// is present, so omitting it entirely is still valid.
//
// Each enabled signal is checked against its RESOLVED headers (its own
// override, else the inherited root) so a blank root header only errors
// when a live signal actually relies on it.
func validateAuthHeaders(cfg Config) error {
	signals := []struct {
		name    string
		enabled bool
		headers map[string]string
	}{
		{"signals.metrics", cfg.Metrics.Enabled, cfg.Metrics.ResolveHeaders(cfg.Headers)},
		{"signals.logs", cfg.Logs.Enabled, cfg.Logs.ResolveHeaders(cfg.Headers)},
		{"signals.traces", cfg.Traces.Enabled, cfg.Traces.ResolveHeaders(cfg.Headers)},
	}
	for _, s := range signals {
		if !s.enabled {
			continue
		}
		if err := checkAuthHeader(s.headers, s.name); err != nil {
			return err
		}
	}
	return nil
}

// BlankCredentialError is the refusal of an Authorization header whose
// credential resolved to nothing. It is a type so a diagnostic can tell
// this case, which usually means a ${env:} variable missing from the
// shell running it, from every other configuration error.
type BlankCredentialError struct {
	Where  string
	Detail string
}

func (e *BlankCredentialError) Error() string { return e.Where + ": " + e.Detail }

// checkAuthHeader rejects a present-but-blank Authorization header. The
// name is matched case-insensitively (HTTP header names are), and an
// empty value or a bare auth scheme with no credential after it (e.g.
// "Bearer" or "Bearer   ", which is what "Bearer ${env:UNSET}" resolves
// to) is rejected. A real token — with or without a scheme — passes.
func checkAuthHeader(headers map[string]string, where string) error {
	for k, v := range headers {
		if !strings.EqualFold(k, "authorization") {
			continue
		}
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return &BlankCredentialError{Where: where, Detail: "Authorization header is set but empty — provide a token or remove the header for unauthenticated export"}
		}
		// A still-present ${...} means a ${file:}/${secret:} lookup failed with
		// no default and expandEnv kept the literal template. That value passes
		// checkAuthHeader's scheme check but every export then fails at runtime
		// with a 401, so fail fast here just like the env-backend blank case.
		// The literal is the config reference (not the resolved secret), so it
		// is safe to surface.
		if strings.Contains(trimmed, "${") {
			return fmt.Errorf("%s: Authorization header contains an unresolved reference %q — a ${env:}/${file:}/${secret:} lookup failed with no default", where, trimmed)
		}
		if fields := strings.Fields(trimmed); len(fields) == 1 {
			switch strings.ToLower(fields[0]) {
			case "bearer", "basic":
				return &BlankCredentialError{Where: where, Detail: fmt.Sprintf("Authorization header has scheme %q but no credential — the token resolved to empty (check ${env:}/${secret:}/${file:} references)", fields[0])}
			}
		}
	}
	return nil
}

// validateEndpoints ensures that every enabled signal has a reachable
// endpoint — either via its own SignalTransport.Endpoint or via the
// root cfg.Endpoint fallback.
func validateEndpoints(cfg Config) error {
	if cfg.Metrics.Enabled && cfg.Metrics.ResolveEndpoint(cfg.Endpoint) == "" {
		return fmt.Errorf("endpoint is required (root endpoint missing and signals.metrics.endpoint not set)")
	}
	if cfg.Logs.Enabled && cfg.Logs.ResolveEndpoint(cfg.Endpoint) == "" {
		return fmt.Errorf("endpoint is required (root endpoint missing and signals.logs.endpoint not set)")
	}
	if cfg.Traces.Enabled && cfg.Traces.ResolveEndpoint(cfg.Endpoint) == "" {
		return fmt.Errorf("endpoint is required (root endpoint missing and signals.traces.endpoint not set)")
	}
	return nil
}

func parseTLS(raw interface{}, out *TLSConfig) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	if v, ok := m["enabled"].(bool); ok {
		out.Enabled = v
	}
	if v, ok := m["insecure_skip_verify"].(bool); ok {
		out.InsecureSkipVerify = v
	}
	if v, ok := m["ca_file"].(string); ok {
		out.CAFile = v
	}
	if v, ok := m["cert_file"].(string); ok {
		out.CertFile = v
	}
	if v, ok := m["key_file"].(string); ok {
		out.KeyFile = v
	}
	if (out.CertFile == "") != (out.KeyFile == "") {
		return fmt.Errorf("cert_file and key_file must be set together (mTLS)")
	}
	return nil
}

func parseRetry(raw interface{}, out *RetryConfig) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	if v, ok := m["enabled"].(bool); ok {
		out.Enabled = v
	}
	if v, ok := m["initial_interval"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("initial_interval: %w", err)
		}
		out.InitialInterval = d
	}
	if v, ok := m["max_interval"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("max_interval: %w", err)
		}
		out.MaxInterval = d
	}
	if v, ok := m["max_elapsed_time"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("max_elapsed_time: %w", err)
		}
		out.MaxElapsedTime = d
	}
	return nil
}

func parsePersistence(raw interface{}, out *PersistenceConfig) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	// The "enabled" key is convenience sugar: enabled:false clears the
	// path even if set, enabled:true requires a path to be meaningful.
	if v, ok := m["enabled"].(bool); ok {
		out.Enabled = v
		if !v {
			// The file's master switch: every queue off. The environment
			// can still switch one signal back on.
			out.MetricsQueueEnabled, out.TracesQueueEnabled = false, false
		}
	}
	if v, ok := m["path"].(string); ok {
		out.Path = v
	}
	if v, ok := m["interval"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("interval: %w", err)
		}
		if d < time.Second {
			return fmt.Errorf("interval must be >= 1s, got %v", d)
		}
		out.Interval = d
	}
	if v, ok := readInt(m["logs_queue_max_bytes"]); ok {
		if v < 0 {
			return fmt.Errorf("logs_queue_max_bytes must be >= 0, got %d", v)
		}
		out.LogsQueueMaxBytes = int64(v)
	}
	if v, ok := m["logs_queue_max_age"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("logs_queue_max_age: %w", err)
		}
		if d < 0 {
			return fmt.Errorf("logs_queue_max_age must be >= 0 (0 = no age limit), got %v", d)
		}
		out.LogsQueueMaxAge = d
	}
	for _, q := range []struct {
		signal string
		bytes  *int64
		age    *time.Duration
	}{
		{"metrics", &out.MetricsQueueMaxBytes, &out.MetricsQueueMaxAge},
		{"traces", &out.TracesQueueMaxBytes, &out.TracesQueueMaxAge},
	} {
		if v, ok := readInt(m[q.signal+"_queue_max_bytes"]); ok {
			if v < 0 {
				return fmt.Errorf("%s_queue_max_bytes must be >= 0, got %d", q.signal, v)
			}
			*q.bytes = int64(v)
		}
		if v, ok := m[q.signal+"_queue_max_age"].(string); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s_queue_max_age: %w", q.signal, err)
			}
			if d < 0 {
				return fmt.Errorf("%s_queue_max_age must be >= 0 (0 = no age limit), got %v", q.signal, d)
			}
			*q.age = d
		}
	}
	return nil
}

// applyLogQueueEnv lets the environment override the file, as the other
// SENHUB_* output variables do.
func applyLogQueueEnv(out *PersistenceConfig) error {
	if v := strings.TrimSpace(os.Getenv("SENHUB_LOG_QUEUE")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("SENHUB_LOG_QUEUE must be true or false, got %q", v)
		}
		out.Enabled = b
	}
	if v := strings.TrimSpace(os.Getenv("SENHUB_LOG_QUEUE_RETENTION")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return fmt.Errorf("SENHUB_LOG_QUEUE_RETENTION must be a duration such as 24h, got %q", v)
		}
		out.LogsQueueMaxAge = d
	}
	if v := strings.TrimSpace(os.Getenv("SENHUB_LOG_QUEUE_MAX_BYTES")); v != "" {
		n, err := parseByteSize(v)
		if err != nil {
			return fmt.Errorf("SENHUB_LOG_QUEUE_MAX_BYTES: %w", err)
		}
		out.LogsQueueMaxBytes = n
	}
	return applyWireQueueEnv(out)
}

// applyWireQueueEnv reads SENHUB_METRIC_QUEUE* and SENHUB_TRACE_QUEUE*, the
// metrics and traces counterparts of the SENHUB_LOG_QUEUE* variables.
func applyWireQueueEnv(out *PersistenceConfig) error {
	for _, q := range []struct {
		prefix  string
		enabled *bool
		bytes   *int64
		age     *time.Duration
	}{
		{"SENHUB_METRIC_QUEUE", &out.MetricsQueueEnabled, &out.MetricsQueueMaxBytes, &out.MetricsQueueMaxAge},
		{"SENHUB_TRACE_QUEUE", &out.TracesQueueEnabled, &out.TracesQueueMaxBytes, &out.TracesQueueMaxAge},
	} {
		if v := strings.TrimSpace(os.Getenv(q.prefix)); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s must be true or false, got %q", q.prefix, v)
			}
			*q.enabled = b
		}
		if v := strings.TrimSpace(os.Getenv(q.prefix + "_RETENTION")); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 {
				return fmt.Errorf("%s_RETENTION must be a duration such as 24h, got %q", q.prefix, v)
			}
			*q.age = d
		}
		if v := strings.TrimSpace(os.Getenv(q.prefix + "_MAX_BYTES")); v != "" {
			n, err := parseByteSize(v)
			if err != nil {
				return fmt.Errorf("%s_MAX_BYTES: %w", q.prefix, err)
			}
			*q.bytes = n
		}
	}
	return nil
}

// parseByteSize reads a byte count: a plain number or one followed by
// K, M or G (optionally KB/KiB, ...), all binary multiples.
func parseByteSize(raw string) (int64, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, "IB")
	s = strings.TrimSuffix(s, "B")
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "K"):
		mult, s = 1<<10, strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		mult, s = 1<<20, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "G"):
		mult, s = 1<<30, strings.TrimSuffix(s, "G")
	}
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q is not a size (e.g. 134217728 or 128MiB)", raw)
	}
	return n * mult, nil
}

// logsQueuePath is where the logs dead-letter queue lives: the explicit
// persistence.path when set, else under the agent state directory.
// Empty means the queue is off.
func (p PersistenceConfig) logsQueuePath() string {
	if !p.Enabled {
		return ""
	}
	return p.queueBase()
}

// queueBase is the directory the queues live under. Each signal keeps its files in its own subdirectory.
func (p PersistenceConfig) queueBase() string {
	if p.Path != "" {
		return p.Path
	}
	return filepath.Join(instanceid.OwnStateDir(), defaultLogsQueueSubdir)
}

// anyQueue reports whether at least one queue is switched on.
func (p PersistenceConfig) anyQueue() bool {
	return p.logsQueuePath() != "" || p.metricsQueuePath() != "" || p.tracesQueuePath() != ""
}

// metricsQueuePath is where the metrics request queue lives; empty means off.
func (p PersistenceConfig) metricsQueuePath() string {
	if !p.MetricsQueueEnabled {
		return ""
	}
	return p.queueBase()
}

// tracesQueuePath is where the traces request queue lives; empty means off.
func (p PersistenceConfig) tracesQueuePath() string {
	if !p.TracesQueueEnabled {
		return ""
	}
	return p.queueBase()
}

func parseMemoryLimit(raw interface{}, out *MemoryLimitConfig) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	if v, ok := readInt(m["soft_mib"]); ok {
		if v < 0 {
			return fmt.Errorf("soft_mib must be >= 0 (0 = disabled), got %d", v)
		}
		out.SoftMiB = v
	}
	if v, ok := readInt(m["hard_mib"]); ok {
		if v < 0 {
			return fmt.Errorf("hard_mib must be >= 0 (0 = disabled), got %d", v)
		}
		out.HardMiB = v
	}
	if v, ok := m["check_interval"].(string); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("check_interval: %w", err)
		}
		if d <= 0 {
			return fmt.Errorf("check_interval must be > 0, got %v", d)
		}
		out.CheckInterval = d
	}
	if out.SoftMiB > 0 && out.HardMiB > 0 && out.SoftMiB >= out.HardMiB {
		return fmt.Errorf("soft_mib (%d) must be < hard_mib (%d)", out.SoftMiB, out.HardMiB)
	}
	return nil
}

func parseSignals(raw interface{}, rootTLS bool, metrics *MetricsSignal, logs *LogsSignal, traces *TracesSignal, entities *EntitiesSignal) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}

	if mm := readStringKeyedMap(m["metrics"]); mm != nil {
		if v, ok := mm["enabled"].(bool); ok {
			metrics.Enabled = v
		}
		if v, ok := mm["interval"].(string); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("metrics.interval: %w", err)
			}
			metrics.Interval = d
		}
		if v, ok := mm["temporality"].(string); ok && v != "" {
			switch v {
			case "cumulative", "delta":
				metrics.Temporality = v
			default:
				return fmt.Errorf("metrics.temporality must be 'cumulative' or 'delta', got %q", v)
			}
		}
		if err := parseSignalTransport("metrics", mm, rootTLS, &metrics.SignalTransport); err != nil {
			return err
		}
	}

	if lm := readStringKeyedMap(m["logs"]); lm != nil {
		if v, ok := lm["enabled"].(bool); ok {
			logs.Enabled = v
		}
		if v, ok := readInt(lm["batch_size"]); ok {
			logs.BatchSize = v
		}
		if v, ok := lm["batch_timeout"].(string); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("logs.batch_timeout: %w", err)
			}
			logs.BatchTimeout = d
		}
		if v, ok := readInt(lm["buffer_size"]); ok {
			logs.BufferSize = v
		}
		if v, ok := readInt(lm["max_export_bytes"]); ok {
			if v < 0 {
				return fmt.Errorf("logs.max_export_bytes must be >= 0, got %d", v)
			}
			logs.MaxExportBytes = v
		}
		if err := parseSignalTransport("logs", lm, rootTLS, &logs.SignalTransport); err != nil {
			return err
		}
	}

	if em := readStringKeyedMap(m["entities"]); em != nil {
		if v, ok := em["enabled"].(bool); ok {
			entities.Enabled = v
		}
		if v, ok := em["interval"].(string); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("entities.interval: %w", err)
			}
			entities.Interval = d
		}
		if v, ok := readInt(em["buffer_size"]); ok {
			entities.BufferSize = v
		}
		if v, ok := readInt(em["depends_on_debounce"]); ok {
			if v < 1 {
				return fmt.Errorf("entities.depends_on_debounce must be >= 1, got %d", v)
			}
			entities.DependsOnDebounce = v
		}
		if v, ok := em["depends_on_enabled"].(bool); ok {
			entities.DependsOnEnabled = v
		}
		if raw, ok := em["depends_on_exclude_cidrs"]; ok {
			cidrs, err := parseCIDRStrings(raw)
			if err != nil {
				return fmt.Errorf("entities.depends_on_exclude_cidrs: %w", err)
			}
			entities.DependsOnExcludeCIDRs = cidrs
		}
		if raw, ok := em["redact_attributes"]; ok {
			set, err := parseRedactAttributes(raw)
			if err != nil {
				return fmt.Errorf("entities.redact_attributes: %w", err)
			}
			entities.RedactAttributes = set
		}
		if gov, err := governance.Parse(em["governance"]); err != nil {
			return fmt.Errorf("entities.governance: %w", err)
		} else {
			entities.Governance = gov
		}
	}

	if tm := readStringKeyedMap(m["traces"]); tm != nil {
		if v, ok := tm["enabled"].(bool); ok {
			traces.Enabled = v
		}
		if v, ok := readInt(tm["batch_size"]); ok {
			traces.BatchSize = v
		}
		if v, ok := tm["batch_timeout"].(string); ok && v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("traces.batch_timeout: %w", err)
			}
			traces.BatchTimeout = d
		}
		if v, ok := readInt(tm["buffer_size"]); ok {
			traces.BufferSize = v
		}
		if v, ok := readFloat(tm["sample_ratio"]); ok {
			if v < 0 || v > 1 {
				return fmt.Errorf("traces.sample_ratio must be between 0.0 and 1.0, got %v", v)
			}
			traces.SampleRatio = v
		}
		if v, ok := tm["relay_enrichment"].(bool); ok {
			traces.RelayEnrichment = v
		}
		if overrides, err := parseTraceTenantOverrides(tm["relay_tenant_overrides"]); err != nil {
			return err
		} else if overrides != nil {
			traces.RelayTenantOverrides = overrides
		}
		if err := parseSignalTransport("traces", tm, rootTLS, &traces.SignalTransport); err != nil {
			return err
		}
	}
	return nil
}

// parseTraceTenantOverrides reads the signals.traces.relay_tenant_overrides
// list: each entry has a `match: {key, value}` selector and a `tags` map to
// insert-if-absent on matching relayed spans. Returns nil when absent.
func parseTraceTenantOverrides(raw interface{}) ([]TraceTenantOverride, error) {
	list, ok := raw.([]interface{})
	if !ok || len(list) == 0 {
		return nil, nil
	}
	out := make([]TraceTenantOverride, 0, len(list))
	for i, item := range list {
		m := readStringKeyedMap(item)
		if m == nil {
			return nil, fmt.Errorf("traces.relay_tenant_overrides[%d]: expected a map", i)
		}
		match := readStringKeyedMap(m["match"])
		if match == nil {
			return nil, fmt.Errorf("traces.relay_tenant_overrides[%d]: missing `match`", i)
		}
		key, _ := match["key"].(string)
		value, _ := match["value"].(string)
		if key == "" || value == "" {
			return nil, fmt.Errorf("traces.relay_tenant_overrides[%d]: match.key and match.value are required", i)
		}
		tags := readStringMap(m["tags"])
		if len(tags) == 0 {
			return nil, fmt.Errorf("traces.relay_tenant_overrides[%d]: at least one tag is required", i)
		}
		out = append(out, TraceTenantOverride{MatchKey: key, MatchValue: value, Tags: tags})
	}
	return out, nil
}

// parseSignalTransport reads the optional endpoint/headers/tls fields
// inside a signals.<name> block and assigns them to the SignalTransport.
// signalName is used purely for error context.
func parseSignalTransport(signalName string, m map[string]interface{}, rootTLS bool, out *SignalTransport) error {
	var schemeTLS *bool
	if v, ok := m["endpoint"].(string); ok && v != "" {
		v = expandEnv(v)
		hostPort, st, err := splitEndpointScheme(v)
		if err != nil {
			return fmt.Errorf("%s.endpoint: %w", signalName, err)
		}
		out.Endpoint = hostPort
		schemeTLS = st
	}
	if hdrs := readStringMap(m["headers"]); hdrs != nil {
		out.Headers = expandEnvMap(hdrs)
	}
	if tlsRaw, present := m["tls"]; present && tlsRaw != nil {
		// Start from the same defaults as the root TLS (Enabled=true)
		// so an operator who writes `tls: {}` at the signal level gets
		// TLS-on rather than accidentally falling back to plaintext.
		tlsCfg := TLSConfig{Enabled: true}
		if err := parseTLS(tlsRaw, &tlsCfg); err != nil {
			return fmt.Errorf("%s.tls: %w", signalName, err)
		}
		if schemeTLS != nil {
			if tlsEnabledExplicit(tlsRaw) {
				if *schemeTLS != tlsCfg.Enabled {
					return fmt.Errorf("%s.endpoint scheme implies TLS=%v but %s.tls.enabled is %v; drop the scheme or set tls.enabled: %v", signalName, *schemeTLS, signalName, tlsCfg.Enabled, *schemeTLS)
				}
			} else {
				tlsCfg.Enabled = *schemeTLS
			}
		}
		out.TLS = &tlsCfg
	} else if schemeTLS != nil && *schemeTLS != rootTLS {
		return fmt.Errorf("%s.endpoint scheme implies TLS=%v but the root endpoint resolves to TLS=%v; give the signal its own tls block or make the schemes agree", signalName, *schemeTLS, rootTLS)
	}
	return nil
}

// readFloat accepts int / int64 / float64 (Go-native or JSON decodes).
func readFloat(raw interface{}) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func parseResource(raw interface{}, out *ResourceConfig) error {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("resource.%s must be a string", k)
		}
		s = expandEnv(s)
		switch k {
		case "service.name":
			out.ServiceName = s
		case "service.instance.id":
			out.ServiceInstance = s
		case "deployment.environment":
			out.Environment = s
		default:
			out.Extra[k] = s
		}
	}
	return nil
}

// readStringKeyedMap accepts both map[string]interface{} (the JSON case)
// and map[interface{}]interface{} (the YAML-with-string-keys case) and
// normalizes to the former.
func readStringKeyedMap(raw interface{}) map[string]interface{} {
	switch v := raw.(type) {
	case map[string]interface{}:
		return v
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(v))
		for k, val := range v {
			if ks, ok := k.(string); ok {
				out[ks] = val
			}
		}
		return out
	}
	return nil
}

func ignoredHeaders(params configuration.StorageConfigParams) []string {
	root := readStringKeyedMap(map[string]interface{}(params))
	var paths []string

	addNonStrings := func(prefix string, raw interface{}) {
		for key, value := range readStringKeyedMap(raw) {
			if _, ok := value.(string); !ok {
				paths = append(paths, prefix+"."+key)
			}
		}
	}

	addNonStrings("headers", root["headers"])
	signals := readStringKeyedMap(root["signals"])
	for _, name := range []string{"metrics", "logs", "traces"} {
		signal := readStringKeyedMap(signals[name])
		addNonStrings("signals."+name+".headers", signal["headers"])
	}

	sort.Strings(paths)
	return paths
}

// readStringMap converts a map[string|interface{}]interface{} into a
// flat map[string]string, dropping any non-string values.
func readStringMap(raw interface{}) map[string]string {
	m := readStringKeyedMap(raw)
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// readInt accepts both int (Go-native YAML decode) and float64 (JSON
// decode default) and returns the value as int.
func readInt(raw interface{}) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	}
	return 0, false
}

// entityIdentityKeys are the attribute keys that carry entity IDENTITY
// (Entity.ID) across the entity types the agent emits: host.id (host),
// service.instance.id (service.instance), container.id (container),
// network.device.id (network.device), db.instance.id (db), toise.vmid
// (compute.vm, composite with host.id) and toise.mac (network.neighbor,
// composite with its device or host). vmid is the compute.vm key before
// 0.7.3 and stays refused. There is no canonical set in the
// entity package — identity keys are per-type map keys — so this list is
// the enumeration of every key used in an Entity.ID today. Identity is
// exact and immutable (entity/model.go); redacting it would destroy the
// entity rather than protect it, so these keys are refused in
// redact_attributes.
var entityIdentityKeys = []string{
	"container.id",
	"db.instance.id",
	"host.id",
	"network.device.id",
	"service.instance.id",
	"toise.mac",
	"toise.vmid",
	"vmid",
}

// parseRedactAttributes parses the redact_attributes YAML list of
// attribute-key strings into a lookup set, rejecting identity keys — an
// entity's identity must never be redactable. Non-identity keys are
// free-form (probe entities carry an open vocabulary), so unknown keys
// are accepted as written.
func parseRedactAttributes(raw interface{}) (map[string]struct{}, error) {
	list, ok := raw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("must be a list of attribute-key strings")
	}
	out := make(map[string]struct{}, len(list))
	for i, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("entry %d is not a string", i)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, fmt.Errorf("entry %d is empty", i)
		}
		if slices.Contains(entityIdentityKeys, s) {
			return nil, fmt.Errorf("entry %d %q is an entity identity key and cannot be redacted (identity keys: %s)",
				i, s, strings.Join(entityIdentityKeys, ", "))
		}
		out[s] = struct{}{}
	}
	return out, nil
}

// ValidateEntitiesRedactAttributes validates the
// signals.entities.redact_attributes field of a raw otlp strategy params
// map without running the full ParseConfig. Used by `agent config check`
// to surface the identity-key rejection with the same message the agent
// produces at boot. A nil error means the field is absent or valid.
func ValidateEntitiesRedactAttributes(params configuration.StorageConfigParams) error {
	signals := readStringKeyedMap(params["signals"])
	if signals == nil {
		return nil
	}
	em := readStringKeyedMap(signals["entities"])
	if em == nil {
		return nil
	}
	raw, ok := em["redact_attributes"]
	if !ok {
		return nil
	}
	if _, err := parseRedactAttributes(raw); err != nil {
		return fmt.Errorf("signals.entities.redact_attributes: %w", err)
	}
	return nil
}

// parseCIDRStrings parses a YAML list of CIDR strings into IPNets, rejecting a
// non-list or a malformed entry.
func parseCIDRStrings(raw interface{}) ([]*net.IPNet, error) {
	list, ok := raw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("must be a list of CIDR strings")
	}
	out := make([]*net.IPNet, 0, len(list))
	for i, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("entry %d is not a string", i)
		}
		_, n, err := net.ParseCIDR(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("entry %d %q: %w", i, s, err)
		}
		out = append(out, n)
	}
	return out, nil
}

// parseRelay reads the relay-level block:
//
//	relay:
//	  enrichment: false
func parseRelay(raw interface{}, relay *RelayConfig) error {
	relay.Enrichment = true // default on, matching the key it replaces
	if raw == nil {
		return nil
	}
	m, ok := raw.(map[string]interface{})
	if !ok {
		return fmt.Errorf("expected a map, got %T", raw)
	}
	if v, ok := m["enrichment"]; ok {
		b, ok := v.(bool)
		if !ok {
			return fmt.Errorf("enrichment must be true or false, got %T", v)
		}
		relay.Enrichment = b
		relay.enrichmentSet = true
	}
	return nil
}

// resolveRelayEnrichment decides the effective switch from the two keys.
//
// The relay-level key wins when the operator set it. Otherwise the deprecated
// signals.traces.relay_enrichment still applies, because a host that turned it
// off there today did so meaning "do not enrich what I relay" — honouring that
// is the whole point of keeping the alias. An operator who set neither gets the
// default, on.
func resolveRelayEnrichment(relay RelayConfig, traces TracesSignal) bool {
	if relay.enrichmentSet {
		return relay.Enrichment
	}
	return traces.RelayEnrichment
}

// StalenessEvictionDisabled reports whether a parsed otlp strategy
// configuration turns series eviction off.
//
// It is a supported setting, but it has one failure mode an operator
// cannot see: a series whose producer disappears stays in the store and
// the checkpoint indefinitely, and every restart exports its last value
// again. `agent config
// check` reports it so the choice is visible before it becomes a red
// alert on a target that no longer exists (#812).
func StalenessEvictionDisabled(params map[string]interface{}) bool {
	cfg, err := ParseConfig(params)
	if err != nil {
		return false // a config that does not parse is reported elsewhere
	}
	return cfg.StalenessTTL <= 0
}

// KeepaliveOutlastsStaleness reports whether a parsed otlp strategy
// configuration sets keepalive_interval at or above a non-zero
// staleness_ttl: a series is then evicted before its keepalive is due,
// so the keepalive never acts. `agent config check` warns about it.
func KeepaliveOutlastsStaleness(params map[string]interface{}) bool {
	cfg, err := ParseConfig(params)
	if err != nil {
		return false // a config that does not parse is reported elsewhere
	}
	return cfg.KeepaliveInterval > 0 && cfg.StalenessTTL > 0 && cfg.KeepaliveInterval >= cfg.StalenessTTL
}
