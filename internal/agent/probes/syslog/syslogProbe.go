// senhub-agent/internal/agent/probes/syslog/syslogProbe.go
package syslog

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"gopkg.in/mcuadros/go-syslog.v2"

	"senhub-agent.go/internal/agent/probes/logparse"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/utils/netbind"
)

const probeTypeName = "syslog"

const (
	DefaultPort     = 514
	DefaultProtocol = "udp"
	// DefaultBindAddress is loopback-only (#278): the listener has no
	// authentication, so receiving syslog from remote senders requires
	// an explicit `bind_address` opt-in. The address was previously
	// hardcoded to 0.0.0.0 with no way to restrict it.
	DefaultBindAddress  = "127.0.0.1"
	DefaultSyncInterval = 30 * time.Second
	MinPort             = 1
	MaxPort             = 65535
)

type SyslogProbeConfig struct {
	Port        int
	Protocol    string
	BindAddress string
}

type SyslogProbe struct {
	*types.BaseProbe
	rawConfig    map[string]interface{}
	config       SyslogProbeConfig
	moduleLogger *logger.ModuleLogger
	server       *syslog.Server
	callback     func([]data_store.DataPoint) error
	// listening reports whether the syslog socket is bound and booted.
	// Without it the probe's no-op Collect made it look healthy whether
	// or not anything was listening (#289).
	listening atomic.Bool
	// emitted counts the records this instance has published to the log
	// rail; Collect reports it so a metric sink (PRTG, Prometheus) sees
	// the relay working instead of a probe with no channel at all.
	emitted atomic.Uint64
}

// ListenerHealth implements types.ListenerProbe: this probe receives
// syslog over a socket, so its health is whether that socket is bound,
// not whether its no-op Collect returned.
func (p *SyslogProbe) ListenerHealth() error {
	if !p.listening.Load() {
		return errors.New("syslog listener is not bound")
	}
	return nil
}

func (p *SyslogProbe) SetCallback(callback func([]data_store.DataPoint) error) {
	p.callback = callback
}

func NewSyslogProbe(config map[string]interface{}, baseLogger *logger.Logger) (types.Probe, error) {
	// Create module-specific logger for syslog probe
	moduleLogger := logger.NewModuleLogger(baseLogger, "probe.syslog")

	parsedConfig, err := parseSyslogProbeConfig(config)
	if err != nil {
		return nil, err
	}

	moduleLogger.Debug().
		Any("config", configuration.SanitizeProbeParamsForLog(probeTypeName, config)).
		Msg("Creating new syslog probe")

	return &SyslogProbe{
		BaseProbe:    &types.BaseProbe{},
		rawConfig:    config,
		config:       parsedConfig,
		moduleLogger: moduleLogger,
	}, nil
}

func parseSyslogProbeConfig(config map[string]interface{}) (SyslogProbeConfig, error) {
	errs := []error{}
	var port int = DefaultPort
	var protocol string = DefaultProtocol
	var bindAddress string = DefaultBindAddress

	if v, ok := types.IntParam(config, "port"); ok {
		port = v
		if port < MinPort || port > MaxPort {
			errs = append(errs, fmt.Errorf("port must be between %d and %d", MinPort, MaxPort))
		}
	}

	if protocolVal, ok := config["protocol"].(string); ok {
		protocol = protocolVal
		if protocol != "tcp" && protocol != "udp" {
			errs = append(errs, fmt.Errorf("protocol must be 'tcp' or 'udp'"))
		}
	}

	if v, ok := config["bind_address"].(string); ok && v != "" {
		bindAddress = v
	}

	if len(errs) > 0 {
		return SyslogProbeConfig{}, fmt.Errorf("error parsing config: %w", errors.Join(errs...))
	}

	return SyslogProbeConfig{
		Port:        port,
		Protocol:    protocol,
		BindAddress: bindAddress,
	}, nil
}

// GetTargetStrategies is not overridden: the relayed messages ride the log
// rail, routed by log_strategies, and only the records_emitted self-metric
// goes through the metric sinks, like every other probe's.

// Note: GetName() is now inherited from BaseProbe and will return the unique
// probe name from configuration (e.g., "syslog", "syslog2") instead of the
// hardcoded type. This enables proper discriminant tagging for multiple instances.

func (p *SyslogProbe) ShouldStart() bool {
	return true
}

