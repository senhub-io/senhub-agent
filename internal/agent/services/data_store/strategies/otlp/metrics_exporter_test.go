package otlp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

// fakeDefs is a map-backed DefinitionLookup used to drive otelmapper.Resolve
// without loading actual YAML.
type fakeDefs struct {
	defs map[string]*transformers.ProbeDefinition
}

func (f *fakeDefs) GetProbeDefinition(probeType string) *transformers.ProbeDefinition {
	return f.defs[probeType]
}

// newCounterDef returns a probe definition with a single counter metric
// `cpu_user_time` mapped to OTel `system.cpu.time` (counter, unit "s").
func newCounterDef() *transformers.ProbeDefinition {
	return &transformers.ProbeDefinition{
		ProbeName: "cpu",
		Metrics: []transformers.MetricDefinition{
			{
				Name:        "cpu_user_time",
				Unit:        "s",
				Description: "User CPU time",
				Otel: &transformers.OtelMapping{
					Name: "system.cpu.time",
					Unit: "s",
					Type: "counter",
					Attributes: map[string]string{
						"cpu.mode": "user",
					},
				},
			},
		},
	}
}

func newGaugeDef() *transformers.ProbeDefinition {
	return &transformers.ProbeDefinition{
		ProbeName: "cpu",
		Metrics: []transformers.MetricDefinition{
			{
				Name:        "cpu_utilization",
				Unit:        "%",
				Description: "CPU utilization",
				Otel: &transformers.OtelMapping{
					Name: "system.cpu.utilization",
					Unit: "1",
					Type: "gauge",
				},
			},
		},
	}
}

func TestPushMetrics_BuildsResourceMetricsWithCounter(t *testing.T) {
	store := newMetricStore()
	identity := []tags.Tag{
		{Key: "probe_name", Value: "host-a"},
		{Key: "probe_type", Value: "cpu"},
	}
	beforeUpsert := time.Now()
	store.upsert(datapoint.DataPoint{Name: "cpu_user_time", Value: 42, Tags: identity})

	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{
		"cpu": newCounterDef(),
	}}
	res := resource.NewSchemaless()

	var captured *metricdata.ResourceMetrics
	export := func(_ context.Context, rm *metricdata.ResourceMetrics) error {
		captured = rm
		return nil
	}

	startTime := time.Unix(1700000000, 0)
	now := time.Unix(1700000010, 0)

	count, err := pushMetrics(context.Background(), store, defs, res, "1.2.3",
		startTime, now, otelmapper.DefaultResolveOptions(), nil, nil, export, nil, 1)
	if err != nil {
		t.Fatalf("pushMetrics: %v", err)
	}
	if count != 1 {
		t.Errorf("count=%d, want 1", count)
	}
	if captured == nil {
		t.Fatal("export not called")
	}
	if got := len(captured.ScopeMetrics); got != 1 {
		t.Fatalf("ScopeMetrics len=%d", got)
	}
	if got := captured.ScopeMetrics[0].Scope.Version; got != "1.2.3" {
		t.Errorf("Scope.Version=%q", got)
	}
	if got := len(captured.ScopeMetrics[0].Metrics); got != 1 {
		t.Fatalf("Metrics len=%d", got)
	}
	m := captured.ScopeMetrics[0].Metrics[0]
	if m.Name != "system.cpu.time" || m.Unit != "s" {
		t.Errorf("metric=%+v", m)
	}
	sum, ok := m.Data.(metricdata.Sum[float64])
	if !ok {
		t.Fatalf("Data is %T, want Sum[float64]", m.Data)
	}
	if !sum.IsMonotonic {
		t.Error("counter should be monotonic")
	}
	if sum.Temporality != metricdata.CumulativeTemporality {
		t.Errorf("temporality=%v", sum.Temporality)
	}
	if got := len(sum.DataPoints); got != 1 {
		t.Fatalf("DataPoints len=%d", got)
	}
	dp := sum.DataPoints[0]
	if dp.Value != 42 {
		t.Errorf("value=%v", dp.Value)
	}
	if !dp.StartTime.Equal(startTime) {
		t.Errorf("StartTime=%v", dp.StartTime)
	}
	// Since #812 a datapoint is stamped with WHEN IT WAS MEASURED, not
	// when it was exported: the store recorded the observation at upsert,
	// so the point carries that instant and not the `now` handed to the
	// exporter. Re-exporting stored series with export time is what let a
	// removed target keep publishing 0 with fresh timestamps.
	if dp.Time.Equal(now) {
		t.Error("Time is the export time; it must be the observation time (#812)")
	}
	if dp.Time.IsZero() {
		t.Error("Time is zero: the observation time was lost on the way out")
	}
	if dp.Time.Before(beforeUpsert) || dp.Time.After(time.Now()) {
		t.Errorf("Time=%v is outside the window in which the value was stored", dp.Time)
	}
}

