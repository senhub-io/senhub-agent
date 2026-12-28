package otelmapper

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"senhub-agent.go/internal/agent/services/data_store/transformers"
)

// Resolve converts a single CacheMetric into zero, one or more OtelRecord(s)
// ready for transport-specific serialization.
//
// It looks up the MetricDefinition in the provided ProbeDefinition (by
// matching the internal name) and applies:
//   - Skip: returns nil if otel.skip is true (explicit opt-out)
//   - Static attributes (otel.attributes)
//   - Tag → attribute mapping (tag_to_attribute)
//   - Unit conversions (% → ratio, MB → By, etc.) and explicit ValueScale
//   - Expand: produces N records when otel.expand is declared, plus a
//     synthetic "unknown" record when the raw value matches no declared
//     state (unless the YAML enumerates "unknown" itself or declares the
//     attribute closed)
//   - Systematic labels probe_name, probe_type, and best-effort
//     passthrough of remaining tags when opts.IncludeProbeTags is true
//
// Returns (nil, nil) when the metric is explicitly skipped. Returns an
// error if no matching MetricDefinition or no otel section is found —
// callers may choose to skip-with-warn rather than fail (the Prometheus
// path does this; OTLP does the same).
func Resolve(def *transformers.ProbeDefinition, m CacheMetric, opts ResolveOptions) ([]OtelRecord, error) {
	recs, err := resolve(def, m, opts)
	for i := range recs {
		recs[i].ProbeType = m.ProbeType
	}
	return recs, err
}

