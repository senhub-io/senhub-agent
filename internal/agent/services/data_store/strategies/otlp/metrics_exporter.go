package otlp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/exporthook"
)

// scopeName / scopeVersion identify the Meter that produced these
// metrics. Per the OTel spec, scope is mandatory on every emitted batch
// and identifies the component that authored the instrumentation. We
// use a stable name + the agent build version (or "dev" if unset).
const scopeName = "senhub-agent/otlp-strategy"

// agentProbeScopeName is the scope used in per-probe mode for records
// produced by no probe (agent self-metrics).
const agentProbeScopeName = "senhub.probe.agent"

// pushMetrics performs one full snapshot → resolve → encode → export
// cycle. Errors from any stage propagate; the caller decides whether
// to log + continue or unwind.
//
// The stable-time argument lets the caller pin the data point timestamp
// for the entire batch (not per-series). This is what Prometheus and
// the OTel spec recommend — the receiver shouldn't see micro-skew
// between series collected within the same scrape.
func pushMetrics(
	ctx context.Context,
	store *metricStore,
	defs otelmapper.DefinitionLookup,
	res *resource.Resource,
	scopeVersion string,
	startTime time.Time,
	now time.Time,
	resolveOpts otelmapper.ResolveOptions,
	globalTagKeys map[string]bool,
	extraRecords []otelmapper.OtelRecord,
	export func(context.Context, *metricdata.ResourceMetrics) error,
	missingMappingHandler func(otelmapper.CacheMetric, error),
	maxConcurrent int,
) (int, error) {
	cands := store.snapshot(now)
	if len(cands) == 0 && len(extraRecords) == 0 {
		return 0, nil
	}

	// Agent self-metrics (extraRecords) are appended FIRST so they
	// appear in the export batch even when no probe data flowed
	// during this tick — operators get continuity on the agent's
	// own resource graphs even when probes are quiet.
	records := make([]otelmapper.OtelRecord, 0, len(extraRecords)+len(cands))
	records = append(records, extraRecords...)

	exportedCands := make([]exportCandidate, 0, len(cands))
	var keepaliveRecords int

	for _, cand := range cands {
		// def may be nil — Resolve handles that (an error for probe metrics
		// with no definition, a pass-through for OTLP-ingested metrics).
		def := defs.GetProbeDefinition(cand.Metric.ProbeType)
		recs, err := otelmapper.Resolve(def, cand.Metric, resolveOpts)
		if err != nil {
			if missingMappingHandler != nil {
				missingMappingHandler(cand.Metric, err)
			}
			continue
		}

		appended := 0
		for _, rec := range recs {
			// The store only marks keepalive candidates; the instrument
			// comes from the mapping. Sums and histograms are never
			// exported again.
			if cand.Keepalive && !exportedAsGauge(rec.Type) {
				continue
			}
			rec.ObservedAt = cand.At
			records = append(records, rec)
			appended++
		}

		// A keepalive candidate whose records were all filtered out is
		// marked too, so a vouched sum of a slow probe is not resolved
		// again at every cycle.
		if appended > 0 || cand.Keepalive {
			exportedCands = append(exportedCands, cand)
			if cand.Keepalive {
				keepaliveRecords += appended
			}
		}
	}

	if len(records) == 0 {
		store.markEmitted(exportedCands)
		return 0, nil
	}

	// global_tags ride on the Resource (see buildResource), so strip them
	// from per-metric attributes here to avoid duplicating them on every
	// series and inflating cardinality (issue #202).
	if len(globalTagKeys) > 0 {
		for i := range records {
			for k := range globalTagKeys {
				delete(records[i].Attributes, k)
			}
		}
	}

	// The per-probe scope renames the otel_scope_name label of every
	// series, so it switches with the other legacy attributes.
	perProbeScope := resolveOpts.ContractAttributes

	// Decide between single-batch and parallel-by-probe paths. Below
	// SplitBatchThreshold or when maxConcurrent<=1, the goroutine
	// fan-out is pure overhead — encoding 50 records in one batch is
	// faster than spinning up 4 goroutines each encoding 12.
	if maxConcurrent <= 1 || len(records) < SplitBatchThreshold {
		rm := buildResourceMetrics(records, res, scopeVersion, startTime, now, perProbeScope)
		if err := export(ctx, rm); err != nil {
			if errors.Is(err, errExportQueued) {
				// On disk and replayed as built: sent, as far as the store
				// is concerned. Re-exporting it would duplicate it.
				store.markEmitted(exportedCands)
			}
			return 0, fmt.Errorf("export: %w", err)
		}
		if exporthook.HasSeriesObservers() {
			exporthook.ObserveSeries("otlp", seriesPoints(records), now)
		}
		store.markEmitted(exportedCands)
		if keepaliveRecords > 0 {
			agentstate.AddOTLPKeepalivePoints(keepaliveRecords)
		}
		agentstate.RecordOTLPSubBatchCount(1)
		return len(records), nil
	}

	parts := partitionRecordsByProbe(records)
	agentstate.RecordOTLPSubBatchCount(len(parts))
	total, err := exportInParallel(ctx, parts, res, scopeVersion, startTime, now, export, maxConcurrent,
		func(recs []otelmapper.OtelRecord) {
			if exporthook.HasSeriesObservers() {
				exporthook.ObserveSeries("otlp", seriesPoints(recs), now)
			}
		},
		perProbeScope)
	if err == nil || errors.Is(err, errExportQueued) {
		store.markEmitted(exportedCands)
	}
	if err != nil {
		return total, err
	}
	if keepaliveRecords > 0 {
		agentstate.AddOTLPKeepalivePoints(keepaliveRecords)
	}
	return total, nil
}

