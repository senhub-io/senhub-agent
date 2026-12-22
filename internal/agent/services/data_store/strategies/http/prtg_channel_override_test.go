package http

import (
	"sort"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func newPRTGTestSetup(t *testing.T) (*MetricCache, *transformers.TransformerRegistry, *FormatConverter) {
	t.Helper()
	cache := NewMetricCache(5*time.Minute, logger.NewModuleLogger(createTestLogger(), "test"))
	registry := transformers.NewTransformerRegistry(createTestLogger())
	converter := NewFormatConverter(registry, logger.NewModuleLogger(createTestLogger(), "test"), cache)
	return cache, registry, converter
}

func prtgChannelNames(metrics []PRTGChannel) []string {
	names := make([]string, 0, len(metrics))
	for _, m := range metrics {
		names = append(names, m.Channel)
	}
	sort.Strings(names)
	return names
}

func TestPRTGPullKeepsTransformerNamesForPrtgMetricID(t *testing.T) {
	url := "https://shop.example.com/health"
	urlTagKey, err := tags.UrlToTagKey(url)
	if err != nil {
		t.Fatalf("UrlToTagKey: %v", err)
	}

	tests := []struct {
		name         string
		probeName    string
		probeType    string
		url          string
		prtgMetricID string
		points       []string
		want         []string
	}{
		{
			name:         "ping_gateway",
			probeName:    "gw",
			probeType:    "ping_gateway",
			prtgMetricID: "ping_gateway_[name]",
			points:       []string{"averageLatency", "packetLoss"},
			want:         []string{"Gateway Average Latency", "Gateway Packet Loss"},
		},
		{
			name:         "ping_webapp",
			probeName:    "pw",
			probeType:    "ping_webapp",
			url:          url,
			prtgMetricID: urlTagKey + "_[name]",
			points:       []string{"averageLatency", "packetLoss"},
			want:         []string{"Average Latency (https://shop.example.com/health)", "Packet Loss (https://shop.example.com/health)"},
		},
		{
			name:         "load_webapp",
			probeName:    "lw",
			probeType:    "load_webapp",
			url:          url,
			prtgMetricID: urlTagKey + "_[name]",
			points:       []string{"dnstime", "connecttime", "tlstime", "ttfb", "total_time"},
			want: []string{
				"Connect Time (https://shop.example.com/health)",
				"DNS Resolution Time (https://shop.example.com/health)",
				"TLS Handshake Time (https://shop.example.com/health)",
				"Time to First Byte (https://shop.example.com/health)",
				"Total Load Time (https://shop.example.com/health)",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cache, registry, converter := newPRTGTestSetup(t)

			points := make([]datapoint.DataPoint, 0, len(tc.points))
			for i, p := range tc.points {
				dpTags := []tags.Tag{
					{Key: "probe_name", Value: tc.probeName},
					{Key: "probe_type", Value: tc.probeType},
					{Key: "prtg_metric_id", Value: tc.prtgMetricID, Private: true},
				}
				if tc.url != "" {
					dpTags = append(dpTags, tags.Tag{Key: "url", Value: tc.url})
				}
				points = append(points, datapoint.DataPoint{
					Name:  p,
					Value: float64(i + 1),
					Tags:  dpTags,
				})
			}

			cache.AddDataPointsWithTransformer(points, registry)

			metrics := converter.GetMetricsForProbe(tc.probeName)
			got := prtgChannelNames(metrics)
			sort.Strings(tc.want)
			if len(got) != len(tc.want) {
				t.Fatalf("channel names = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("channel names = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestPRTGPullHonoursExactChannelName(t *testing.T) {
	cache, registry, converter := newPRTGTestSetup(t)

	points := []datapoint.DataPoint{
		{
			Name:  "cpu_percent",
			Value: 42.5,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_channel_exact", Value: "Percentage CPU", Private: true},
			},
		},
		{
			Name:  "generic_metric",
			Value: 7,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
			},
		},
	}
	cache.AddDataPointsWithTransformer(points, registry)

	metrics := converter.GetMetricsForProbe("azure_test")
	exactFound := false
	genericFound := false
	for _, channel := range metrics {
		if channel.Channel == "Percentage CPU" && channel.Value == 42.5 {
			exactFound = true
		}
		if channel.Value == 7.0 {
			if channel.Channel == "Percentage CPU" {
				t.Fatalf("generic point rendered as Percentage CPU")
			}
			genericFound = true
		}
	}
	if !exactFound {
		t.Fatalf("no channel named %q with value 42.5", "Percentage CPU")
	}
	if !genericFound {
		t.Fatalf("no channel with value 7")
	}
}

func TestPRTGPullExactNameHasNoTemplate(t *testing.T) {
	cache, registry, converter := newPRTGTestSetup(t)

	points := []datapoint.DataPoint{
		{
			Name:  "a.b",
			Value: 1,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_channel_exact", Value: "X [name]", Private: true},
			},
		},
	}
	cache.AddDataPointsWithTransformer(points, registry)

	metrics := converter.GetMetricsForProbe("azure_test")
	if len(metrics) != 1 {
		t.Fatalf("got %d metrics, want 1", len(metrics))
	}
	if got := metrics[0].Channel; got != "X [name]" {
		t.Fatalf("channel = %q, want %q", got, "X [name]")
	}
}

func TestPRTGPullExactWinsOverMetricID(t *testing.T) {
	cache, registry, converter := newPRTGTestSetup(t)

	points := []datapoint.DataPoint{
		{
			Name:  "state",
			Value: 1,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: "ignored_[name]", Private: true},
				{Key: "prtg_channel_exact", Value: "State", Private: true},
			},
		},
	}
	cache.AddDataPointsWithTransformer(points, registry)

	metrics := converter.GetMetricsForProbe("azure_test")
	if len(metrics) != 1 {
		t.Fatalf("got %d metrics, want 1", len(metrics))
	}
	if got := metrics[0].Channel; got != "State" {
		t.Fatalf("channel = %q, want %q", got, "State")
	}
}

func TestPRTGChannelTagsNotPublic(t *testing.T) {
	cache, registry, converter := newPRTGTestSetup(t)

	points := []datapoint.DataPoint{
		{
			Name:  "cpu_percent",
			Value: 1,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_metric_id", Value: "cpu_[name]", Private: true},
				{Key: "prtg_channel_exact", Value: "CPU", Private: true},
			},
		},
	}
	cache.AddDataPointsWithTransformer(points, registry)

	metrics := converter.GetSenHubMetricsForProbe("azure_test")
	for _, m := range metrics {
		if _, ok := m.Tags["prtg_metric_id"]; ok {
			t.Fatalf("public tags contain prtg_metric_id: %v", m.Tags)
		}
		if _, ok := m.Tags["prtg_channel_exact"]; ok {
			t.Fatalf("public tags contain prtg_channel_exact: %v", m.Tags)
		}
	}
}

func TestPRTGPullPreservesNonASCIIExactName(t *testing.T) {
	cache, registry, converter := newPRTGTestSetup(t)

	points := []datapoint.DataPoint{
		{
			Name:  "req",
			Value: 1,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: "azure_test"},
				{Key: "probe_type", Value: "azure_test"},
				{Key: "prtg_channel_exact", Value: "Requêtes (Deprecated) : a b", Private: true},
			},
		},
	}
	cache.AddDataPointsWithTransformer(points, registry)

	metrics := converter.GetMetricsForProbe("azure_test")
	if len(metrics) != 1 {
		t.Fatalf("got %d metrics, want 1", len(metrics))
	}
	if got := metrics[0].Channel; got != "Requêtes (Deprecated) : a b" {
		t.Fatalf("channel = %q, want %q", got, "Requêtes (Deprecated) : a b")
	}
}
