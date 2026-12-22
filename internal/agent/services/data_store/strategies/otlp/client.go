package otlp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"senhub-agent.go/internal/agent/services/logger"
)

// exporters bundles the SDK exporters created from a Config. Each field
// is an interface type so the same struct holds either the gRPC or the
// HTTP exporter, selected by Config.Protocol:
//
//   - metric: otlpmetricgrpc.Exporter | otlpmetrichttp.Exporter
//   - log:    otlploggrpc.Exporter   | otlploghttp.Exporter
//   - trace:  *otlptrace.Exporter wrapping a grpc or http otlptrace.Client,
//     or the failover decorator over one per endpoint
//
// They are constructed lazily — the transport dial does NOT happen at
// construction time; the first export call is what actually opens the
// socket. buildExporters therefore never blocks on network and never
// returns a connection error — that surfaces on the first export
// attempt and is handled by the retry policy.
type exporters struct {
	metric sdkmetric.Exporter
	log    sdklog.Exporter
	trace  sdktrace.SpanExporter
	// hints carries the throttle hint each signal's transport saw.
	hints *hintSinks
}

// sink returns the throttle hint collector of one signal, nil when the
// exporters were not built with one.
func (e *exporters) sink(signal string) *hintSink {
	if e == nil || e.hints == nil {
		return nil
	}
	switch signal {
	case "metrics":
		return e.hints.metrics
	case "logs":
		return e.hints.logs
	case "traces":
		return e.hints.traces
	}
	return nil
}

// buildExporters constructs the OTel SDK exporters based on cfg.
// Any of the three can be nil if its signal is disabled.
func buildExporters(ctx context.Context, cfg Config, log *logger.ModuleLogger) (*exporters, error) {
	exp := &exporters{hints: newHintSinks()}
	ctx = withHintSinks(ctx, exp.hints)

	// With fallback_endpoints configured, each signal's exporter is a
	// failover decorator over one exporter per endpoint (#217).
	failover := len(cfg.FallbackEndpoints) > 0

	if cfg.Metrics.Enabled {
		var me sdkmetric.Exporter
		var err error
		if failover {
			me, err = buildFailoverMetricExporter(ctx, cfg, log)
		} else {
			me, err = buildMetricExporter(ctx, cfg)
		}
		if err != nil {
			return nil, fmt.Errorf("metric exporter: %w", err)
		}
		exp.metric = me
	}

	// Entity events are carried on the OTLP log signal, so the log exporter
	// is needed when either raw logs or entity emission is enabled.
	if cfg.Logs.Enabled || cfg.Entities.Enabled {
		var le sdklog.Exporter
		var err error
		if failover {
			le, err = buildFailoverLogExporter(ctx, cfg, log)
		} else {
			le, err = buildLogExporter(ctx, cfg)
		}
		if err != nil {
			// Roll back metric exporter on log exporter failure so we
			// don't leak a half-built bundle on the caller.
			if exp.metric != nil {
				_ = exp.metric.Shutdown(ctx)
			}
			return nil, fmt.Errorf("log exporter: %w", err)
		}
		exp.log = le
	}

	if cfg.Traces.Enabled {
		var te sdktrace.SpanExporter
		var err error
		if failover {
			te, err = buildFailoverTraceExporter(ctx, cfg, log)
		} else {
			te, err = buildTraceExporter(ctx, cfg)
		}
		if err != nil {
			if exp.metric != nil {
				_ = exp.metric.Shutdown(ctx)
			}
			if exp.log != nil {
				_ = exp.log.Shutdown(ctx)
			}
			return nil, fmt.Errorf("trace exporter: %w", err)
		}
		exp.trace = te
	}

	return exp, nil
}

// resolvedTransport bundles the effective per-signal transport values
// (endpoint/headers/TLS) after applying root → signal override
// resolution. Centralizing the resolution here keeps the three signal
// builders symmetric.
type resolvedTransport struct {
	endpoint string
	headers  map[string]string
	tls      TLSConfig
}