// seriesPoints views the records as the series they export. The maps are
// shared, not copied: observers only read them.
func seriesPoints(records []otelmapper.OtelRecord) []exporthook.SeriesPoint {
	pts := make([]exporthook.SeriesPoint, len(records))
	for i, r := range records {
		pts[i] = exporthook.SeriesPoint{Probe: r.Attributes["probe_name"], Name: r.Name, Attributes: r.Attributes}
	}
	return pts
}

// partitionRecordsByProbe groups records by their probe_name
// attribute. Records with an empty probe_name (agent self-metrics)
// land in the "__agent__" partition — same shape as any other so the
// downstream code stays uniform.
func partitionRecordsByProbe(records []otelmapper.OtelRecord) map[string][]otelmapper.OtelRecord {
	parts := map[string][]otelmapper.OtelRecord{}
	for _, r := range records {
		probe := r.Attributes["probe_name"]
		if probe == "" {
			probe = "__agent__"
		}
		parts[probe] = append(parts[probe], r)
	}
	return parts
}

// exportInParallel fans out one Export() call per partition, bounded
// by a semaphore of size maxConcurrent. The shared gRPC client (held
// inside the export func closure) handles concurrent calls via
// HTTP/2 stream multiplexing — no need for per-goroutine connections.
//
// Error semantics: returns the number of records successfully exported
// across all partitions, plus the FIRST error encountered (the others
// are logged via the OTel SDK retry path but not surfaced). A partial
// failure (3/4 partitions OK) still propagates an error so the strategy
// logs it and increments the export-errors counter — partial-success
// is still a degraded state the operator should see. onExported receives
// each partition that was exported, from the calling goroutine.
func exportInParallel(
	ctx context.Context,
	parts map[string][]otelmapper.OtelRecord,
	res *resource.Resource,
	scopeVersion string,
	startTime time.Time,
	now time.Time,
	export func(context.Context, *metricdata.ResourceMetrics) error,
	maxConcurrent int,
	onExported func([]otelmapper.OtelRecord),
	perProbeScope bool,
) (int, error) {
	type result struct {
		count int
		recs  []otelmapper.OtelRecord
		err   error
	}
	results := make(chan result, len(parts))
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup

	for _, recs := range parts {
		recs := recs // capture
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rm := buildResourceMetrics(recs, res, scopeVersion, startTime, now, perProbeScope)
			if err := export(ctx, rm); err != nil {
				results <- result{err: fmt.Errorf("export: %w", err)}
				return
			}
			results <- result{count: len(recs), recs: recs}
		}()
	}

	wg.Wait()
	close(results)

	total := 0
	var firstErr error
	for r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		total += r.count
		if onExported != nil {
			onExported(r.recs)
		}
	}
	return total, firstErr
}