func TestPushMetrics_BuildsResourceMetricsWithGauge(t *testing.T) {
	store := newMetricStore()
	identity := []tags.Tag{
		{Key: "probe_name", Value: "host-a"},
		{Key: "probe_type", Value: "cpu"},
	}
	// 50% raw, after % → ratio conversion the OtelRecord value is 0.5.
	store.upsert(datapoint.DataPoint{
		Name:  "cpu_utilization",
		Value: 50,
		Tags:  append(identity, tags.Tag{Key: "unit", Value: "%"}),
	})

	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{
		"cpu": newGaugeDef(),
	}}

	var captured *metricdata.ResourceMetrics
	count, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, rm *metricdata.ResourceMetrics) error {
			captured = rm
			return nil
		}, nil, 1)
	if err != nil {
		t.Fatalf("pushMetrics: %v", err)
	}
	if count != 1 {
		t.Errorf("count=%d", count)
	}
	g, ok := captured.ScopeMetrics[0].Metrics[0].Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("Data is %T, want Gauge[float64]", captured.ScopeMetrics[0].Metrics[0].Data)
	}
	if g.DataPoints[0].Value != 0.5 {
		t.Errorf("value=%v, want 0.5 (after %% → ratio)", g.DataPoints[0].Value)
	}
}

func TestPushMetrics_NoStoredMetricsIsNoOp(t *testing.T) {
	store := newMetricStore()
	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{}}

	called := false
	count, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, _ *metricdata.ResourceMetrics) error {
			called = true
			return nil
		}, nil, 1)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if count != 0 {
		t.Errorf("count=%d", count)
	}
	if called {
		t.Errorf("export called on empty store")
	}
}

func TestPushMetrics_MissingProbeDefTriggersHandlerAndContinues(t *testing.T) {
	store := newMetricStore()
	identity := []tags.Tag{
		{Key: "probe_name", Value: "x"},
		{Key: "probe_type", Value: "unknown-probe"},
	}
	store.upsert(datapoint.DataPoint{Name: "m", Value: 1, Tags: identity})

	// Add one with a known def so we can verify the export still runs
	// for the others.
	identity2 := []tags.Tag{
		{Key: "probe_name", Value: "y"},
		{Key: "probe_type", Value: "cpu"},
	}
	store.upsert(datapoint.DataPoint{Name: "cpu_user_time", Value: 5, Tags: identity2})

	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{
		"cpu": newCounterDef(),
	}}

	var (
		mu      sync.Mutex
		handled []string
	)
	handler := func(m otelmapper.CacheMetric, err error) {
		mu.Lock()
		handled = append(handled, m.ProbeType+":"+m.MetricName)
		mu.Unlock()
	}

	var capturedCount int
	count, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, rm *metricdata.ResourceMetrics) error {
			capturedCount = len(rm.ScopeMetrics[0].Metrics)
			return nil
		}, handler, 1)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("count=%d, want 1 (only cpu mapped)", count)
	}
	if capturedCount != 1 {
		t.Errorf("captured Metrics len=%d", capturedCount)
	}
	if len(handled) != 1 || handled[0] != "unknown-probe:m" {
		t.Errorf("handler calls=%v, want exactly unknown-probe:m", handled)
	}
}

func TestPushMetrics_ExportErrorPropagates(t *testing.T) {
	store := newMetricStore()
	identity := []tags.Tag{
		{Key: "probe_name", Value: "host"},
		{Key: "probe_type", Value: "cpu"},
	}
	store.upsert(datapoint.DataPoint{Name: "cpu_user_time", Value: 1, Tags: identity})

	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{
		"cpu": newCounterDef(),
	}}

	expected := errors.New("collector down")
	_, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, _ *metricdata.ResourceMetrics) error { return expected },
		nil, 1)
	if err == nil || !errors.Is(err, expected) {
		t.Errorf("err=%v, want wrapped %v", err, expected)
	}
}