func resolveTransport(cfg Config, sig SignalTransport) resolvedTransport {
	return resolvedTransport{
		endpoint: sig.ResolveEndpoint(cfg.Endpoint),
		// Inject X-Scope-OrgID from the tenant field after root→signal header
		// resolution so it lands on every signal, including one that overrides
		// headers (#240). An explicit X-Scope-OrgID header still wins.
		headers: withTenantHeader(sig.ResolveHeaders(cfg.Headers), cfg.Tenant),
		tls:     sig.ResolveTLS(cfg.TLS),
	}
}

// Standard OTLP/HTTP signal paths. The exporters append these to the
// endpoint on their own; they are spelled out here only to build the
// prefixed variants for a backend that serves OTLP under a base path
// (see Config.URLPathPrefix).
const (
	signalPathMetrics = "/v1/metrics"
	signalPathLogs    = "/v1/logs"
	signalPathTraces  = "/v1/traces"
)

// newHTTPClient builds the http.Client the OTLP/HTTP exporters use when
// an idle-connection timeout is configured.
//
// It clones http.DefaultTransport rather than building a Transport from
// scratch, so proxy support (ProxyFromEnvironment), dial and TLS
// handshake timeouts, connection pool sizing and HTTP/2 negotiation keep
// the standard-library defaults. Only the two fields we mean to change
// are overridden. This matters because WithHTTPClient takes precedence
// over WithTLSClientConfig, WithTimeout and WithProxy: whatever this
// function forgets, the exporter silently loses.
func newHTTPClient(tlsConf *tls.Config, timeout, idleConnTimeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConf
	transport.IdleConnTimeout = idleConnTimeout
	return &http.Client{Transport: transport, Timeout: timeout}
}

// newWireHTTPClient is newHTTPClient with the queue's transport hook under
// it, for a signal whose failed exports are kept on disk. The idle timeout
// is only overridden when one is configured, so the standard default holds
// otherwise.
func newWireHTTPClient(tlsConf *tls.Config, timeout, idleConnTimeout time.Duration, hints *hintSink) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConf
	if idleConnTimeout > 0 {
		transport.IdleConnTimeout = idleConnTimeout
	}
	return &http.Client{Transport: &wireRoundTripper{next: transport, hints: hints}, Timeout: timeout}
}

// newHintHTTPClient is newHTTPClient with a hook that reads the server's
// throttle hint, for the logs signal, whose queue stores records rather than
// requests and so needs no wire capture.
func newHintHTTPClient(tlsConf *tls.Config, timeout, idleConnTimeout time.Duration, hints *hintSink) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConf
	if idleConnTimeout > 0 {
		transport.IdleConnTimeout = idleConnTimeout
	}
	return &http.Client{Transport: &hintRoundTripper{next: transport, hints: hints}, Timeout: timeout}
}

// ── Metrics ──────────────────────────────────────────────────────────

// metricsExportConfig returns cfg adjusted for the metrics exporter. With the
// dead-letter queue on, the queue is the retry mechanism: a failed push goes
// to disk at once instead of holding the push for the SDK's retry window.
func metricsExportConfig(cfg Config) Config {
	if !cfg.Metrics.Enabled || cfg.Persistence.metricsQueuePath() == "" {
		return cfg
	}
	cfg.Retry.Enabled = false
	return cfg
}

func buildMetricExporter(ctx context.Context, cfg Config) (sdkmetric.Exporter, error) {
	cfg = metricsExportConfig(cfg)
	if cfg.Protocol == "http" {
		return buildMetricExporterHTTP(ctx, cfg)
	}
	return buildMetricExporterGRPC(ctx, cfg)
}