func (p *SyslogProbe) GetInterval() time.Duration {
	return DefaultSyncInterval
}

// Collect reports the relay's own throughput: the cumulative count of
// records published to the log rail. The messages themselves are events.
func (p *SyslogProbe) Collect() ([]data_store.DataPoint, error) {
	points := []data_store.DataPoint{
		{Name: "senhub.syslog.records_emitted", Value: float64(p.emitted.Load()), Timestamp: time.Now()},
	}
	return p.BaseProbe.EnrichDataPointsWithProbeName(points, p.GetName()), nil
}

func (p *SyslogProbe) OnStart(quitChannel chan struct{}) error {
	p.moduleLogger.Info().
		Str("protocol", p.config.Protocol).
		Str("bind_address", p.config.BindAddress).
		Int("port", p.config.Port).
		Msg("Starting syslog probe")

	if netbind.IsWildcard(p.config.BindAddress) {
		p.moduleLogger.Warn().
			Str("bind_address", p.config.BindAddress).
			Msg("Syslog listener bound to ALL interfaces without authentication — restrict `bind_address` or firewall the port")
	}

	channel := make(syslog.LogPartsChannel)
	handler := syslog.NewChannelHandler(channel)

	server := syslog.NewServer()
	server.SetFormat(&safeFormat{})
	server.SetHandler(handler)

	address := fmt.Sprintf("%s:%d", p.config.BindAddress, p.config.Port)
	switch p.config.Protocol {
	case "udp":
		if err := server.ListenUDP(address); err != nil {
			return fmt.Errorf("failed to start UDP listener: %w", types.ExplainBindError(err, p.config.Port))
		}
	case "tcp":
		if err := server.ListenTCP(address); err != nil {
			return fmt.Errorf("failed to start TCP listener: %w", types.ExplainBindError(err, p.config.Port))
		}
	}

	if err := server.Boot(); err != nil {
		return fmt.Errorf("failed to start syslog server: %w", err)
	}

	p.server = server
	p.listening.Store(true)
	p.moduleLogger.Info().Msg("Syslog server started successfully")

	go func() {
		for {
			select {
			case logParts := <-channel:
				p.processLogMessage(logParts)
			case <-quitChannel:
				p.moduleLogger.Info().Msg("Received quit signal, stopping message processing")
				return
			}
		}
	}()

	return nil
}

func (p *SyslogProbe) OnShutdown(ctx context.Context) error {
	p.listening.Store(false)
	if p.server != nil {
		p.moduleLogger.Info().Msg("Stopping syslog probe")
		return p.server.Kill()
	}
	return nil
}