func resolve(def *transformers.ProbeDefinition, m CacheMetric, opts ResolveOptions) ([]OtelRecord, error) {
	// OTLP-ingested metrics arrive already OTel-shaped: the otlp_receiver
	// probe decodes an inbound OTLP stream straight into datapoints whose
	// name is a canonical OTel name. There is no per-probe transformer
	// definition to look up (the names are arbitrary external identifiers),
	// so pass them through as-is. Keyed on the neutral metric_type marker —
	// not a probe package — so the mapper stays probe-agnostic.
	if m.Tags[metricTypeTag] == MetricTypeOTLPIngest {
		return resolveOTLPIngested(m, opts), nil
	}

	// Typed pass-through: a datapoint that already carries a canonical OTel
	// name and declares its OTel type in the otel_type tag has no
	// transformer row to look up. snmp_poll uses this for its dynamic
	// per-OID long-tail metrics (issue #207); the mechanism is probe-neutral
	// — any probe that pre-shapes a name + type can opt in.
	if otelType := m.Tags[otelTypeTag]; otelType != "" {
		return resolveTypedPassthrough(m, otelType, opts), nil
	}

	if def == nil {
		return nil, fmt.Errorf("no probe definition for probe_type=%q", m.ProbeType)
	}

	mdef := findMetricDefinition(def, m.MetricName)
	if mdef == nil {
		return nil, fmt.Errorf("no metric definition for %q in probe_type=%q", m.MetricName, m.ProbeType)
	}
	if mdef.Otel == nil {
		return nil, fmt.Errorf("metric %q in probe_type=%q has no otel mapping", m.MetricName, m.ProbeType)
	}
	if mdef.Otel.Skip {
		return nil, nil // explicit skip, not an error
	}

	// Build base attributes: static (from YAML) + tag_to_attribute-mapped tags.
	baseAttrs := map[string]string{}
	for k, v := range mdef.Otel.Attributes {
		baseAttrs[k] = v
	}
	for tagName, attrName := range mdef.TagToAttribute {
		if val, ok := exactTagValue(m.Tags, tagName); ok {
			baseAttrs[attrName] = val
		}
	}

	// Systematic labels: probe_name and probe_type are ALWAYS emitted on
	// probe metrics. They surface as labels on Prometheus and as
	// attributes on OTLP — same names, same semantics.
	setProbeAttributes(baseAttrs, m, opts)

	// Passthrough: propagate remaining tags that aren't already mapped, when
	// the resolver was configured with IncludeProbeTags. Excludes systematic
	// bookkeeping tags that shouldn't leak as labels.
	if opts.IncludeProbeTags {
		for tagName, tagVal := range m.Tags {
			if tagVal == "" {
				continue
			}
			if isSystemTag(tagName) || strings.HasSuffix(tagName, ExactTagSuffix) {
				continue
			}
			if opts.ContractAttributes && isHostIdentityTag(tagName) {
				continue
			}
			if exact := m.Tags[tagName+ExactTagSuffix]; exact != "" {
				tagVal = exact
			}
			if _, alreadyMapped := mdef.TagToAttribute[tagName]; alreadyMapped {
				continue
			}
			// Don't overwrite static attributes declared in the YAML.
			if _, isStatic := baseAttrs[tagName]; isStatic {
				continue
			}
			baseAttrs[tagName] = tagVal
		}
	}

	// Apply value conversion based on source unit → target OTel unit.
	// Primary source: m.Unit (set by data_store.applyUnitCorrections from
	// the YAML transformer before fan-out to strategies — see
	// data_store.go). YAML fallback kept here as defense in depth: it
	// keeps Resolve self-sufficient for direct callers (tests, future
	// non-data_store entry points) without changing the production path.
	sourceUnit := m.Unit
	if sourceUnit == "" {
		sourceUnit = mdef.Unit
	}
	value := convertValue(m.Value, sourceUnit, mdef.Otel.Unit, mdef.Otel.ValueScale)

	// Simple case: no expand — emit a single record.
	if mdef.Otel.Expand == nil {
		return []OtelRecord{{
			Name:        mdef.Otel.Name,
			Unit:        mdef.Otel.Unit,
			Type:        mdef.Otel.Type,
			Attributes:  baseAttrs,
			Value:       value,
			Description: mdef.Description,
		}}, nil
	}

	// Expand: emit one record per mapping entry with value=1 if the raw
	// (pre-conversion) cache value matches, else 0. If the raw value
	// matches NONE of the declared codes, emit an additional synthetic
	// record with attribute=unknown so dashboards can distinguish
	// "probe broken / lookup out of date" from "all states are 0".
	rawCode := int(m.Value)
	records := make([]OtelRecord, 0, len(mdef.Otel.Expand.Mapping)+1)
	matched := false
	for stateName, stateCode := range mdef.Otel.Expand.Mapping {
		attrs := make(map[string]string, len(baseAttrs)+1)
		for k, v := range baseAttrs {
			attrs[k] = v
		}
		attrs[mdef.Otel.Expand.Attribute] = stateName
		var matchVal float64
		if rawCode == stateCode {
			matchVal = 1
			matched = true
		}
		records = append(records, OtelRecord{
			Name:        mdef.Otel.Name,
			Unit:        mdef.Otel.Unit,
			Type:        mdef.Otel.Type,
			Attributes:  attrs,
			Value:       matchVal,
			Description: mdef.Description,
		})
	}
	// Synthetic "unknown" record fires only if the raw value didn't match
	// any declared mapping AND the YAML didn't already enumerate "unknown".
	// Note: the expand attribute is set unconditionally to "unknown",
	// overwriting any value that may have been in baseAttrs under the same
	// key — same convention as the matched-state branch above.
	if !matched && !mdef.Otel.Expand.Closed {
		if _, alreadyDeclared := mdef.Otel.Expand.Mapping["unknown"]; !alreadyDeclared {
			attrs := make(map[string]string, len(baseAttrs)+1)
			for k, v := range baseAttrs {
				attrs[k] = v
			}
			attrs[mdef.Otel.Expand.Attribute] = "unknown"
			records = append(records, OtelRecord{
				Name:        mdef.Otel.Name,
				Unit:        mdef.Otel.Unit,
				Type:        mdef.Otel.Type,
				Attributes:  attrs,
				Value:       1,
				Description: mdef.Description,
			})
		}
	}
	return records, nil
}