func TestPushMetrics_GlobalTagsStrippedFromMetricAttributes(t *testing.T) {
	// A global_tag ("site") is enriched onto the datapoint like any tag.
	// It rides on the Resource, so pushMetrics must strip it from the
	// per-metric attributes when globalTagKeys names it (issue #202).
	store := newMetricStore()
	store.upsert(datapoint.DataPoint{
		Name:  "cpu_utilization",
		Value: 50,
		Tags: []tags.Tag{
			{Key: "probe_name", Value: "host-a"},
			{Key: "probe_type", Value: "cpu"},
			{Key: "site", Value: "paris"},
			{Key: "unit", Value: "%"},
		},
	})
	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{"cpu": newGaugeDef()}}

	var captured *metricdata.ResourceMetrics
	_, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(),
		otelmapper.ResolveOptions{IncludeProbeTags: true},
		map[string]bool{"site": true},
		nil,
		func(_ context.Context, rm *metricdata.ResourceMetrics) error { captured = rm; return nil },
		nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	g := captured.ScopeMetrics[0].Metrics[0].Data.(metricdata.Gauge[float64])
	attrs := g.DataPoints[0].Attributes
	if _, ok := attrs.Value(attribute.Key("site")); ok {
		t.Error("global_tag 'site' must be stripped from metric attributes (it lives on the Resource)")
	}
	if _, ok := attrs.Value(attribute.Key("probe_name")); !ok {
		t.Error("probe_name must remain a metric attribute")
	}
}

func TestBuildResourceMetrics_GroupsByNameUnitType(t *testing.T) {
	now := time.Unix(1700000000, 0)
	startTime := time.Unix(1699999000, 0)

	records := []otelmapper.OtelRecord{
		{Name: "system.cpu.time", Unit: "s", Type: "counter", Value: 1, Attributes: map[string]string{"mode": "user"}},
		{Name: "system.cpu.time", Unit: "s", Type: "counter", Value: 2, Attributes: map[string]string{"mode": "sys"}},
		{Name: "system.memory.usage", Unit: "By", Type: "gauge", Value: 100},
	}
	rm := buildResourceMetrics(records, resource.NewSchemaless(), "1.0", startTime, now, false)

	if got := len(rm.ScopeMetrics[0].Metrics); got != 2 {
		t.Fatalf("Metrics len=%d, want 2 (one per name+unit+type)", got)
	}
	cpuTime := rm.ScopeMetrics[0].Metrics[0]
	if cpuTime.Name != "system.cpu.time" {
		t.Errorf("first metric name=%q", cpuTime.Name)
	}
	sum := cpuTime.Data.(metricdata.Sum[float64])
	if got := len(sum.DataPoints); got != 2 {
		t.Errorf("CPU time DataPoints=%d, want 2 (variant by mode)", got)
	}
}

// TestBuildResourceMetrics_NoScopeVersion checks the metric scope carries no
// version: a backend turns it into an otel_scope_version label of every
// series, and each upgrade would recreate them all.
func TestBuildResourceMetrics_NoScopeVersion(t *testing.T) {
	rm := buildResourceMetrics(
		[]otelmapper.OtelRecord{{Name: "x", Unit: "1", Type: "gauge", Value: 1}},
		resource.NewSchemaless(),
		"",
		time.Now(), time.Now(),
		false,
	)
	if got := rm.ScopeMetrics[0].Scope.Version; got != "" {
		t.Errorf("Scope.Version=%q, want empty", got)
	}
}

// TestMetricsResourceCarriesNoVersion checks the metrics resource leaves out
// service.version while the one logs and traces use keeps it.
func TestMetricsResourceCarriesNoVersion(t *testing.T) {
	cfg := ResourceConfig{ServiceName: "senhub-agent"}
	full := buildResource(cfg, "0.6.4", nil, nil)
	metrics := buildResource(cfg, "", nil, nil)
	if v, ok := full.Set().Value(resourceKeyServiceVersion); !ok || v.AsString() != "0.6.4" {
		t.Errorf("logs/traces resource lost service.version: %v", full.Attributes())
	}
	if _, ok := metrics.Set().Value(resourceKeyServiceVersion); ok {
		t.Errorf("metrics resource carries service.version: %v", metrics.Attributes())
	}
}

