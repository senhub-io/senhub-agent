// Package httpcheck implements the free http_check probe: multi-target
// HTTP(S) checks with status validation, latency phase breakdown
// (DNS / connect / TLS / TTFB / total), response size, optional content
// matching, and TLS certificate expiry as a first-class metric — the
// senhub stack's first TLS-expiry signal (#300).
//
// Naming: aligned with the otelcol-contrib httpcheck receiver where it
// has a metric (httpcheck.duration); extended under senhub.httpcheck.*
// for what contrib lacks (phases, TLS expiry, size, content match).
//
// Shares the bounded multi-target fan-out chassis with icmp_check.
package httpcheck

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/probes/dbcommon"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

// ProbeType is the stable technical identifier.
const ProbeType = "http_check"

// httpResult is the per-target outcome the datapoint builder consumes.
type httpResult struct {
	target        string
	statusCode    int
	up            bool
	dnsTime       time.Duration
	connectTime   time.Duration
	tlsTime       time.Duration
	ttfb          time.Duration
	totalTime     time.Duration
	responseBytes int64
	tlsDaysLeft   float64 // negative when expired; NaN-free: -1e9 marks "no TLS"
	tlsCertValid  float64 // 1 = valid, 0 = expired; -1e9 marks "no TLS"
	tlsIssuer     string
	tlsSubject    string
	hasTLS        bool
	contentMatch  *bool // nil when no matcher configured
	err           error
}

type checkFunc func(ctx context.Context, target string) httpResult

type HTTPCheckProbe struct {
	*types.BaseProbe
	config       checkConfig
	moduleLogger *logger.ModuleLogger
	check        checkFunc
	client       *http.Client
	contentRe    *regexp.Regexp
	entitySrc    *httpEntitySource
}

type checkConfig struct {
	Targets            []string
	Method             string
	Timeout            time.Duration
	Interval           time.Duration
	ExpectedStatus     int // 0 = any 2xx/3xx
	ContentMatch       string
	InsecureSkipVerify bool
	MaxBodyBytes       int64
}

const (
	defaultTimeout      = 10 * time.Second
	defaultInterval     = 60 * time.Second
	defaultMaxBodyBytes = 1 << 20 // read at most 1 MiB for size/content
	maxParallelTargets  = 8
	noTLSSentinel       = -1e9
)

// NewHTTPCheckProbe constructs the probe. Config errors surface here.
func NewHTTPCheckProbe(config map[string]interface{}, baseLogger *logger.Logger) (types.Probe, error) {
	moduleLogger := logger.NewModuleLogger(baseLogger, "probe.http_check")

	cfg, err := parseConfig(config)
	if err != nil {
		return nil, err
	}

	var contentRe *regexp.Regexp
	if cfg.ContentMatch != "" {
		contentRe, err = regexp.Compile(cfg.ContentMatch)
		if err != nil {
			return nil, fmt.Errorf("http_check content_match is not a valid regexp: %w", err)
		}
	}

	var hostID string
	if hi, err := common.GetHostIdentity(); err == nil {
		hostID = hi.ID
	}

	entitySrc := newHTTPCheckEntitySource(hostID)

	probe := &HTTPCheckProbe{
		BaseProbe:    &types.BaseProbe{},
		config:       cfg,
		moduleLogger: moduleLogger,
		contentRe:    contentRe,
		entitySrc:    entitySrc,
		client: &http.Client{
			Timeout: cfg.Timeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: cfg.InsecureSkipVerify, // #nosec G402 - operator opt-in for self-signed labs
				},
				DisableKeepAlives: true, // each cycle measures a full fresh handshake
			},
			// Checks measure the target, not its redirect chain.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	probe.SetProbeType(ProbeType)
	probe.SetEntitySource(probe.entitySrc)
	probe.check = probe.checkOnce
	return probe, nil
}