func (p *SyslogProbe) processLogMessage(logParts map[string]interface{}) {
	facility, facilityOK := types.IntParam(logParts, "facility")
	severity, severityOK := types.IntParam(logParts, "severity")
	if !severityOK {
		// A message the parser could not read carries no severity; the
		// zero value would read as emergency, the highest level.
		severity = -1
	}
	hostname, _ := logParts["hostname"].(string)
	client, _ := logParts["client"].(string)
	if hostname == "" {
		// go-syslog applies this fallback only to its own format values,
		// not to safeFormat.
		if i := strings.Index(client, ":"); i > 1 {
			hostname = client[:i]
		} else {
			hostname = client
		}
	}
	priority, priorityOK := types.IntParam(logParts, "priority")
	timestamp, _ := logParts["timestamp"].(time.Time)

	// The server is configured with syslog.Automatic format
	// detection: per-message the library decides RFC3164 vs RFC5424
	// and populates either {content, tag} or {message, app_name}.
	// facility / severity / priority / hostname / client share the
	// same key names across both parsers (which is why they were the
	// only fields that survived for RFC5424 traffic pre-#135), but
	// the body and application name do not. Read the RFC3164 keys
	// first; fall back to RFC5424 keys when they are empty so a
	// mixed-traffic deployment (Ubuntu 24.04's `logger` defaults to
	// RFC5424, older clients still emit RFC3164) lands every body
	// in OTLP.
	content, _ := logParts["content"].(string)
	if content == "" {
		if v, ok := logParts["message"].(string); ok {
			content = v
		}
	}
	if !severityOK && strings.TrimSpace(content) == "" {
		// An empty line between TCP frames: nothing was sent.
		return
	}
	tag, _ := logParts["tag"].(string)
	if tag != "" {
		// A sender that puts a space before the tag's colon, or doubles
		// it ("tag : msg", "tag:: msg"), leaves the separator at the head
		// of the content go-syslog hands over.
		if rest, ok := strings.CutPrefix(strings.TrimLeft(content, " "), ": "); ok {
			content = rest
		}
	}
	if tag == "" {
		if v, ok := logParts["app_name"].(string); ok {
			tag = v
		}
	}
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	if _, rfc3164 := logParts["tag"]; rfc3164 {
		timestamp = hostLocalWallClock(timestamp)
	}

	attributes := map[string]string{
		"syslog.facility":      fmt.Sprintf("%d", facility),
		"syslog.severity_code": fmt.Sprintf("%d", severity),
		"syslog.priority":      fmt.Sprintf("%d", priority),
		"syslog.hostname":      hostname,
		"syslog.appname":       tag,
		"syslog.client":        client,
	}
	if !facilityOK {
		delete(attributes, "syslog.facility")
	}
	if !severityOK {
		delete(attributes, "syslog.severity_code")
	}
	if !priorityOK {
		delete(attributes, "syslog.priority")
	}
	if tag == "" {
		if hdr, ok := parseBareHeader(content, time.Now()); ok {
			// No PRI was sent: the facility and priority above are the
			// library's defaults, not the sender's.
			content, hostname, timestamp = hdr.rest, hdr.hostname, hdr.timestamp
			attributes["syslog.appname"] = hdr.tag
			delete(attributes, "syslog.facility")
			delete(attributes, "syslog.priority")
			attributes["syslog.hostname"] = hostname
			if cef, ok := cefSeverity(content); ok {
				severity = cef
			}
			if severity >= 0 {
				attributes["syslog.severity_code"] = fmt.Sprintf("%d", severity)
			}
		}
	}

	p.moduleLogger.Debug().
		Int("facility", facility).
		Int("severity", severity).
		Str("host", hostname).
		Str("message", content).
		Msg("Received syslog message")

	// Publish the message as a log record on the agent log bus. This is
	// now the SINGLE emission path (#294 step 1a): the event strategy
	// consumes syslog records from the log bus and posts /event/insert,
	// and the OTLP strategy ships them as OTel logs. The former metric
	// DataPoint → data_store → event strategy path was dropped — it was a
	// duplicate of the same message ("a log, not a metric").
	// The level the message states in a structured field wins over the
	// header severity; the event rail keeps reading syslog.severity_code.
	sev, sevText := agentstate.SyslogPriorityToSeverity(severity), agentstate.SyslogPriorityToText(severity)
	if msgSev, msgText, ok := logparse.MessageLevel(content); ok {
		sev, sevText = msgSev, msgText
	}
	typed := agentstate.KeepTransportSeverity(attributes, agentstate.SyslogPriorityToSeverity(severity), sev)
	agentstate.PublishLog(agentstate.LogRecord{
		TargetStrategies:  p.LogTargets(),
		Timestamp:         timestamp,
		Severity:          sev,
		SeverityText:      sevText,
		Body:              content,
		Attributes:        attributes,
		TypedAttributes:   typed,
		ProducerProbeName: p.GetName(),
		ProducerProbeType: "syslog",
	})
	p.emitted.Add(1)
}

func (p *SyslogProbe) String() string {
	return fmt.Sprintf("SyslogProbe{protocol=%s, bind=%s, port=%d}", p.config.Protocol, p.config.BindAddress, p.config.Port)
}

// hostLocalWallClock reads an RFC 3164 timestamp in the host's time zone.
// The header carries no zone; senders write their local time, and a
// sender and its collector share a zone far more often than not. The
// parser go-syslog embeds reads it as UTC and offers no way to change
// that, so a Paris device's 09:49:59 arrived as 09:49:59Z, two hours in
// the future. A timestamp the parser did not read (it stamps the arrival
// time in the local zone) is left alone.
func hostLocalWallClock(ts time.Time) time.Time {
	if ts.Location() != time.UTC {
		return ts
	}
	return time.Date(ts.Year(), ts.Month(), ts.Day(), ts.Hour(), ts.Minute(), ts.Second(), ts.Nanosecond(), time.Local)
}