func TestBuildAggregation_TypeMapping(t *testing.T) {
	now := time.Now()
	rec := otelmapper.OtelRecord{Name: "x", Unit: "1", Value: 1}

	if _, ok := buildAggregation("counter", "", []otelmapper.OtelRecord{rec}, now, now).(metricdata.Sum[float64]); !ok {
		t.Error("counter should be Sum")
	}
	if a := buildAggregation("counter", "", []otelmapper.OtelRecord{rec}, now, now); !a.(metricdata.Sum[float64]).IsMonotonic {
		t.Error("counter should be monotonic")
	}
	if a := buildAggregation("updowncounter", "", []otelmapper.OtelRecord{rec}, now, now); a.(metricdata.Sum[float64]).IsMonotonic {
		t.Error("updowncounter should NOT be monotonic")
	}
	if _, ok := buildAggregation("gauge", "", []otelmapper.OtelRecord{rec}, now, now).(metricdata.Gauge[float64]); !ok {
		t.Error("gauge should be Gauge")
	}
	// A histogram-typed record WITHOUT payload falls back to Gauge on the
	// scalar count — better than dropping (native path needs the payload).
	if _, ok := buildAggregation("histogram", "", []otelmapper.OtelRecord{rec}, now, now).(metricdata.Gauge[float64]); !ok {
		t.Error("payload-less histogram should fall back to Gauge")
	}
	// Unknown types fall back to Gauge — better than dropping.
	if _, ok := buildAggregation("bogus", "", []otelmapper.OtelRecord{rec}, now, now).(metricdata.Gauge[float64]); !ok {
		t.Error("unknown type should fall back to Gauge")
	}
}

func TestBuildAggregation_HistogramNative(t *testing.T) {
	now := time.Unix(1700000010, 0)
	start := time.Unix(1700000000, 0)
	sum, minV, maxV := 4.2, 0.05, 0.9
	rec := otelmapper.OtelRecord{
		Name: "http.server.duration", Unit: "s", Type: "histogram", Value: 6,
		Attributes: map[string]string{"probe_name": "edge_in"},
		Histogram: &datapoint.HistogramValue{
			Count:          6,
			Sum:            &sum,
			Min:            &minV,
			Max:            &maxV,
			BucketCounts:   []uint64{1, 2, 3},
			ExplicitBounds: []float64{0.1, 0.5},
		},
	}

	agg := buildAggregation("histogram", "", []otelmapper.OtelRecord{rec}, start, now)
	h, ok := agg.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("aggregation is %T, want Histogram[float64]", agg)
	}
	if h.Temporality != metricdata.CumulativeTemporality {
		t.Errorf("temporality=%v, want cumulative", h.Temporality)
	}
	if len(h.DataPoints) != 1 {
		t.Fatalf("DataPoints len=%d, want 1", len(h.DataPoints))
	}
	dp := h.DataPoints[0]
	if dp.Count != 6 {
		t.Errorf("Count=%d, want 6", dp.Count)
	}
	if dp.Sum != 4.2 {
		t.Errorf("Sum=%v, want 4.2", dp.Sum)
	}
	if len(dp.Bounds) != 2 || dp.Bounds[0] != 0.1 || dp.Bounds[1] != 0.5 {
		t.Errorf("Bounds=%v, want [0.1 0.5]", dp.Bounds)
	}
	if len(dp.BucketCounts) != 3 || dp.BucketCounts[0] != 1 || dp.BucketCounts[1] != 2 || dp.BucketCounts[2] != 3 {
		t.Errorf("BucketCounts=%v, want [1 2 3] (per-bucket, non-cumulative)", dp.BucketCounts)
	}
	if v, ok := dp.Min.Value(); !ok || v != 0.05 {
		t.Errorf("Min=%v ok=%v, want 0.05", v, ok)
	}
	if v, ok := dp.Max.Value(); !ok || v != 0.9 {
		t.Errorf("Max=%v ok=%v, want 0.9", v, ok)
	}
	if !dp.StartTime.Equal(start) || !dp.Time.Equal(now) {
		t.Errorf("StartTime/Time=%v/%v, want %v/%v", dp.StartTime, dp.Time, start, now)
	}
	if _, ok := dp.Attributes.Value(attribute.Key("probe_name")); !ok {
		t.Error("probe_name attribute missing on histogram data point")
	}
}

func TestBuildAggregation_HistogramOptionalsAbsent(t *testing.T) {
	now := time.Now()
	rec := otelmapper.OtelRecord{
		Name: "h", Unit: "s", Type: "histogram", Value: 2,
		Histogram: &datapoint.HistogramValue{Count: 2, BucketCounts: []uint64{2}},
	}
	h, ok := buildAggregation("histogram", "", []otelmapper.OtelRecord{rec}, now, now).(metricdata.Histogram[float64])
	if !ok {
		t.Fatal("want Histogram[float64]")
	}
	dp := h.DataPoints[0]
	if dp.Sum != 0 {
		t.Errorf("absent Sum should stay zero, got %v", dp.Sum)
	}
	if _, ok := dp.Min.Value(); ok {
		t.Error("absent Min must not produce an Extrema value")
	}
	if _, ok := dp.Max.Value(); ok {
		t.Error("absent Max must not produce an Extrema value")
	}
}