const (
	// metricTypeTag is the internal tag key carrying a datapoint's family
	// / origin marker.
	metricTypeTag = "metric_type"

	// MetricTypeOTLPIngest marks datapoints decoded from an inbound OTLP
	// stream by the otlp_receiver probe. Resolve passes these through
	// without a transformer definition lookup. The otlp_receiver probe
	// sets this value on every datapoint it emits.
	MetricTypeOTLPIngest = "otlp_ingest"

	// otelTypeTag, when present on a datapoint, opts it into a typed
	// pass-through: the name is taken as a canonical OTel name and this tag
	// carries the OTel instrument type (counter / gauge / updowncounter).
	// Used for metrics that cannot be pre-enumerated in a transformer YAML
	// (snmp_poll dynamic per-OID metrics, #207).
	otelTypeTag = "otel_type"

	// TemporalityTagKey is the control tag carrying a datapoint's
	// aggregation temporality when it differs from the cumulative
	// pipeline default. Set by the otlp_receiver decoder on
	// delta-temporality sums and histograms (#661); absent everywhere
	// else, so cumulative and unspecified streams need no tag at all.
	TemporalityTagKey = "otel_temporality"

	// TemporalityDelta is the only non-default TemporalityTagKey value.
	TemporalityDelta = "delta"
)

// temporalityFromTags reads the otel_temporality control tag, normalizing
// any unrecognised value to "" (cumulative, the safe default).
func temporalityFromTags(t map[string]string) string {
	if t[TemporalityTagKey] == TemporalityDelta {
		return TemporalityDelta
	}
	return ""
}

// maxDescriptionBytes caps the passthrough description carried to the
// Prometheus `# HELP` line and the OTLP metric description. One description
// per metric name, so 512 bytes is ample and keeps an upstream-supplied
// string (a MIB DESCRIPTION) from inflating every scrape.
const maxDescriptionBytes = 512