func buildMetricExporterGRPC(ctx context.Context, cfg Config) (sdkmetric.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Metrics.SignalTransport)
	opts := []otlpmetricgrpc.Option{
		otlpmetricgrpc.WithEndpoint(grpcEndpoint(rt.endpoint)),
		otlpmetricgrpc.WithTimeout(cfg.Timeout),
	}
	if cfg.Persistence.metricsQueuePath() != "" {
		opts = append(opts, otlpmetricgrpc.WithDialOption(grpc.WithChainUnaryInterceptor(wireUnaryInterceptor(hintSinkFor(ctx, "metrics")))))
	}
	creds, insec, err := tlsCredentials(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlpmetricgrpc.WithInsecure())
	} else {
		opts = append(opts, otlpmetricgrpc.WithTLSCredentials(creds))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlpmetricgrpc.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlpmetricgrpc.WithCompressor("gzip"))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlpmetricgrpc.WithRetry(otlpmetricgrpc.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlpmetricgrpc.WithRetry(otlpmetricgrpc.RetryConfig{Enabled: false}))
	}
	return otlpmetricgrpc.New(ctx, opts...)
}

func buildMetricExporterHTTP(ctx context.Context, cfg Config) (sdkmetric.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Metrics.SignalTransport)
	opts := []otlpmetrichttp.Option{
		otlpmetrichttp.WithEndpoint(rt.endpoint),
		otlpmetrichttp.WithTimeout(cfg.Timeout),
	}
	if cfg.URLPathPrefix != "" {
		opts = append(opts, otlpmetrichttp.WithURLPath(cfg.URLPathPrefix+signalPathMetrics))
	}
	tlsConf, insec, err := buildTLSConfig(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	} else {
		opts = append(opts, otlpmetrichttp.WithTLSClientConfig(tlsConf))
	}
	if cfg.Persistence.metricsQueuePath() != "" {
		opts = append(opts, otlpmetrichttp.WithHTTPClient(newWireHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout, hintSinkFor(ctx, "metrics"))))
	} else if cfg.IdleConnTimeout > 0 {
		opts = append(opts, otlpmetrichttp.WithHTTPClient(newHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout)))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlpmetrichttp.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlpmetrichttp.WithRetry(otlpmetrichttp.RetryConfig{Enabled: false}))
	}
	return otlpmetrichttp.New(ctx, opts...)
}

// ── Logs ─────────────────────────────────────────────────────────────

// logsQueueExportTimeout bounds one live logs export when the dead-letter
// queue is on: a failed or timed-out batch must reach the disk within
// seconds, not after the SDK's retry chain, since the batch is in memory
// only until then (kill -9 loses at most the batch interval, 5 s by default, plus this timeout).
const logsQueueExportTimeout = 4 * time.Second

// logsExportConfig returns cfg adjusted for the logs exporter. With the
// dead-letter queue on, the queue is the retry mechanism, so the SDK retry
// is off and one export is capped at logsQueueExportTimeout.
func logsExportConfig(cfg Config) Config {
	if !cfg.Logs.Enabled || cfg.Persistence.logsQueuePath() == "" {
		return cfg
	}
	cfg.Retry.Enabled = false
	if cfg.Timeout <= 0 || cfg.Timeout > logsQueueExportTimeout {
		cfg.Timeout = logsQueueExportTimeout
	}
	return cfg
}

func buildLogExporter(ctx context.Context, cfg Config) (sdklog.Exporter, error) {
	cfg = logsExportConfig(cfg)
	if cfg.Protocol == "http" {
		return buildLogExporterHTTP(ctx, cfg)
	}
	return buildLogExporterGRPC(ctx, cfg)
}

func buildLogExporterGRPC(ctx context.Context, cfg Config) (sdklog.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Logs.SignalTransport)
	opts := []otlploggrpc.Option{
		otlploggrpc.WithEndpoint(grpcEndpoint(rt.endpoint)),
		otlploggrpc.WithTimeout(cfg.Timeout),
	}
	if hints := hintSinkFor(ctx, "logs"); hints != nil && cfg.Persistence.logsQueuePath() != "" {
		opts = append(opts, otlploggrpc.WithDialOption(grpc.WithChainUnaryInterceptor(hintInterceptor(hints))))
	}
	creds, insec, err := tlsCredentials(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlploggrpc.WithInsecure())
	} else {
		opts = append(opts, otlploggrpc.WithTLSCredentials(creds))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlploggrpc.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlploggrpc.WithCompressor("gzip"))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlploggrpc.WithRetry(otlploggrpc.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlploggrpc.WithRetry(otlploggrpc.RetryConfig{Enabled: false}))
	}
	return otlploggrpc.New(ctx, opts...)
}

