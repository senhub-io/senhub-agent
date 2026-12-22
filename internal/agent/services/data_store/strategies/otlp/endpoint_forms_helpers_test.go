package otlp

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	collectormetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"

	"senhub-agent.go/internal/agent/services/configuration"
)

// serveOn starts a fake collector and registers its cleanup.
func serveOn(t *testing.T, protocol, network, address string) (*fakeCollector, net.Listener) {
	t.Helper()

	ln, err := net.Listen(network, address)
	if err != nil {
		return nil, nil
	}
	t.Cleanup(func() { _ = ln.Close() })

	c := &fakeCollector{protocol: "grpc", allow: -1}
	if protocol == "http" {
		c.protocol = "http"
	}

	switch protocol {
	case "grpc":
		srv := grpc.NewServer()
		collectormetricspb.RegisterMetricsServiceServer(srv, &fakeMetricsService{c: c})
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(srv.Stop)
	case "http":
		srv := &http.Server{
			Handler:           http.HandlerFunc(c.serveHTTP),
			ReadHeaderTimeout: time.Second,
		}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
	}

	return c, ln
}

// exportTo exports one int64 gauge point to the given endpoint.
func exportTo(t *testing.T, protocol, endpoint string) error {
	t.Helper()

	cfg, err := ParseConfig(configuration.StorageConfigParams{
		"endpoint": endpoint,
		"protocol": protocol,
		"tls":      map[string]interface{}{"enabled": false},
		"retry":    map[string]interface{}{"enabled": false},
	})
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var exporter sdkmetric.Exporter
	exporter, err = buildMetricExporter(ctx, cfg)
	if err != nil {
		t.Fatalf("build metric exporter: %v", err)
	}

	exportErr := exporter.Export(ctx, &metricdata.ResourceMetrics{
		Resource: resource.Empty(),
		ScopeMetrics: []metricdata.ScopeMetrics{
			{
				Metrics: []metricdata.Metrics{
					{
						Name: "test_gauge",
						Data: metricdata.Gauge[int64]{
							DataPoints: []metricdata.DataPoint[int64]{
								{Value: 1},
							},
						},
					},
				},
			},
		},
	})
	_ = exporter.Shutdown(ctx)

	return exportErr
}