// buildResourceMetrics groups OtelRecords into the SDK's
// ResourceMetrics shape: one Metric per (name, unit, type) triple, with
// all variants on attributes folded into the metric's data points.
//
// In per-probe mode the records are additionally split into one
// instrumentation scope per probe type (senhub.probe.<type>, ordered by
// first appearance), with records lacking a probe_type falling into the
// agent scope. When disabled, everything goes out under the single
// strategy scope.
//
// Type → Aggregation mapping (per OTel spec):
//
//	counter        → Sum{Monotonic}
//	updowncounter  → Sum{!Monotonic}
//	gauge          → Gauge
//	histogram      → Histogram built from the native payload
//	                 (OTLP-ingested explicit-bucket histograms, #659);
//	                 payload-less histogram-typed records degrade to a
//	                 Gauge on the count value rather than dropping data
//
// Temporality is stamped from the record's Temporality field (#661):
// everything the agent produces itself is cumulative (the OTel default
// and what VictoriaMetrics/Prometheus expect), while OTLP-ingested
// delta streams keep their delta temporality on re-export. Temporality
// is part of the grouping key so a (hostile) sender mixing both on one
// metric name cannot fold a delta point into a cumulative Sum.
func buildResourceMetrics(
	records []otelmapper.OtelRecord,
	res *resource.Resource,
	scopeVersion string,
	startTime time.Time,
	now time.Time,
	perProbeScope bool,
) *metricdata.ResourceMetrics {
	// No "dev" fallback: an empty scope version is omitted, and a version
	// here would become an otel_scope_version label on every series.
	if !perProbeScope {
		return &metricdata.ResourceMetrics{
			Resource: res,
			ScopeMetrics: []metricdata.ScopeMetrics{
				{
					Scope: instrumentation.Scope{
						Name:    scopeName,
						Version: scopeVersion,
					},
					Metrics: groupMetrics(records, startTime, now),
				},
			},
		}
	}

	byScope := map[string][]otelmapper.OtelRecord{}
	var scopeOrder []string
	for _, r := range records {
		name := probeScopeName(r.ProbeType)
		if _, seen := byScope[name]; !seen {
			scopeOrder = append(scopeOrder, name)
		}
		byScope[name] = append(byScope[name], r)
	}

	scopeMetrics := make([]metricdata.ScopeMetrics, 0, len(scopeOrder))
	for _, name := range scopeOrder {
		scopeMetrics = append(scopeMetrics, metricdata.ScopeMetrics{
			Scope: instrumentation.Scope{
				Name:    name,
				Version: scopeVersion,
			},
			Metrics: groupMetrics(byScope[name], startTime, now),
		})
	}

	return &metricdata.ResourceMetrics{
		Resource:     res,
		ScopeMetrics: scopeMetrics,
	}
}

// probeScopeName derives the per-probe scope name from a record's
// probe type: lowercased, with every character outside [a-z0-9_]
// replaced by "_", so the name stays a valid OTel scope name (and a
// valid label value) regardless of what the probe definition allows.
// An empty probe type maps to the agent scope.
func probeScopeName(probeType string) string {
	if probeType == "" {
		return agentProbeScopeName
	}
	b := make([]byte, 0, len("senhub.probe.")+len(probeType))
	b = append(b, "senhub.probe."...)
	for i := 0; i < len(probeType); i++ {
		c := probeType[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
			b = append(b, c)
		case c >= 'A' && c <= 'Z':
			b = append(b, c+('a'-'A'))
		default:
			b = append(b, '_')
		}
	}
	return string(b)
}

// groupMetrics folds records into one metricdata.Metrics per
// (name, unit, type, temporality) key, in first-appearance order.
func groupMetrics(records []otelmapper.OtelRecord, startTime, now time.Time) []metricdata.Metrics {
	type metricKey struct {
		name        string
		unit        string
		typ         string
		temporality string
	}
	type metricGroup struct {
		key         metricKey
		description string
		points      []otelmapper.OtelRecord
	}

	groups := map[metricKey]*metricGroup{}
	var order []metricKey
	for _, r := range records {
		k := metricKey{name: r.Name, unit: r.Unit, typ: r.Type, temporality: r.Temporality}
		g, ok := groups[k]
		if !ok {
			g = &metricGroup{key: k, description: r.Description}
			groups[k] = g
			order = append(order, k)
		} else if g.description == "" && r.Description != "" {
			g.description = r.Description
		}
		g.points = append(g.points, r)
	}

	metrics := make([]metricdata.Metrics, 0, len(order))
	for _, k := range order {
		g := groups[k]
		metrics = append(metrics, metricdata.Metrics{
			Name:        g.key.name,
			Description: g.description,
			Unit:        g.key.unit,
			Data:        buildAggregation(g.key.typ, g.key.temporality, g.points, startTime, now),
		})
	}
	return metrics
}

// exportedAsGauge reports whether buildAggregation exports a record of
// this type as a gauge. It must stay the mirror of that switch: a type
// it does not know is exported as a gauge, and is kept alive as one.
func exportedAsGauge(otelType string) bool {
	switch otelType {
	case "counter", "updowncounter", "histogram":
		return false
	default:
		return true
	}
}

