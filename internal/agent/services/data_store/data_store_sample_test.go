package data_store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

import (
	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/datasample"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func newSampleTestStore(t *testing.T, provider *MockConfigProvider, strategies ...SyncStrategy) *dataStore {
	t.Helper()

	baseLogger := logger.NewLogger(&cliArgs.ParsedArgs{})
	ds := NewDataStore(&MockAgentConfig{}, provider, baseLogger).(*dataStore)
	v := strategies
	ds.strategies.Store(&v)

	return ds
}

func recordSampleTestBatch(t *testing.T, ds *dataStore, router *MockStrategyRouter, points ...datapoint.DataPoint) {
	t.Helper()

	callback := ds.GetCallback()
	if err := callback(points, router); err != nil {
		t.Fatalf("callback returned an error: %v", err)
	}
}

func newSampleTestPoint(name, probeName, probeType string, value float64, extraTags ...tags.Tag) datapoint.DataPoint {
	pointTags := []tags.Tag{
		{Key: "probe_name", Value: probeName},
		{Key: "probe_type", Value: probeType},
	}
	pointTags = append(pointTags, extraTags...)

	return datapoint.DataPoint{
		Name:      name,
		Timestamp: time.Now(),
		Value:     value,
		Tags:      pointTags,
	}
}

func TestGetCallback_RecordsASampleWithTheRoutedOutputs(t *testing.T) {
	datasample.Default().Reset()
	t.Cleanup(func() { datasample.Default().Reset() })

	prtg := &MockStrategy{name: "prtg"}
	otlp := &MockStrategy{name: "otlp"}
	event := &MockStrategy{name: "event"}
	ds := newSampleTestStore(t, &MockConfigProvider{}, prtg, otlp, event)
	router := &MockStrategyRouter{targets: []string{"prtg", "otlp"}}

	recordSampleTestBatch(t, ds, router, newSampleTestPoint(
		"cpu.usage",
		"cpu-main",
		"cpu",
		12.5,
		tags.Tag{Key: "core", Value: "0"},
	))

	snapshot := datasample.Default().Snapshot("cpu-main", 20)
	if len(snapshot) != 1 {
		t.Fatalf("expected one sampled probe, got %d", len(snapshot))
	}
	if snapshot[0].Type != "cpu" {
		t.Errorf("expected probe type cpu, got %q", snapshot[0].Type)
	}
	if len(snapshot[0].Points) != 1 {
		t.Fatalf("expected one sampled point, got %d", len(snapshot[0].Points))
	}

	point := snapshot[0].Points[0]
	if point.Value != 12.5 {
		t.Errorf("expected value 12.5, got %v", point.Value)
	}
	if point.Attributes["core"] != "0" {
		t.Errorf("expected core attribute 0, got %q", point.Attributes["core"])
	}
	if strings.Join(point.Outputs, ",") != "otlp,prtg" {
		t.Errorf("expected sorted outputs otlp,prtg, got %v", point.Outputs)
	}

	if len(prtg.dataPoints) != 1 {
		t.Errorf("expected prtg to receive one batch, got %d", len(prtg.dataPoints))
	}
	if len(otlp.dataPoints) != 1 {
		t.Errorf("expected otlp to receive one batch, got %d", len(otlp.dataPoints))
	}
	if len(event.dataPoints) != 0 {
		t.Errorf("expected event to receive no batches, got %d", len(event.dataPoints))
	}
}

func TestGetCallback_SampleCarriesConfiguredTags(t *testing.T) {
	datasample.Default().Reset()
	t.Cleanup(func() { datasample.Default().Reset() })

	cfg := configuration.ConfigurationData{}
	cfg.Agent.GlobalTags = map[string]string{"site": "paris"}
	provider := &MockConfigProvider{config: cfg}
	sink := &MockStrategy{name: "sink"}
	ds := newSampleTestStore(t, provider, sink)
	router := &MockStrategyRouter{targets: []string{"sink"}}

	recordSampleTestBatch(t, ds, router, newSampleTestPoint("cpu.usage", "cpu-main", "cpu", 1))

	snapshot := datasample.Default().Snapshot("cpu-main", 20)
	if len(snapshot) != 1 || len(snapshot[0].Points) != 1 {
		t.Fatalf("expected one probe with one point, got %#v", snapshot)
	}
	if snapshot[0].Points[0].Attributes["site"] != "paris" {
		t.Errorf("expected site attribute paris, got %q", snapshot[0].Points[0].Attributes["site"])
	}
}

func TestGetCallback_SampleMasksSecretTags(t *testing.T) {
	datasample.Default().Reset()
	t.Cleanup(func() { datasample.Default().Reset() })

	sink := &MockStrategy{name: "sink"}
	ds := newSampleTestStore(t, &MockConfigProvider{}, sink)
	router := &MockStrategyRouter{targets: []string{"sink"}}

	recordSampleTestBatch(t, ds, router, newSampleTestPoint(
		"cpu.usage",
		"cpu-main",
		"cpu",
		1,
		tags.Tag{Key: "password", Value: "p-SECRET"},
		tags.Tag{Key: "endpoint", Value: "https://u:pw-SECRET@example.invalid/"}, // #nosec G101 -- masking fixture, not a credential
	))

	snapshot := datasample.Default().Snapshot("", 20)
	if len(snapshot) != 1 || len(snapshot[0].Points) != 1 {
		t.Fatalf("expected one probe with one point, got %#v", snapshot)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("could not marshal snapshot: %v", err)
	}
	if strings.Contains(string(encoded), "SECRET") {
		t.Errorf("snapshot contains an unmasked secret: %s", encoded)
	}
}

func TestOnConfigRefreshed_ForgetsTheSampleOfARetiredProbe(t *testing.T) {
	datasample.Default().Reset()
	t.Cleanup(func() { datasample.Default().Reset() })

	ds := newTestDataStoreWithEmptyConfig(t)
	provider := ds.configProvider.(*MockConfigProvider)
	provider.config = configuration.ConfigurationData{
		StorageConfig: []configuration.StorageConfig{{Name: "sink"}},
		Probes: []configuration.ProbeConfig{
			{Name: "Gone", Type: "memory"},
			{Name: "kept", Type: "cpu"},
		},
	}
	ds.OnConfigRefreshed("initial")

	sink := &MockStrategy{name: "sink"}
	v := []SyncStrategy{sink}
	ds.strategies.Store(&v)
	router := &MockStrategyRouter{targets: []string{"sink"}}

	recordSampleTestBatch(
		t,
		ds,
		router,
		newSampleTestPoint("memory.usage", "Gone", "memory", 1),
		newSampleTestPoint("cpu.usage", "kept", "cpu", 2),
	)

	provider.config.Probes = []configuration.ProbeConfig{{Name: "kept", Type: "cpu"}}
	ds.OnConfigRefreshed("changed")

	snapshot := datasample.Default().Snapshot("", 20)
	if len(snapshot) != 1 {
		t.Fatalf("expected only the kept probe, got %#v", snapshot)
	}
	if snapshot[0].Name != "kept" {
		t.Errorf("expected only probe kept, got %q", snapshot[0].Name)
	}
}

func TestSampleOtelName_UnknownProbeType(t *testing.T) {
	datasample.Default().Reset()
	t.Cleanup(func() { datasample.Default().Reset() })

	ds := newTestDataStoreWithEmptyConfig(t)
	if name := ds.sampleOtelName("no-such-probe-type", "x"); name != "" {
		t.Errorf("expected an empty OTel name, got %q", name)
	}
}