func parseConfig(config map[string]interface{}) (checkConfig, error) {
	cfg := checkConfig{
		Method:       http.MethodGet,
		Timeout:      defaultTimeout,
		Interval:     defaultInterval,
		MaxBodyBytes: defaultMaxBodyBytes,
	}

	raw, ok := config["targets"]
	if !ok {
		return cfg, fmt.Errorf("http_check requires a targets list")
	}
	switch v := raw.(type) {
	case []interface{}:
		for _, item := range v {
			s, ok := item.(string)
			if !ok || s == "" {
				return cfg, fmt.Errorf("http_check targets must be non-empty URL strings (got %T)", item)
			}
			cfg.Targets = append(cfg.Targets, s)
		}
	case []string:
		cfg.Targets = v
	default:
		return cfg, fmt.Errorf("http_check targets must be a list (got %T)", raw)
	}
	if len(cfg.Targets) == 0 {
		return cfg, fmt.Errorf("http_check requires at least one target")
	}

	if v, ok := config["method"].(string); ok && v != "" {
		cfg.Method = v
	}
	if v, ok := types.IntParam(config, "timeout"); ok && v > 0 {
		cfg.Timeout = time.Duration(v) * time.Second
	}
	if v, ok := types.IntParam(config, "interval"); ok && v > 0 {
		cfg.Interval = time.Duration(v) * time.Second
	}
	if v, ok := types.IntParam(config, "expected_status"); ok && v > 0 {
		cfg.ExpectedStatus = v
	}
	if v, ok := config["content_match"].(string); ok {
		cfg.ContentMatch = v
	}
	if v, ok := config["insecure_skip_verify"].(bool); ok {
		cfg.InsecureSkipVerify = v
	}
	return cfg, nil
}

func (p *HTTPCheckProbe) GetTargetStrategies() []string {
	return []string{"senhub", "prtg", "http", "otlp"}
}

func (p *HTTPCheckProbe) ShouldStart() bool          { return true }
func (p *HTTPCheckProbe) GetInterval() time.Duration { return p.config.Interval }

func (p *HTTPCheckProbe) OnStart(quitChannel chan struct{}) error {
	p.moduleLogger.Info().
		Strs("targets", p.config.Targets).
		Str("method", p.config.Method).
		Msg("Starting http_check probe")
	return nil
}

func (p *HTTPCheckProbe) OnShutdown(ctx context.Context) error {
	p.client.CloseIdleConnections()
	return nil
}

// Collect checks every target without a cancellation signal; the poller
// calls CollectContext.
func (p *HTTPCheckProbe) Collect() ([]data_store.DataPoint, error) {
	return p.CollectContext(context.Background())
}

// CollectContext checks every target (bounded parallelism). A failing
// target is a measurement (up=0), never a collection error. A cycle
// whose context ends is not: its targets did not fail, the check was
// interrupted, so it returns ctx.Err() and no datapoint.
func (p *HTTPCheckProbe) CollectContext(ctx context.Context) ([]data_store.DataPoint, error) {
	now := time.Now()
	targetInfos := p.entitySrc.rebuild(p.config.Targets)
	results := make([]httpResult, len(p.config.Targets))

	sem := make(chan struct{}, maxParallelTargets)
	var wg sync.WaitGroup
	for i, target := range p.config.Targets {
		wg.Add(1)
		go func(i int, target string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = p.check(ctx, target)
		}(i, target)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("http_check collection interrupted: %w", err)
	}

	var points []data_store.DataPoint
	for _, res := range results {
		info := targetInfos[res.target]
		extraTags := make([]tags.Tag, 0, len(info.id)+1)
		extraTags = append(extraTags, tags.Tag{Key: "url.full", Value: res.target})
		extraTags = append(extraTags, info.identityTags()...)
		points = append(points, p.buildDatapoints(res, now, extraTags)...)

		if info.kind == httpTargetLocalListener && res.err != nil &&
			dbcommon.ClassifyError(res.err) == dbcommon.CheckTargetDown &&
			dbcommon.IsConnectionRefused(res.err) {
			diagnosticTags := make([]tags.Tag, 0, len(extraTags)+2)
			diagnosticTags = append(diagnosticTags, tags.Tag{Key: "target", Value: res.target})
			diagnosticTags = append(diagnosticTags, extraTags...)
			diagnosticTags = append(diagnosticTags, tags.Tag{Key: "reason", Value: dbcommon.UnresolvedReasonNoListener})

			points = append(points, data_store.DataPoint{
				Name:      dbcommon.UnresolvedTargetMetric,
				Value:     1,
				Timestamp: now,
				Tags:      diagnosticTags,
			})
		}
	}
	return p.BaseProbe.EnrichDataPointsWithProbeName(points, p.GetName()), nil
}

