package otlp

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func sentinelPoint(description string) datapoint.DataPoint {
	return datapoint.DataPoint{
		Name:      "senhub.snmp.sentinel",
		Timestamp: time.Now(),
		Value:     42,
		Tags: []tags.Tag{
			{Key: "probe_name", Value: "snmp_poll"},
			{Key: "probe_type", Value: "snmp_poll"},
			{Key: "otel_type", Value: "gauge"},
		},
		Description: description,
	}
}

func exportOne(t *testing.T, description string) (candDesc string, metric metricdata.Metrics) {
	t.Helper()
	s := newMetricStore()
	s.upsert(sentinelPoint(description))
	now := time.Now()
	cands := s.snapshot(now)
	if len(cands) != 1 {
		t.Fatalf("expected 1 export candidate, got %d", len(cands))
	}
	recs, err := otelmapper.Resolve(nil, cands[0].Metric, otelmapper.ResolveOptions{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	ms := groupMetrics(recs, now, now)
	if len(ms) != 1 {
		t.Fatalf("expected 1 grouped metric, got %d", len(ms))
	}
	return cands[0].Metric.Description, ms[0]
}

func TestDescriptionSentinel_OTLP(t *testing.T) {
	candWith, mWith := exportOne(t, "SNMP sentinel\n  description")
	if candWith != "SNMP sentinel\n  description" {
		t.Fatalf("store candidate description = %q, want raw %q", candWith, "SNMP sentinel\n  description")
	}
	if mWith.Description != "SNMP sentinel description" {
		t.Fatalf("OTLP metric description = %q, want %q", mWith.Description, "SNMP sentinel description")
	}

	candNo, mNo := exportOne(t, "")
	if candNo != "" {
		t.Fatalf("store candidate description = %q, want empty", candNo)
	}
	if mNo.Description != "pass-through metric (no transformer definition)" {
		t.Fatalf("OTLP metric description = %q, want %q", mNo.Description, "pass-through metric (no transformer definition)")
	}

	if mWith.Name != "senhub.snmp.sentinel" {
		t.Fatalf("OTLP metric name = %q, want %q", mWith.Name, "senhub.snmp.sentinel")
	}
	if mWith.Name != mNo.Name {
		t.Fatalf("name changed with description: %q vs %q", mWith.Name, mNo.Name)
	}
	if mWith.Unit != mNo.Unit {
		t.Fatalf("unit changed with description: %q vs %q", mWith.Unit, mNo.Unit)
	}
}
