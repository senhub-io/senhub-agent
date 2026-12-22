package otlp

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"sync"
	"time"

	collectormetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	"google.golang.org/grpc"
	grpcgzip "google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

// metricBatchForwarder ships one batch of raw ResourceLogs to the logs
// endpoint. Two implementations, one per OTLP transport — the exact
// analogue of spanForwarder, and for the same reason: the SDK log
// exporter only accepts SDK records built from the agent's own Resource,
// so relaying an application's records through it would replace their
// identity with the agent's.
type metricBatchForwarder interface {
	forward(ctx context.Context, rm []*metricpb.ResourceMetrics) error
	close() error
}

// ── gRPC transport ───────────────────────────────────────────────────

type grpcMetricBatchForwarder struct {
	reporter *partialSuccessReporter
	conn     *grpc.ClientConn
	client   collectormetricspb.MetricsServiceClient
	headers  map[string]string
}

func newGRPCMetricBatchForwarder(cfg Config, reporter *partialSuccessReporter) (*grpcMetricBatchForwarder, error) {
	rt := resolveTransport(cfg, cfg.Metrics.SignalTransport)
	creds, _, err := tlsCredentials(rt.tls)
	if err != nil {
		return nil, fmt.Errorf("metrics relay TLS credentials: %w", err)
	}
	dialOpts := []grpc.DialOption{grpc.WithTransportCredentials(creds)}
	if cfg.Compression == "gzip" {
		dialOpts = append(dialOpts, grpc.WithDefaultCallOptions(grpc.UseCompressor(grpcgzip.Name)))
	}
	conn, err := grpc.NewClient(grpcEndpoint(rt.endpoint), dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("metrics relay gRPC client for %s: %w", rt.endpoint, err)
	}
	return &grpcMetricBatchForwarder{
		reporter: reporter,
		conn:     conn,
		client:   collectormetricspb.NewMetricsServiceClient(conn),
		headers:  rt.headers,
	}, nil
}

func (f *grpcMetricBatchForwarder) forward(ctx context.Context, rm []*metricpb.ResourceMetrics) error {
	if len(f.headers) > 0 {
		ctx = metadata.NewOutgoingContext(ctx, metadata.New(f.headers))
	}
	resp, err := f.client.Export(ctx, &collectormetricspb.ExportMetricsServiceRequest{ResourceMetrics: rm})
	if err != nil {
		return fmt.Errorf("MetricsService.Export: %w", err)
	}
	ps := resp.GetPartialSuccess()
	reportRelayRejection(f.reporter, "metrics", ps.GetRejectedDataPoints(), ps.GetErrorMessage())
	return nil
}

func (f *grpcMetricBatchForwarder) close() error {
	return f.conn.Close()
}

// ── HTTP transport ───────────────────────────────────────────────────

type httpMetricBatchForwarder struct {
	reporter *partialSuccessReporter
	client   *http.Client
	url      string
	headers  map[string]string
	gzip     bool
}

func newHTTPMetricBatchForwarder(cfg Config, reporter *partialSuccessReporter) (*httpMetricBatchForwarder, error) {
	rt := resolveTransport(cfg, cfg.Metrics.SignalTransport)
	tlsConf, insec, err := buildTLSConfig(rt.tls)
	if err != nil {
		return nil, fmt.Errorf("metrics relay TLS config: %w", err)
	}
	scheme := "https"
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if insec {
		scheme = "http"
	} else {
		transport.TLSClientConfig = tlsConf
	}
	return &httpMetricBatchForwarder{
		reporter: reporter,
		client:   &http.Client{Transport: transport},
		url:      (&neturl.URL{Scheme: scheme, Host: rt.endpoint, Path: "/v1/metrics"}).String(),
		headers:  rt.headers,
		gzip:     cfg.Compression == "gzip",
	}, nil
}

func (f *httpMetricBatchForwarder) forward(ctx context.Context, rm []*metricpb.ResourceMetrics) error {
	body, err := proto.Marshal(&collectormetricspb.ExportMetricsServiceRequest{ResourceMetrics: rm})
	if err != nil {
		return fmt.Errorf("marshal ExportMetricsServiceRequest: %w", err)
	}
	if f.gzip {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err != nil {
			return fmt.Errorf("gzip request body: %w", err)
		}
		if err := zw.Close(); err != nil {
			return fmt.Errorf("gzip request body: %w", err)
		}
		body = buf.Bytes()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build logs POST for %s: %w", f.url, err)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	if f.gzip {
		req.Header.Set("Content-Encoding", "gzip")
	}
	for k, v := range f.headers {
		req.Header.Set(k, v)
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("POST %s: %w", f.url, err)
	}
	defer resp.Body.Close()
	// The body is the partial_success answer, not noise: it names what
	// the collector refused out of this batch. It used to go to
	// io.Discard, which is why a rejection of relayed telemetry was
	// invisible from here (#819).
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return relayStatusError(f.url, resp)
	}
	var answer collectormetricspb.ExportMetricsServiceResponse
	if proto.Unmarshal(respBody, &answer) == nil {
		ps := answer.GetPartialSuccess()
		reportRelayRejection(f.reporter, "metrics", ps.GetRejectedDataPoints(), ps.GetErrorMessage())
	}
	return nil
}

