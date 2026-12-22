package otlp

import (
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

// readableHeaders are the headers that carry a tenant, not a credential.
var readableHeaders = []string{"X-Scope-OrgID"}

func init() {
	transport := func() []spec.ParamSpec {
		return []spec.ParamSpec{
			{Key: "endpoint", Kind: spec.KindString, Advanced: true, Description: "Endpoint for this signal only; the root endpoint otherwise", Destination: true},
			{Key: "headers", Kind: spec.KindMap, Secret: true, SecretValues: true, ReadableKeys: readableHeaders, Advanced: true, Description: "Headers for this signal only; they replace the root headers", Destination: true},
			{Key: "tls", Kind: spec.KindBlock, Advanced: true, Description: "TLS for this signal only; it replaces the root block", Destination: true, Fields: tlsFields()},
		}
	}
	outputspec.Register(outputspec.Output{
		Type: "otlp", DisplayName: "OTLP push", Mode: outputspec.ModePush,
		Summary:  "Pushes metrics, logs, traces and entities to an OpenTelemetry collector or an OTLP-native backend, over gRPC or HTTP.",
		DocsPath: "docs/user-guide/docs/otlp.md",
		Params: []spec.ParamSpec{
			{Key: "endpoint", Kind: spec.KindString, Required: true, Group: "connection", Description: "Collector address as host:port; no default on purpose", Example: "otel-collector.example.com:4317", Destination: true},
			{Key: "protocol", Kind: spec.KindString, Default: "grpc", Enum: []string{"grpc", "http"}, Essential: true, Group: "connection", Description: "OTLP transport", Destination: true},
			{Key: "tls", Kind: spec.KindBlock, Group: "connection", Description: "TLS towards the collector; on and verified by default", Destination: true, Fields: tlsFields()},
			{Key: "headers", Kind: spec.KindMap, Secret: true, SecretValues: true, ReadableKeys: readableHeaders, Essential: true, Group: "auth", Description: "Headers sent with every request; Authorization carries a bearer token; values are kept in the secret store", Example: "Authorization=Bearer …", Destination: true},
			{Key: "tenant", Kind: spec.KindString, AlsoAccepts: []string{"org_id"}, Group: "auth", Description: "Sent as X-Scope-OrgID on every signal (Mimir, Loki, Tempo, VictoriaMetrics)", Destination: true},
			{Key: "url_path_prefix", Kind: spec.KindString, Group: "auth", Description: "Base path in front of /v1/metrics and friends, for backends that serve OTLP under a path; HTTP only", Example: "/api/v2/otlp", Destination: true},
			{Key: "signals", Kind: spec.KindBlock, Group: "signals", Description: "Which signals leave, and how", AdoptOverridable: true, Fields: []spec.ParamSpec{
				{Key: "metrics", Kind: spec.KindBlock, AdoptOverridable: true, Fields: append([]spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool, Default: true, AdoptOverridable: true},
					{Key: "interval", Kind: spec.KindDuration, Default: "30s", Description: "Push cadence", AdoptOverridable: true},
					{Key: "temporality", Kind: spec.KindString, Default: "cumulative", Enum: []string{"cumulative", "delta"}, AdoptOverridable: true},
				}, transport()...)},
				{Key: "logs", Kind: spec.KindBlock, AdoptOverridable: true, Fields: append([]spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool, Default: true, AdoptOverridable: true},
					{Key: "batch_size", Kind: spec.KindInt, Default: 1000, AdoptOverridable: true},
					{Key: "batch_timeout", Kind: spec.KindDuration, Default: "5s", AdoptOverridable: true},
					{Key: "buffer_size", Kind: spec.KindInt, Default: 10000, AdoptOverridable: true},
					{Key: "max_export_bytes", Kind: spec.KindInt, Default: 3145728, Description: "Estimated size cap of one logs export; larger batches are split between records, below the receiver's max message size (4 MiB default)", AdoptOverridable: true},
				}, transport()...)},
				{Key: "traces", Kind: spec.KindBlock, Description: "Spans relayed from an otlp_receiver probe; nothing to send without one", AdoptOverridable: true, Fields: append([]spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool, Default: false, AdoptOverridable: true},
					{Key: "batch_size", Kind: spec.KindInt, Default: 512, AdoptOverridable: true},
					{Key: "batch_timeout", Kind: spec.KindDuration, Default: "5s", AdoptOverridable: true},
					{Key: "buffer_size", Kind: spec.KindInt, Default: 2048, AdoptOverridable: true},
					{Key: "sample_ratio", Kind: spec.KindFloat, Default: 1.0, AdoptOverridable: true},
					{Key: "relay_enrichment", Kind: spec.KindBool, Default: true, Advanced: true, Description: "Deprecated; use relay.enrichment", AdoptOverridable: true},
				}, transport()...)},
				{Key: "entities", Kind: spec.KindBlock, Description: "Entity events for a topology backend such as Toise", AdoptOverridable: true, Fields: []spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool, Default: false, AdoptOverridable: true},
					{Key: "interval", Kind: spec.KindDuration, Default: "60s", AdoptOverridable: true},
					{Key: "buffer_size", Kind: spec.KindInt, Default: 256, AdoptOverridable: true},
					{Key: "depends_on_enabled", Kind: spec.KindBool, Default: false, Advanced: true, Description: "Emit depends_on relationships from observed connections", AdoptOverridable: true},
					{Key: "depends_on_debounce", Kind: spec.KindInt, Default: 3, Advanced: true, Description: "Sweeps a connection must survive before it becomes a relationship", AdoptOverridable: true},
					{Key: "depends_on_exclude_cidrs", Kind: spec.KindStringList, Advanced: true, Description: "Peers in these ranges never become relationships", AdoptOverridable: true},
					{Key: "redact_attributes", Kind: spec.KindStringList, Advanced: true, Description: "Descriptive entity attributes dropped before export; identity keys cannot be listed", AdoptOverridable: true},
				}},
			}},
			{Key: "relay", Kind: spec.KindBlock, Group: "signals", Description: "Telemetry forwarded on behalf of applications (otlp_receiver)", AdoptOverridable: true, Fields: []spec.ParamSpec{
				{Key: "enrichment", Kind: spec.KindBool, Default: true, Description: "Add the agent's host attributes to relayed telemetry, on keys the application left empty", AdoptOverridable: true},
			}},
			{Key: "compression", Kind: spec.KindString, Default: "gzip", Enum: []string{"gzip", "none"}, Group: "delivery", AdoptOverridable: true},
			{Key: "timeout", Kind: spec.KindDuration, Default: "60s", Group: "delivery", Description: "Budget for one export call", AdoptOverridable: true},
			{Key: "retry", Kind: spec.KindBlock, Group: "delivery", AdoptOverridable: true, Fields: []spec.ParamSpec{
				{Key: "enabled", Kind: spec.KindBool, Default: true, AdoptOverridable: true},
				{Key: "initial_interval", Kind: spec.KindDuration, Default: "5s", AdoptOverridable: true},
				{Key: "max_interval", Kind: spec.KindDuration, Default: "30s", AdoptOverridable: true},
				{Key: "max_elapsed_time", Kind: spec.KindDuration, Default: "1m", AdoptOverridable: true},
			}},
			{Key: "max_concurrent_exports", Kind: spec.KindInt, Default: 4, Group: "delivery", Description: "Parallel export calls per push cycle; 1 disables the parallel path", AdoptOverridable: true},
			{Key: "idle_conn_timeout", Kind: spec.KindDuration, Group: "delivery", Description: "Close an idle HTTP connection after this long, before a load balancer resets it; HTTP only", AdoptOverridable: true},
			{Key: "fallback_endpoints", Kind: spec.KindStringList, Group: "delivery", Description: "Standby collectors tried in order while the primary fails", Destination: true},
			{Key: "resource", Kind: spec.KindMap, Group: "resource", Description: "Resource attributes stamped on everything; service.name defaults to senhub-agent", Example: "deployment.environment=production", AdoptOverridable: true},
			{Key: "max_store_size", Kind: spec.KindInt, Default: 50000, Group: "memory", Description: "Distinct series kept between exports; new ones are dropped past it", AdoptOverridable: true},
			{Key: "max_active_series_per_probe", Kind: spec.KindInt, Default: 10000, Group: "memory", AdoptOverridable: true},
			{Key: "legacy_attributes", Kind: spec.KindBool, Default: true, Group: "resource", Description: "Keep the pre-contract point attributes (host, os, platform, probe_name, probe_type) and one scope for every probe; false switches to senhub.probe.name and one scope per probe", AdoptOverridable: true},
			{Key: "staleness_ttl", Kind: spec.KindDuration, Default: "10m", Group: "memory", Description: "A series not updated for this long is evicted", AdoptOverridable: true},
			{Key: "keepalive_interval", Kind: spec.KindDuration, Default: "4m", Group: "delivery", Description: "A gauge from a probe that runs less often than this is exported again at this interval while its probe vouches for it; keep it under the backend lookback; 0 exports each measurement once", AdoptOverridable: true},
			{Key: "memory_limit", Kind: spec.KindBlock, Group: "memory", AdoptOverridable: true, Fields: []spec.ParamSpec{
				{Key: "soft_mib", Kind: spec.KindInt, Default: 200, AdoptOverridable: true},
				{Key: "hard_mib", Kind: spec.KindInt, Default: 400, AdoptOverridable: true},
				{Key: "check_interval", Kind: spec.KindDuration, Default: "5s", AdoptOverridable: true},
			}},
			{Key: "persistence", Kind: spec.KindBlock, Group: "memory", Description: "On-disk checkpoint of the store and dead-letter queues of the logs, metrics and traces", AdoptOverridable: true, Fields: []spec.ParamSpec{
				{Key: "enabled", Kind: spec.KindBool, Default: true, AdoptOverridable: true},
				{Key: "path", Kind: spec.KindString, Description: "Directory of the checkpoint and the logs queue; empty = no checkpoint, logs queue in the agent state directory", Example: "/var/lib/senhub-agent/otlp", Destination: true},
				{Key: "interval", Kind: spec.KindDuration, Default: "30s", AdoptOverridable: true},
				{Key: "logs_queue_max_bytes", Kind: spec.KindInt, Default: 134217728, AdoptOverridable: true},
				{Key: "logs_queue_max_age", Kind: spec.KindDuration, Default: "24h", Description: "Queued log batches older than this are dropped; 0 = no age limit", AdoptOverridable: true},
				{Key: "metrics_queue_max_bytes", Kind: spec.KindInt, Default: 268435456, Description: "Disk cap of the metrics request queue; the oldest requests are evicted past it", AdoptOverridable: true},
				{Key: "metrics_queue_max_age", Kind: spec.KindDuration, Default: "24h", Description: "Queued metric requests older than this are dropped; 0 = no age limit", AdoptOverridable: true},
				{Key: "traces_queue_max_bytes", Kind: spec.KindInt, Default: 67108864, Description: "Disk cap of the traces request queue; the oldest requests are evicted past it", AdoptOverridable: true},
				{Key: "traces_queue_max_age", Kind: spec.KindDuration, Default: "24h", Description: "Queued trace requests older than this are dropped; 0 = no age limit", AdoptOverridable: true},
			}},
		},
	})
}

func tlsFields() []spec.ParamSpec {
	return []spec.ParamSpec{
		{Key: "enabled", Kind: spec.KindBool, Default: true, Description: "false sends in clear text", Destination: true},
		{Key: "insecure_skip_verify", Kind: spec.KindBool, Default: false, Description: "Accept the collector certificate without verifying it", Destination: true},
		{Key: "ca_file", Kind: spec.KindString, Description: "CA certificate (PEM) the collector is verified against", Destination: true},
		{Key: "cert_file", Kind: spec.KindString, Description: "Client certificate for mTLS; with key_file", Destination: true},
		{Key: "key_file", Kind: spec.KindString, Description: "Client key for mTLS; with cert_file", Destination: true},
	}
}
