// Package otelmapper resolves cache entries to OTel-shaped records.
//
// This package owns the canonical OTel data types (OtelRecord, CacheMetric)
// and the Resolve function that walks a YAML probe definition to produce
// records ready for serialization. It is consumed by both the Prometheus
// text-exposition mapper (data_store/strategies/http/prometheus) and the
// future OTLP/gRPC push exporter (data_store/strategies/otlp), so neither
// sink depends on the other — the OTel data flow is the single shared
// contract.
//
// Design rule: nothing in this package may reference Prometheus,
// VictoriaMetrics, OTLP, or any specific transport. It speaks only OTel.
package otelmapper

import (
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/types/datapoint"
	"time"
)

// OtelRecord is a resolved, OTel-shaped data point ready for transport-
// specific serialization (Prometheus text exposition, OTLP proto, etc.).
//
// Values here are AFTER unit conversions (% → ratio, MB → By, etc.) —
// downstream serializers write them as-is into their respective formats.
//
// One CacheMetric can produce multiple OtelRecords via the OtelMapping's
// `expand` directive (one per hw.state value, for instance).
type OtelRecord struct {
	// OTel name (with dots, before any transport-specific transformation).
	// Example: "system.cpu.time", "senhub.netscaler.lbvserver.status"
	Name string

	// OTel unit (UCUM). Example: "s", "By", "1", "{packet}", "bit/s"
	Unit string

	// ObservedAt is when the value was actually measured. Zero means the
	// producer did not say, and the serializer falls back to export time.
	//
	// It exists because re-exporting a stored series with `now` asserts a
	// measurement that never happened: a target removed from a probe kept
	// being published at 0 with fresh timestamps, and the alert stayed red
	// on something nobody was querying any more (#812). A consumer can
	// only tell a fresh zero from a stale one if the timestamp is the
	// observation, not the export.
	ObservedAt time.Time

	// OTel metric type: "counter", "gauge", "updowncounter", "histogram"
	Type string

	// Temporality is the aggregation temporality of a counter /
	// updowncounter / histogram record: "" (cumulative — the default,
	// and the only value the agent's own probes ever produce) or
	// TemporalityDelta for OTLP-ingested delta streams (#661). Gauges
	// have no temporality; serializers ignore the field for them.
	Temporality string

	// Attributes merged from (1) static `otel.attributes` in the YAML,
	// (2) tag_to_attribute mappings from probe tags, (3) the
	// expand-produced attribute (e.g. hw.state=ok), (4) systematic labels
	// (probe_name, probe_type, custom_tags). Names retain their OTel
	// dotted form; transport-specific encoders apply their conventions
	// (Prometheus dots → underscores, OTLP keeps dots).
	Attributes map[string]string

	// Value after unit/scale conversion. Ready to write.
	Value float64

	// Description copied from the YAML (used for the Prometheus `# HELP`
	// line and the OTel metric description field).
	Description string

	// Histogram is the native distribution payload for Type=="histogram"
	// records (OTLP-ingested explicit-bucket histograms). Nil on every
	// scalar record. Serializers keyed on the histogram type MUST fall
	// back to the scalar Value path when this is nil. The payload values
	// are OTel-native as received — no unit conversion is applied to it.
	Histogram *datapoint.HistogramValue

	// ProbeType is the type of the probe that produced the record. It
	// names the instrumentation scope under the telemetry contract, where
	// probe_type is no longer a point attribute.
	ProbeType string
}

// CacheMetric is the minimal shape Resolve consumes. It mirrors the
// http strategy's CachedMetric struct without depending on it, keeping
// otelmapper free of import cycles back into specific strategies.
type CacheMetric struct {
	// ProbeName is the instance name from config (e.g. "netscaler-prod-paris").
	// Used as the probe_name label and to route to its MetricDefinition.
	ProbeName string

	// ProbeType is the technical registry key (e.g. "netscaler"). Used to
	// look up the YAML definition.
	ProbeType string

	// MetricName is the internal bus key (e.g. "netscaler.lbvserver.state").
	MetricName string

	// Value is the raw value stored in the cache (already coerced to
	// float64 by the caller; non-numeric values must be filtered before
	// reaching here).
	Value float64

	// Unit as stored in the cache (probe-side: "%", "MB", "Mbits/s", "s", etc.)
	Unit string

	// Tags attached to the data point (discriminants + contextual + systematic).
	Tags map[string]string

	// Histogram is the native distribution payload carried through from
	// the source DataPoint. Nil for scalar metrics; set only for
	// OTLP-ingested explicit-bucket histograms.
	Histogram *datapoint.HistogramValue

	// Minimal form consumed by Resolve; the description flows from here to the
	// Prometheus HELP line and the OTLP description via resolveTypedPassthrough.
	// Never an attribute, so never part of a series key.
	Description string
}

// ResolveOptions tunes the resolver's per-scrape behavior. Currently used
// to honor storage[].params.prometheus.include_probe_tags from the agent
// configuration: when false, tags that are not explicitly mapped via
// tag_to_attribute or declared as systematic (probe_name, probe_type) are
// NOT propagated as attributes — keeping the dimension set bounded for
// operators who prefer to inject custom dimensions on the consumer side.
type ResolveOptions struct {
	// IncludeProbeTags controls whether unmapped tags on the cache entry
	// are passed through as OTel attributes. Defaults to true via the
	// zero-value-ResolveOptions caller path.
	IncludeProbeTags bool
	// ContractAttributes emits the telemetry contract's point attributes:
	// the agent's own host, os and platform tags stay off the point (the
	// resource carries the host's identity), and the probe instance is
	// senhub.probe.name instead of probe_name and probe_type (section 5).
	// PRTG, Nagios and Prometheus keep the legacy form.
	ContractAttributes bool
}

// DefaultResolveOptions returns the resolver's permissive default
// (propagate everything) — used in tests and as a back-compat fallback
// when the caller hasn't wired its config through.
func DefaultResolveOptions() ResolveOptions {
	return ResolveOptions{IncludeProbeTags: true}
}

// CacheReader is the minimal interface consumers expose to Resolve so it
// can iterate over the live cache without depending on a specific
// strategy implementation.
type CacheReader interface {
	GetAll() []CacheMetric
}

// DefinitionLookup resolves a probe type (registry key) to its YAML
// definition. In production this is implemented by transformers.TransformerRegistry;
// in tests a simple map-backed implementation suffices.
type DefinitionLookup interface {
	GetProbeDefinition(probeType string) *transformers.ProbeDefinition
}