func (f *httpMetricBatchForwarder) close() error {
	f.client.CloseIdleConnections()
	return nil
}

// ── Relay pump ───────────────────────────────────────────────────────

// metricsRelay drains the agentstate verbatim-log channel (fed by the
// otlp_receiver probe) and forwards each raw ResourceLogs batch to the
// logs endpoint, preserving the emitting application's Resource.
//
// It runs ALONGSIDE logsPump, which carries the agent's OWN records
// through the SDK pipeline with the agent's Resource. The two never see
// the same record: the receiver publishes ingested logs on the verbatim
// channel and logsPump skips them (see logs.go), so an ingested record is
// relayed exactly once, with its identity intact.
//
// Gated by the same signals.logs.enabled flag as the SDK pipeline.
type metricsRelay struct {
	cfg       Config
	forwarder metricBatchForwarder
	enricher  *relayEnricher
	logger    *logger.ModuleLogger
	// queue keeps a batch the collector did not take on disk, to be replayed
	// with the agent's own metric pushes. nil when the queue is off.
	queue *wireChannel

	mu         sync.Mutex
	subscribed <-chan []*metricpb.ResourceMetrics
	cancel     context.CancelFunc
	wg         sync.WaitGroup
}

func newMetricsRelay(cfg Config, enricher *relayEnricher, moduleLogger *logger.ModuleLogger) (*metricsRelay, error) {
	reporter := newPartialSuccessReporter(moduleLogger, "relay")
	build := func(c Config) (metricBatchForwarder, error) {
		if c.Protocol == "http" {
			return newHTTPMetricBatchForwarder(c, reporter)
		}
		return newGRPCMetricBatchForwarder(c, reporter)
	}
	fwd, err := build(cfg)
	if err == nil && len(cfg.FallbackEndpoints) > 0 {
		var fwds []metricBatchForwarder
		var core *failoverCore
		if fwds, core, err = buildFailoverForwarders(cfg, moduleLogger, build); err == nil {
			_ = fwd.close()
			fwd = &failoverMetricBatchForwarder{core: core, fwds: fwds}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("building log batch forwarder: %w", err)
	}
	return &metricsRelay{cfg: cfg, forwarder: fwd, enricher: enricher, logger: moduleLogger}, nil
}

// start subscribes to the agentstate verbatim-log channel and launches the
// drain goroutine. Idempotent.
func (r *metricsRelay) start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.subscribed != nil {
		return
	}
	ch := agentstate.SubscribeMetricBatchesFor(strategyName, defaultMetricRelayBufferSize)
	r.subscribed = ch
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.wg.Add(1)
	go r.drain(ctx, ch)
}