// buildDatapoints converts one check outcome into the metric set.
// Durations are milliseconds on the wire (OTel seconds via the YAML
// value_scale); TLS expiry is days remaining (negative once expired).
func (p *HTTPCheckProbe) buildDatapoints(res httpResult, ts time.Time, extraTags []tags.Tag) []data_store.DataPoint {
	baseTags := append([]tags.Tag{
		{Key: "target", Value: res.target},
		{Key: "metric_type", Value: "availability"},
	}, extraTags...)

	statusTags := append([]tags.Tag{
		{Key: "target", Value: res.target},
		{Key: "metric_type", Value: "status"},
	}, extraTags...)

	up := float64(0)
	if res.up {
		up = 1
	}
	if res.err != nil {
		p.moduleLogger.Warn().
			Err(res.err).
			Str("target", res.target).
			Msg("http_check target failed")
	}

	points := []data_store.DataPoint{
		{Name: dbcommon.CheckResultMetric, Value: p.checkResultValue(res), Timestamp: ts, Tags: statusTags},
		{Name: "senhub.httpcheck.up", Value: up, Timestamp: ts, Tags: baseTags},
	}
	if res.statusCode > 0 {
		points = append(points,
			data_store.DataPoint{Name: "senhub.httpcheck.status.code", Value: float64(res.statusCode), Timestamp: ts, Tags: baseTags},
			data_store.DataPoint{Name: "httpcheck.duration", Value: res.totalTime.Seconds() * 1000, Timestamp: ts, Tags: baseTags},
			data_store.DataPoint{Name: "senhub.httpcheck.duration.dns", Value: res.dnsTime.Seconds() * 1000, Timestamp: ts, Tags: baseTags},
			data_store.DataPoint{Name: "senhub.httpcheck.duration.connect", Value: res.connectTime.Seconds() * 1000, Timestamp: ts, Tags: baseTags},
			data_store.DataPoint{Name: "senhub.httpcheck.duration.ttfb", Value: res.ttfb.Seconds() * 1000, Timestamp: ts, Tags: baseTags},
			data_store.DataPoint{Name: "senhub.httpcheck.response.size", Value: float64(res.responseBytes), Timestamp: ts, Tags: baseTags},
		)
		if res.hasTLS {
			points = append(points,
				data_store.DataPoint{Name: "senhub.httpcheck.duration.tls", Value: res.tlsTime.Seconds() * 1000, Timestamp: ts, Tags: baseTags},
			)
		}
	}
	if res.hasTLS && res.tlsDaysLeft > noTLSSentinel {
		tlsTags := append(baseTags,
			tags.Tag{Key: "tls.issuer", Value: res.tlsIssuer},
			tags.Tag{Key: "tls.subject", Value: res.tlsSubject},
		)
		points = append(points,
			data_store.DataPoint{Name: "senhub.httpcheck.tls.expiry", Value: float64(res.tlsDaysLeft), Timestamp: ts, Tags: tlsTags},
		)
		if res.tlsCertValid > noTLSSentinel {
			points = append(points,
				data_store.DataPoint{Name: "senhub.httpcheck.tls.valid", Value: float64(res.tlsCertValid), Timestamp: ts, Tags: tlsTags},
			)
		}
	}
	if res.contentMatch != nil {
		match := float64(0)
		if *res.contentMatch {
			match = 1
		}
		points = append(points,
			data_store.DataPoint{Name: "senhub.httpcheck.content.match", Value: match, Timestamp: ts, Tags: baseTags},
		)
	}
	return points
}