func buildLogExporterHTTP(ctx context.Context, cfg Config) (sdklog.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Logs.SignalTransport)
	opts := []otlploghttp.Option{
		otlploghttp.WithEndpoint(rt.endpoint),
		otlploghttp.WithTimeout(cfg.Timeout),
	}
	if cfg.URLPathPrefix != "" {
		opts = append(opts, otlploghttp.WithURLPath(cfg.URLPathPrefix+signalPathLogs))
	}
	tlsConf, insec, err := buildTLSConfig(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlploghttp.WithInsecure())
	} else {
		opts = append(opts, otlploghttp.WithTLSClientConfig(tlsConf))
	}
	if hints := hintSinkFor(ctx, "logs"); hints != nil && cfg.Persistence.logsQueuePath() != "" {
		opts = append(opts, otlploghttp.WithHTTPClient(newHintHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout, hints)))
	} else if cfg.IdleConnTimeout > 0 {
		opts = append(opts, otlploghttp.WithHTTPClient(newHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout)))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlploghttp.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlploghttp.WithCompression(otlploghttp.GzipCompression))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlploghttp.WithRetry(otlploghttp.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlploghttp.WithRetry(otlploghttp.RetryConfig{Enabled: false}))
	}
	return otlploghttp.New(ctx, opts...)
}

// ── Traces ───────────────────────────────────────────────────────────

// tracesExportConfig is metricsExportConfig for the trace exporter.
func tracesExportConfig(cfg Config) Config {
	if !cfg.Traces.Enabled || cfg.Persistence.tracesQueuePath() == "" {
		return cfg
	}
	cfg.Retry.Enabled = false
	return cfg
}

func buildTraceExporter(ctx context.Context, cfg Config) (*otlptrace.Exporter, error) {
	cfg = tracesExportConfig(cfg)
	if cfg.Protocol == "http" {
		return buildTraceExporterHTTP(ctx, cfg)
	}
	return buildTraceExporterGRPC(ctx, cfg)
}

func buildTraceExporterGRPC(ctx context.Context, cfg Config) (*otlptrace.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Traces.SignalTransport)
	opts := []otlptracegrpc.Option{
		otlptracegrpc.WithEndpoint(grpcEndpoint(rt.endpoint)),
		otlptracegrpc.WithTimeout(cfg.Timeout),
	}
	if cfg.Persistence.tracesQueuePath() != "" {
		opts = append(opts, otlptracegrpc.WithDialOption(grpc.WithChainUnaryInterceptor(wireUnaryInterceptor(hintSinkFor(ctx, "traces")))))
	}
	creds, insec, err := tlsCredentials(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlptracegrpc.WithInsecure())
	} else {
		opts = append(opts, otlptracegrpc.WithTLSCredentials(creds))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlptracegrpc.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlptracegrpc.WithCompressor("gzip"))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{Enabled: false}))
	}
	return otlptrace.New(ctx, otlptracegrpc.NewClient(opts...))
}