func TestPushMetrics_NativeHistogramFromIngestedPoint(t *testing.T) {
	// End-to-end over the OTLP strategy internals: an otlp_ingest datapoint
	// carrying a histogram payload must come out of pushMetrics as a native
	// metricdata.Histogram, not as a gauge on the count.
	store := newMetricStore()
	sum := 1.5
	store.upsert(datapoint.DataPoint{
		Name:  "http.server.duration",
		Value: 3,
		Tags: []tags.Tag{
			{Key: "probe_name", Value: "edge_in"},
			{Key: "probe_type", Value: "otlp_receiver"},
			{Key: "metric_type", Value: otelmapper.MetricTypeOTLPIngest},
			{Key: "otel_type", Value: "histogram"},
			{Key: "unit", Value: "s"},
		},
		Histogram: &datapoint.HistogramValue{
			Count:          3,
			Sum:            &sum,
			BucketCounts:   []uint64{2, 1},
			ExplicitBounds: []float64{1},
		},
	})
	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{}}

	var captured *metricdata.ResourceMetrics
	count, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, rm *metricdata.ResourceMetrics) error {
			captured = rm
			return nil
		}, nil, 1)
	if err != nil {
		t.Fatalf("pushMetrics: %v", err)
	}
	if count != 1 {
		t.Errorf("count=%d, want 1", count)
	}
	m := captured.ScopeMetrics[0].Metrics[0]
	if m.Name != "http.server.duration" || m.Unit != "s" {
		t.Errorf("metric=%+v", m)
	}
	h, ok := m.Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("Data is %T, want Histogram[float64]", m.Data)
	}
	dp := h.DataPoints[0]
	if dp.Count != 3 || dp.Sum != 1.5 {
		t.Errorf("Count/Sum=%d/%v, want 3/1.5", dp.Count, dp.Sum)
	}
	if len(dp.Bounds) != 1 || dp.Bounds[0] != 1 {
		t.Errorf("Bounds=%v, want [1]", dp.Bounds)
	}
	if len(dp.BucketCounts) != 2 || dp.BucketCounts[0] != 2 || dp.BucketCounts[1] != 1 {
		t.Errorf("BucketCounts=%v, want [2 1]", dp.BucketCounts)
	}
}

func TestBuildAggregation_DeltaTemporality(t *testing.T) {
	now := time.Now()
	rec := otelmapper.OtelRecord{Name: "x", Unit: "1", Value: 1}

	delta := otelmapper.TemporalityDelta
	if a := buildAggregation("counter", delta, []otelmapper.OtelRecord{rec}, now, now); a.(metricdata.Sum[float64]).Temporality != metricdata.DeltaTemporality {
		t.Error("delta counter should carry DeltaTemporality")
	}
	if a := buildAggregation("updowncounter", delta, []otelmapper.OtelRecord{rec}, now, now); a.(metricdata.Sum[float64]).Temporality != metricdata.DeltaTemporality {
		t.Error("delta updowncounter should carry DeltaTemporality")
	}
	hrec := otelmapper.OtelRecord{
		Name: "h", Unit: "s", Type: "histogram", Value: 3,
		Histogram: &datapoint.HistogramValue{Count: 3, BucketCounts: []uint64{2, 1}, ExplicitBounds: []float64{0.5}},
	}
	if a := buildAggregation("histogram", delta, []otelmapper.OtelRecord{hrec}, now, now); a.(metricdata.Histogram[float64]).Temporality != metricdata.DeltaTemporality {
		t.Error("delta histogram should carry DeltaTemporality")
	}
	// Guard: anything but an explicit delta stays cumulative.
	if a := buildAggregation("counter", "", []otelmapper.OtelRecord{rec}, now, now); a.(metricdata.Sum[float64]).Temporality != metricdata.CumulativeTemporality {
		t.Error("unmarked counter should stay CumulativeTemporality")
	}
	if a := buildAggregation("counter", "bogus", []otelmapper.OtelRecord{rec}, now, now); a.(metricdata.Sum[float64]).Temporality != metricdata.CumulativeTemporality {
		t.Error("unrecognised temporality should fall back to CumulativeTemporality")
	}
}

