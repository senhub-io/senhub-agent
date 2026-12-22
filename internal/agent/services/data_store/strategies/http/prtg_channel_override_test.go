package http

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func TestPRTGPullHonoursPrivateChannelName(t *testing.T) {
	cache := NewMetricCache(5*time.Minute, logger.NewModuleLogger(createTestLogger(), "test"))
	registry := transformers.NewTransformerRegistry(createTestLogger())
	converter := NewFormatConverter(registry, logger.NewModuleLogger(createTestLogger(), "test"), cache)

	dataPoints := []datapoint.DataPoint{
		{
			Name:  "cpu.utilization",
			Value: 42.5,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: "Percentage CPU", Private: true},
			},
		},
		{
			Name:  "generic_metric",
			Value: 7.0,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
			},
		},
	}

	cache.AddDataPointsWithTransformer(dataPoints, registry)

	var overrideFound bool
	var genericFound bool
	for _, channel := range converter.GetMetricsForProbe("azure_test") {
		switch channel.Channel {
		case "Percentage CPU":
			overrideFound = true
			if channel.Value != 42.5 {
				t.Fatalf("Percentage CPU value = %v, want 42.5", channel.Value)
			}
		default:
			if channel.Value == 7.0 {
				genericFound = true
			}
		}
	}

	if !overrideFound {
		t.Fatal("PRTG channel Percentage CPU not found")
	}
	if !genericFound {
		t.Fatal("metric without an override did not keep its generic channel name")
	}
}

func TestPRTGPullChannelTemplate(t *testing.T) {
	cache := NewMetricCache(5*time.Minute, logger.NewModuleLogger(createTestLogger(), "test"))
	registry := transformers.NewTransformerRegistry(createTestLogger())
	converter := NewFormatConverter(registry, logger.NewModuleLogger(createTestLogger(), "test"), cache)

	cache.AddDataPointsWithTransformer([]datapoint.DataPoint{
		{
			Name:  "a.b",
			Value: 1.0,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: "X [name]", Private: true},
			},
		},
	}, registry)

	channels := converter.GetMetricsForProbe("azure_test")
	if len(channels) != 1 {
		t.Fatalf("got %d PRTG channels, want 1", len(channels))
	}
	if channels[0].Channel != "X a.b" {
		t.Fatalf("channel name = %q, want %q", channels[0].Channel, "X a.b")
	}
}

func TestPRTGChannelTagNotPublic(t *testing.T) {
	cache := NewMetricCache(5*time.Minute, logger.NewModuleLogger(createTestLogger(), "test"))
	registry := transformers.NewTransformerRegistry(createTestLogger())
	converter := NewFormatConverter(registry, logger.NewModuleLogger(createTestLogger(), "test"), cache)

	cache.AddDataPointsWithTransformer([]datapoint.DataPoint{
		{
			Name:  "cpu.utilization",
			Value: 42.5,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: "Percentage CPU", Private: true},
			},
		},
	}, registry)

	metrics := converter.GetSenHubMetricsForProbe("azure_test")
	if len(metrics) == 0 {
		t.Fatal("no cached metrics returned")
	}
	for i, metric := range metrics {
		if _, exists := metric.Tags["prtg_metric_id"]; exists {
			t.Fatalf("metric %d exposes private tag prtg_metric_id", i)
		}
	}
}

func TestPRTGPullPreservesNonASCIIChannelName(t *testing.T) {
	cache := NewMetricCache(5*time.Minute, logger.NewModuleLogger(createTestLogger(), "test"))
	registry := transformers.NewTransformerRegistry(createTestLogger())
	converter := NewFormatConverter(registry, logger.NewModuleLogger(createTestLogger(), "test"), cache)

	const channelName = "Requêtes (Deprecated) : a b"

	cache.AddDataPointsWithTransformer([]datapoint.DataPoint{
		{
			Name:  "requests",
			Value: 3.0,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: channelName, Private: true},
			},
		},
	}, registry)

	channels := converter.GetMetricsForProbe("azure_test")
	if len(channels) != 1 {
		t.Fatalf("got %d PRTG channels, want 1", len(channels))
	}
	if channels[0].Channel != channelName {
		t.Fatalf("channel name = %q, want %q", channels[0].Channel, channelName)
	}
}