// checkResultValue classifies one target attempt into the shared probe
// check-result enum. The check's own acceptance rule decides first: a
// response that satisfied it is ok, one that did not (wrong expected
// status or missing content match) is a protocol error; otherwise the
// bare status is classified. A transport error uses ClassifyError.
func (p *HTTPCheckProbe) checkResultValue(res httpResult) float64 {
	if res.err != nil {
		return float64(dbcommon.ClassifyError(res.err))
	}
	if res.statusCode == 0 {
		return float64(dbcommon.CheckOK)
	}
	if res.up {
		return float64(dbcommon.CheckOK)
	}
	if res.contentMatch != nil && !*res.contentMatch && p.config.statusAccepted(res.statusCode) {
		return float64(dbcommon.CheckProtocolError)
	}
	if dbcommon.ClassifyHTTPStatus(res.statusCode) == dbcommon.CheckOK {
		return float64(dbcommon.CheckProtocolError)
	}
	return float64(dbcommon.ClassifyHTTPStatus(res.statusCode))
}

// statusAccepted reports whether the response status satisfies the
// check's configured acceptance rule.
func (c checkConfig) statusAccepted(code int) bool {
	if c.ExpectedStatus > 0 {
		return code == c.ExpectedStatus
	}
	return code >= 200 && code < 400
}

// checkOnce is the production checkFunc: one traced HTTP request.
func (p *HTTPCheckProbe) checkOnce(ctx context.Context, target string) httpResult {
	res := httpResult{target: target, tlsDaysLeft: noTLSSentinel, tlsCertValid: noTLSSentinel}

	var dnsStart, connectStart, tlsStart, reqStart time.Time
	trace := &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { dnsStart = time.Now() },
		DNSDone:           func(httptrace.DNSDoneInfo) { res.dnsTime = time.Since(dnsStart) },
		ConnectStart:      func(string, string) { connectStart = time.Now() },
		ConnectDone:       func(string, string, error) { res.connectTime = time.Since(connectStart) },
		TLSHandshakeStart: func() { tlsStart = time.Now() },
		TLSHandshakeDone: func(state tls.ConnectionState, err error) {
			res.tlsTime = time.Since(tlsStart)
			if err == nil {
				res.hasTLS = true
				if len(state.PeerCertificates) > 0 {
					cert := state.PeerCertificates[0]
					res.tlsDaysLeft = time.Until(cert.NotAfter).Hours() / 24
					if time.Now().After(cert.NotAfter) {
						res.tlsCertValid = 0
					} else {
						res.tlsCertValid = 1
					}
					res.tlsIssuer = cert.Issuer.CommonName
					res.tlsSubject = cert.Subject.CommonName
				}
			}
		},
		GotFirstResponseByte: func() { res.ttfb = time.Since(reqStart) },
	}

	req, err := http.NewRequestWithContext(ctx, p.config.Method, target, nil)
	if err != nil {
		res.err = fmt.Errorf("building request for %s: %w", target, err)
		return res
	}
	req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))

	reqStart = time.Now()
	resp, err := p.client.Do(req)
	if err != nil {
		res.err = fmt.Errorf("checking %s: %w", target, err)
		return res
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, p.config.MaxBodyBytes))
	res.totalTime = time.Since(reqStart)
	res.statusCode = resp.StatusCode
	res.responseBytes = int64(len(body))

	res.up = p.config.statusAccepted(resp.StatusCode)

	if p.contentRe != nil {
		match := p.contentRe.Match(body)
		res.contentMatch = &match
		if !match {
			res.up = false
		}
	}
	return res
}