// normalizeDescription makes a free-form, possibly untrusted description
// deterministic and bounded: invalid UTF-8 runes are dropped, every
// whitespace run (including newlines and tabs) collapses to a single space
// with the ends trimmed, and the result is cut to maxDescriptionBytes on a
// rune boundary so a multi-byte rune is never split. The same input always
// yields the same output.
func normalizeDescription(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxDescriptionBytes {
		return s
	}
	cut := maxDescriptionBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// resolveTypedPassthrough emits an OtelRecord for a datapoint that already
// carries a canonical OTel name and declares its instrument type in the
// otel_type tag, with no transformer definition. Value and unit are taken
// as received; an unrecognised type falls back to gauge (the safe default).
// A caller-supplied description is normalized here — the single place the
// passthrough description is cleaned and attached — and the generic string
// stands in when none was carried.
func resolveTypedPassthrough(m CacheMetric, otelType string, opts ResolveOptions) []OtelRecord {
	switch otelType {
	case "counter", "gauge", "updowncounter":
		// declared type accepted as-is
	default:
		otelType = "gauge"
	}

	attrs := map[string]string{}
	setProbeAttributes(attrs, m, opts)
	if opts.IncludeProbeTags {
		for tagName, tagVal := range m.Tags {
			if tagVal == "" || isSystemTag(tagName) || tagName == metricTypeTag || tagName == otelTypeTag || tagName == TemporalityTagKey || tagName == "unit" {
				continue
			}
			if opts.ContractAttributes && isHostIdentityTag(tagName) {
				continue
			}
			attrs[tagName] = tagVal
		}
	}
	desc := normalizeDescription(m.Description)
	if desc == "" {
		desc = "pass-through metric (no transformer definition)"
	}
	return []OtelRecord{{
		Name:        m.MetricName,
		Unit:        m.Unit,
		Type:        otelType,
		Temporality: temporalityFromTags(m.Tags),
		Attributes:  attrs,
		Value:       m.Value,
		Description: desc,
	}}
}

// resolveOTLPIngested passes an already-OTel-shaped, externally-ingested
// metric straight through to an OtelRecord: its name is a canonical OTel
// name and it has no transformer definition. Value and unit are taken as
// received. The inbound instrument type is preserved via the otel_type
// control tag set by the decoder (counter / updowncounter / gauge), so a
// re-exported counter stays a counter instead of collapsing to a gauge;
// an absent or unrecognised type falls back to gauge, the safe default.
// The inbound aggregation temporality is preserved the same way via the
// otel_temporality control tag (#661) — absent means cumulative.
func resolveOTLPIngested(m CacheMetric, opts ResolveOptions) []OtelRecord {
	otelType := m.Tags[otelTypeTag]
	switch otelType {
	case "counter", "gauge", "updowncounter":
		// preserved from the inbound stream
	default:
		otelType = "gauge"
	}
	// A native explicit-bucket histogram carries its payload alongside the
	// scalar count in Value. Payload presence is authoritative: a
	// "histogram"-typed record WITHOUT payload degrades to a gauge on the
	// count (defensive — serializers must never see a payload-less
	// histogram type from here). No unit conversion is applied — ingested
	// values are already OTel-native.
	if m.Histogram != nil {
		otelType = "histogram"
	}

	attrs := map[string]string{"probe_name": m.ProbeName}
	if m.ProbeType != "" {
		attrs["probe_type"] = m.ProbeType
	}
	if opts.IncludeProbeTags {
		for tagName, tagVal := range m.Tags {
			if tagVal == "" || isSystemTag(tagName) || tagName == metricTypeTag || tagName == otelTypeTag || tagName == TemporalityTagKey || tagName == "unit" {
				continue
			}
			attrs[tagName] = tagVal
		}
	}
	return []OtelRecord{{
		Name:        m.MetricName,
		Unit:        m.Unit,
		Type:        otelType,
		Temporality: temporalityFromTags(m.Tags),
		Attributes:  attrs,
		Value:       m.Value,
		Description: "OTLP-ingested metric",
		Histogram:   m.Histogram,
	}}
}

// findMetricDefinition locates the MetricDefinition matching an internal
// metric name. Simple linear scan — probe definitions are small (< 100
// metrics), so no need for indexing.
func findMetricDefinition(def *transformers.ProbeDefinition, metricName string) *transformers.MetricDefinition {
	for i := range def.Metrics {
		if def.Metrics[i].Name == metricName {
			return &def.Metrics[i]
		}
	}
	return nil
}

// isSystemTag returns true when a tag should not be emitted as an OTel
// attribute. These are internal bookkeeping tags injected by the cache or
// the agent framework — Resolve handles them explicitly via baseAttrs.
func isSystemTag(tag string) bool {
	switch tag {
	case "probe_name", "probe_type":
		return true
	case "unit":
		// The data store stamps the definition's display unit on every
		// point so conversions can run (% to ratio, MB to bytes). As an
		// attribute it contradicts the value it sits on: a ratio of 0.061
		// went out labelled unit="%". The OTel unit travels in the
		// record's own Unit field.
		return true
	}
	return false
}

// setProbeAttributes names the producing probe instance on a point. Under
// the contract the instance is senhub.probe.name and the probe type moves
// to the instrumentation scope; the legacy form keeps probe_name and
// probe_type. Both spellings are never emitted together: each new label
// is a new series, so the switch happens once, with the other attributes.
func setProbeAttributes(attrs map[string]string, m CacheMetric, opts ResolveOptions) {
	if opts.ContractAttributes {
		attrs["senhub.probe.name"] = m.ProbeName
		return
	}
	attrs["probe_name"] = m.ProbeName
	if m.ProbeType != "" {
		attrs["probe_type"] = m.ProbeType
	}
}

// isHostIdentityTag reports the tags the agent stamps on every point to
// name its own host (common.GetHostTags). A relayed OTLP metric never goes
// through this filter: its labels describe the sender, not this agent.
func isHostIdentityTag(tag string) bool {
	switch tag {
	case "host", "os", "platform":
		return true
	}
	return false
}

// ExactTagSuffix names the companion tag carrying the verbatim value of the
// tag it is suffixed to ("drive_name_exact" for "drive_name"). A probe
// sanitises a tag value where a sink needs it (channel names, URL filters,
// cache and Zabbix keys) and ships the original alongside; attributes are
// built from the original so hw.name and friends equal what the source
// reported. The companion is never emitted as an attribute of its own.
const ExactTagSuffix = "_exact"

// exactTagValue returns the value to use for tag name: its verbatim
// companion when present, the tag itself otherwise. ok is false when neither
// holds a value.
func exactTagValue(tags map[string]string, name string) (string, bool) {
	if v := tags[name+ExactTagSuffix]; v != "" {
		return v, true
	}
	v, ok := tags[name]
	return v, ok && v != ""
}