// drain accumulates ResourceLogs and flushes on the record-count budget or
// the batch timeout, mirroring the span relay's batching contract.
func (r *metricsRelay) drain(ctx context.Context, ch <-chan []*metricpb.ResourceMetrics) {
	defer r.wg.Done()

	timeout := r.cfg.Metrics.Interval
	if timeout <= 0 {
		timeout = DefaultMetricsInterval
	}
	ticker := time.NewTicker(timeout)
	defer ticker.Stop()

	var pending []*metricpb.ResourceMetrics
	pendingPoints := 0
	pendingBytes := 0

	flush := func() {
		if len(pending) == 0 {
			return
		}
		r.export(pending, pendingPoints)
		pending = nil
		pendingPoints = 0
		pendingBytes = 0
	}

	for {
		select {
		case <-ctx.Done():
			flush()
			return
		case rm, ok := <-ch:
			if !ok {
				flush()
				return
			}
			pending = append(pending, rm...)
			pendingPoints += countMetricPoints(rm)
			pendingBytes += metricBatchBytes(rm)
			// Only a byte budget here: unlike logs and spans, the metric
			// signal has no operator-facing batch-size knob — its cadence
			// is the push interval, so the ticker is the primary trigger
			// and the byte budget only guards against few-but-huge batches
			// growing the pending buffer past one accepted request.
			if pendingBytes >= maxPendingMetricBytes {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// maxPendingMetricBytes bounds the drain's in-flight accumulation between
// flushes, matching the span relay's cap.
const maxPendingMetricBytes = 4 * 1024 * 1024

func metricBatchBytes(rm []*metricpb.ResourceMetrics) int {
	n := 0
	for _, r := range rm {
		n += proto.Size(r)
	}
	return n
}

// countMetricPoints totals the data points across a ResourceMetrics batch
// — the unit the relayed self-metric is expressed in. Every point type is
// counted so the figure is comparable with the receiver's ingest count.
func countMetricPoints(rm []*metricpb.ResourceMetrics) int {
	n := 0
	for _, r := range rm {
		for _, sm := range r.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				switch d := m.GetData().(type) {
				case *metricpb.Metric_Gauge:
					n += len(d.Gauge.GetDataPoints())
				case *metricpb.Metric_Sum:
					n += len(d.Sum.GetDataPoints())
				case *metricpb.Metric_Histogram:
					n += len(d.Histogram.GetDataPoints())
				case *metricpb.Metric_ExponentialHistogram:
					n += len(d.ExponentialHistogram.GetDataPoints())
				case *metricpb.Metric_Summary:
					n += len(d.Summary.GetDataPoints())
				}
			}
		}
	}
	return n
}

// defaultMetricRelayBufferSize sizes the relay's receive channel. Not
// operator-facing: the metric signal exposes an interval, not buffering
// knobs, and the drop-oldest posture makes the exact depth uncritical.
const defaultMetricRelayBufferSize = 2048

// export ships one accumulated batch with a bounded per-call timeout. A
// failed export drops the batch (no retry — best-effort, matching the
// receive side's drop-oldest posture) and counts an OTLP export error.
func (r *metricsRelay) export(rm []*metricpb.ResourceMetrics, points int) {
	timeout := r.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// Agent context is ADDED, never substituted: the emitting app's
	// Resource is what makes its records attributable downstream.
	rm = r.enricher.enrichMetrics(rm)

	marshal := func() ([]byte, error) {
		return proto.Marshal(&collectormetricspb.ExportMetricsServiceRequest{ResourceMetrics: rm})
	}
	if r.queue != nil && r.queue.relayAdmit() == relayKeep {
		if r.queue.keepRelayed(marshal, points) {
			r.logger.Debug().Int("points", points).Msg("OTLP metric relay: batch kept on disk for replay")
		}
		return
	}

	started := time.Now()
	if r.queue != nil {
		started = r.queue.now()
	}
	if err := r.forwarder.forward(ctx, rm); err != nil {
		var kept, throttled bool
		if r.queue != nil {
			kept, throttled = r.queue.relayResult(err, marshal, points)
		}
		if !throttled {
			agentstate.IncrementOTLPExportErrors("metrics")
		}
		switch {
		case kept && throttled:
			r.logger.Debug().Int("points", points).Msg("OTLP metric relay: backend is throttling; batch kept on disk for replay")
		case kept:
			r.logger.Warn().
				Str("error", redactSensitive(err.Error())).
				Int("resource_metrics", len(rm)).
				Int("points", points).
				Msg("OTLP metric relay export failed; batch kept on disk for replay")
		default:
			r.logger.Warn().
				Str("error", redactSensitive(err.Error())).
				Int("resource_metrics", len(rm)).
				Int("points", points).
				Msg("OTLP metric relay export failed; batch dropped")
		}
		return
	}
	if r.queue != nil {
		r.queue.markSuccessSince(started)
	}
	agentstate.IncrementOTLPMetricsRelayed(points)
	r.logger.Debug().
		Int("resource_metrics", len(rm)).
		Int("points", points).
		Msg("OTLP metrics relayed")
}

// stop cancels the drain goroutine, unsubscribes, waits for the final
// flush (bounded), and closes the forwarder. Idempotent.
func (r *metricsRelay) stop(ctx context.Context) {
	r.mu.Lock()
	ch := r.subscribed
	cancel := r.cancel
	r.subscribed = nil
	r.cancel = nil
	r.mu.Unlock()

	if cancel == nil {
		return
	}

	cancel()
	if ch != nil {
		agentstate.UnsubscribeMetricBatches(ch)
	}

	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
	}

	if err := r.forwarder.close(); err != nil {
		r.logger.Warn().Err(err).Msg("OTLP metric relay forwarder close failed")
	}
}