// TestPushMetrics_DeltaTemporalityRoundTrip drives the full strategy-side
// path (#661): otlp_ingest datapoints tagged otel_temporality=delta by
// the receiver decoder must come out of pushMetrics as a delta Sum
// (still a monotonic counter, not a gauge) and a delta Histogram, with
// the control tag consumed rather than leaked as an attribute.
func TestPushMetrics_DeltaTemporalityRoundTrip(t *testing.T) {
	store := newMetricStore()
	ingestTags := func(otelType string) []tags.Tag {
		return []tags.Tag{
			{Key: "probe_name", Value: "edge_in"},
			{Key: "probe_type", Value: "otlp_receiver"},
			{Key: "metric_type", Value: otelmapper.MetricTypeOTLPIngest},
			{Key: "otel_type", Value: otelType},
			{Key: "otel_temporality", Value: otelmapper.TemporalityDelta},
			{Key: "unit", Value: "s"},
		}
	}
	store.upsert(datapoint.DataPoint{
		Name: "http.server.request.duration.sum", Value: 4, Tags: ingestTags("counter"),
	})
	store.upsert(datapoint.DataPoint{
		Name: "http.server.request.duration", Value: 3, Tags: ingestTags("histogram"),
		Histogram: &datapoint.HistogramValue{Count: 3, BucketCounts: []uint64{2, 1}, ExplicitBounds: []float64{0.5}},
	})
	defs := &fakeDefs{defs: map[string]*transformers.ProbeDefinition{}}

	var captured *metricdata.ResourceMetrics
	count, err := pushMetrics(context.Background(), store, defs, resource.NewSchemaless(), "",
		time.Now(), time.Now(), otelmapper.DefaultResolveOptions(), nil, nil,
		func(_ context.Context, rm *metricdata.ResourceMetrics) error {
			captured = rm
			return nil
		}, nil, 1)
	if err != nil {
		t.Fatalf("pushMetrics: %v", err)
	}
	if count != 2 {
		t.Errorf("count=%d, want 2", count)
	}

	byName := map[string]metricdata.Metrics{}
	for _, m := range captured.ScopeMetrics[0].Metrics {
		byName[m.Name] = m
	}
	sum, ok := byName["http.server.request.duration.sum"].Data.(metricdata.Sum[float64])
	if !ok {
		t.Fatalf("delta sum Data is %T, want Sum[float64] (must not degrade to gauge)", byName["http.server.request.duration.sum"].Data)
	}
	if sum.Temporality != metricdata.DeltaTemporality || !sum.IsMonotonic {
		t.Errorf("delta sum temporality/monotonic = %v/%v, want Delta/true", sum.Temporality, sum.IsMonotonic)
	}
	hist, ok := byName["http.server.request.duration"].Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("delta histogram Data is %T, want Histogram[float64]", byName["http.server.request.duration"].Data)
	}
	if hist.Temporality != metricdata.DeltaTemporality {
		t.Errorf("delta histogram temporality = %v, want Delta", hist.Temporality)
	}
	for _, dp := range sum.DataPoints {
		if _, leaked := dp.Attributes.Value(attribute.Key("otel_temporality")); leaked {
			t.Error("otel_temporality control tag leaked as an attribute")
		}
	}
	for _, dp := range hist.DataPoints {
		if _, leaked := dp.Attributes.Value(attribute.Key("otel_temporality")); leaked {
			t.Error("otel_temporality control tag leaked as a histogram attribute")
		}
	}
}

// TestPointTime_UsesObservationNotExportTime pins #812: a series is
// stamped with when it was measured, so a consumer can tell a fresh
// value from one restored out of the checkpoint hours ago. Stamping
// everything with export time is what let a removed target keep
// publishing 0 with fresh timestamps, holding an alert red on something
// nobody was querying any more.
func TestPointTime_UsesObservationNotExportTime(t *testing.T) {
	now := time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC)
	observed := now.Add(-3 * time.Hour)

	if got := pointTime(otelmapper.OtelRecord{ObservedAt: observed}, now); !got.Equal(observed) {
		t.Errorf("point time=%s, want the observation time %s", got, observed)
	}

	// A producer that says nothing (agent self-metrics, computed at
	// export) still gets export time.
	if got := pointTime(otelmapper.OtelRecord{}, now); !got.Equal(now) {
		t.Errorf("point time=%s, want export time %s when unobserved", got, now)
	}
}