// buildAggregation produces the SDK Aggregation matching the OTel type
// and temporality. Always uses float64 — the agent's internal
// representation is float-typed and our metric semantics don't require
// int storage.
func buildAggregation(otelType, temporality string, points []otelmapper.OtelRecord, startTime, now time.Time) metricdata.Aggregation {
	dps := make([]metricdata.DataPoint[float64], 0, len(points))
	for _, p := range points {
		dps = append(dps, metricdata.DataPoint[float64]{
			Attributes: attributeSet(p.Attributes),
			StartTime:  startTime,
			Time:       pointTime(p, now),
			Value:      p.Value,
		})
	}

	switch otelType {
	case "counter":
		return metricdata.Sum[float64]{
			DataPoints:  dps,
			Temporality: sdkTemporality(temporality),
			IsMonotonic: true,
		}
	case "updowncounter":
		return metricdata.Sum[float64]{
			DataPoints:  dps,
			Temporality: sdkTemporality(temporality),
			IsMonotonic: false,
		}
	case "histogram":
		if agg, ok := buildHistogramAggregation(points, temporality, startTime, now); ok {
			return agg
		}
		// No record in the group carried a payload — degrade to a gauge
		// on the scalar count values rather than dropping the series.
		return metricdata.Gauge[float64]{DataPoints: dps}
	default:
		// "gauge" and unknown types both fall through here. Unknown
		// types are emitted as gauges — the receiver sees the data,
		// just without the explicit cumulative semantics. Better than
		// dropping the metric outright and forcing the consumer to
		// debug a missing series.
		return metricdata.Gauge[float64]{DataPoints: dps}
	}
}

// buildHistogramAggregation builds the native SDK Histogram aggregation
// from records carrying an explicit-bucket payload (OTLP-ingested). One
// HistogramDataPoint per record: Count/Sum/Bounds/BucketCounts straight
// from the payload, Min/Max wrapped in metricdata.NewExtrema when the
// sender provided them. A record without payload inside a
// histogram-typed group (defensive; the resolver types payload-less
// records as gauge) is emitted as a count-only point with the single
// implicit +Inf bucket so it is never silently dropped. Returns ok=false
// when NO record has a payload — the caller then falls back to Gauge.
func buildHistogramAggregation(points []otelmapper.OtelRecord, temporality string, startTime, now time.Time) (metricdata.Aggregation, bool) {
	hasPayload := false
	for _, p := range points {
		if p.Histogram != nil {
			hasPayload = true
			break
		}
	}
	if !hasPayload {
		return nil, false
	}

	hdps := make([]metricdata.HistogramDataPoint[float64], 0, len(points))
	for _, p := range points {
		hdp := metricdata.HistogramDataPoint[float64]{
			Attributes: attributeSet(p.Attributes),
			StartTime:  startTime,
			Time:       pointTime(p, now),
		}
		h := p.Histogram
		if h == nil {
			count := uint64(p.Value)
			hdp.Count = count
			hdp.BucketCounts = []uint64{count}
			hdps = append(hdps, hdp)
			continue
		}
		hdp.Count = h.Count
		hdp.Bounds = h.ExplicitBounds
		hdp.BucketCounts = h.BucketCounts
		if h.Sum != nil {
			hdp.Sum = *h.Sum
		}
		if h.Min != nil {
			hdp.Min = metricdata.NewExtrema(*h.Min)
		}
		if h.Max != nil {
			hdp.Max = metricdata.NewExtrema(*h.Max)
		}
		hdps = append(hdps, hdp)
	}
	return metricdata.Histogram[float64]{
		Temporality: sdkTemporality(temporality),
		DataPoints:  hdps,
	}, true
}

// sdkTemporality maps the record-level temporality marker onto the SDK
// enum. Anything but an explicit delta is cumulative — the pipeline
// default and the pre-#661 behavior for every metric the agent
// produces itself.
func sdkTemporality(temporality string) metricdata.Temporality {
	if temporality == otelmapper.TemporalityDelta {
		return metricdata.DeltaTemporality
	}
	return metricdata.CumulativeTemporality
}

// attributeSet converts an OtelRecord's attribute map into the SDK's
// canonical attribute.Set. Sorts keys for stable encoding (the SDK
// canonicalizes internally too, but explicit sort keeps test output
// deterministic regardless of SDK internals).
func attributeSet(m map[string]string) attribute.Set {
	if len(m) == 0 {
		return *attribute.EmptySet()
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	kvs := make([]attribute.KeyValue, 0, len(keys))
	for _, k := range keys {
		kvs = append(kvs, attribute.String(k, m[k]))
	}
	return attribute.NewSet(kvs...)
}

// pointTime is when the measurement happened: the producer's own
// observation time when it gave one, the export time otherwise. Stamping
// everything with export time makes a stale series indistinguishable
// from a fresh one (#812).
func pointTime(r otelmapper.OtelRecord, now time.Time) time.Time {
	if r.ObservedAt.IsZero() {
		return now
	}
	return r.ObservedAt
}