func buildTraceExporterHTTP(ctx context.Context, cfg Config) (*otlptrace.Exporter, error) {
	rt := resolveTransport(cfg, cfg.Traces.SignalTransport)
	opts := []otlptracehttp.Option{
		otlptracehttp.WithEndpoint(rt.endpoint),
		otlptracehttp.WithTimeout(cfg.Timeout),
	}
	if cfg.URLPathPrefix != "" {
		opts = append(opts, otlptracehttp.WithURLPath(cfg.URLPathPrefix+signalPathTraces))
	}
	tlsConf, insec, err := buildTLSConfig(rt.tls)
	if err != nil {
		return nil, err
	}
	if insec {
		opts = append(opts, otlptracehttp.WithInsecure())
	} else {
		opts = append(opts, otlptracehttp.WithTLSClientConfig(tlsConf))
	}
	if cfg.Persistence.tracesQueuePath() != "" {
		opts = append(opts, otlptracehttp.WithHTTPClient(newWireHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout, hintSinkFor(ctx, "traces"))))
	} else if cfg.IdleConnTimeout > 0 {
		opts = append(opts, otlptracehttp.WithHTTPClient(newHTTPClient(tlsConf, cfg.Timeout, cfg.IdleConnTimeout)))
	}
	if len(rt.headers) > 0 {
		opts = append(opts, otlptracehttp.WithHeaders(rt.headers))
	}
	if cfg.Compression == "gzip" {
		opts = append(opts, otlptracehttp.WithCompression(otlptracehttp.GzipCompression))
	}
	if cfg.Retry.Enabled {
		opts = append(opts, otlptracehttp.WithRetry(otlptracehttp.RetryConfig{
			Enabled:         true,
			InitialInterval: cfg.Retry.InitialInterval,
			MaxInterval:     cfg.Retry.MaxInterval,
			MaxElapsedTime:  cfg.Retry.MaxElapsedTime,
		}))
	} else {
		opts = append(opts, otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}))
	}
	return otlptrace.New(ctx, otlptracehttp.NewClient(opts...))
}

// ── TLS ──────────────────────────────────────────────────────────────

// buildTLSConfig builds the *tls.Config for a signal. The bool result
// is true when the operator explicitly disabled TLS (plaintext mode);
// in that case the *tls.Config is nil and the caller must use the
// transport's WithInsecure() option instead.
//
// The OTLP/HTTP exporters consume the *tls.Config directly via
// WithTLSClientConfig; the gRPC exporters wrap it in transport
// credentials — see tlsCredentials.
func buildTLSConfig(tlsCfg TLSConfig) (*tls.Config, bool, error) {
	if !tlsCfg.Enabled {
		return nil, true, nil
	}

	conf := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: tlsCfg.InsecureSkipVerify, // #nosec G402 - operator-controlled, off by default
	}

	if tlsCfg.CAFile != "" {
		caPEM, err := os.ReadFile(tlsCfg.CAFile)
		if err != nil {
			return nil, false, fmt.Errorf("read ca_file %q: %w", tlsCfg.CAFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, false, fmt.Errorf("ca_file %q: no certificates parsed", tlsCfg.CAFile)
		}
		conf.RootCAs = pool
	}

	if tlsCfg.CertFile != "" && tlsCfg.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(tlsCfg.CertFile, tlsCfg.KeyFile)
		if err != nil {
			return nil, false, fmt.Errorf("load mTLS keypair: %w", err)
		}
		conf.Certificates = []tls.Certificate{cert}
	}

	return conf, false, nil
}

// tlsCredentials returns gRPC transport credentials. The bool result is
// true when the operator explicitly disabled TLS (plaintext mode); in
// that case the credentials value is ignored and the caller must use
// WithInsecure() instead.
func tlsCredentials(tlsCfg TLSConfig) (credentials.TransportCredentials, bool, error) {
	conf, insec, err := buildTLSConfig(tlsCfg)
	if err != nil {
		return nil, false, err
	}
	if insec {
		return insecure.NewCredentials(), true, nil
	}
	return credentials.NewTLS(conf), false, nil
}

// shutdown closes every exporter with the provided context. Errors from
// each are accumulated; we never short-circuit so that one signal's
// failure does not prevent the others from being torn down.
func (e *exporters) shutdown(ctx context.Context) error {
	if e == nil {
		return nil
	}
	var errs []error
	if e.metric != nil {
		if err := e.metric.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("metric exporter shutdown: %w", err))
		}
	}
	if e.log != nil {
		if err := e.log.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("log exporter shutdown: %w", err))
		}
	}
	if e.trace != nil {
		if err := e.trace.Shutdown(ctx); err != nil {
			errs = append(errs, fmt.Errorf("trace exporter shutdown: %w", err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	if len(errs) == 1 {
		return errs[0]
	}
	return fmt.Errorf("multiple shutdown errors: %w", errors.Join(errs...))
}
