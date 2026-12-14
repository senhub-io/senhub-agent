package syslog

import (
	"os"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

func publishOne(t *testing.T, severity int, content string) agentstate.LogRecord {
	t.Helper()
	ch := agentstate.SubscribeLogs(4)
	defer agentstate.UnsubscribeLogs(ch)
	zlog := zerolog.New(os.Stderr)
	probe := &SyslogProbe{
		BaseProbe:    &types.BaseProbe{},
		config:       SyslogProbeConfig{Port: DefaultPort, Protocol: DefaultProtocol},
		moduleLogger: logger.NewModuleLogger((*logger.Logger)(&zlog), "probe.syslog.test"),
	}
	probe.processLogMessage(map[string]interface{}{
		"facility": 1, "severity": severity, "priority": 8 + severity,
		"hostname": "h1", "client": "192.0.2.20:514", "content": content,
		"timestamp": time.Now(),
	})
	select {
	case rec := <-ch:
		return rec
	case <-time.After(time.Second):
		t.Fatal("no log record published")
	}
	return agentstate.LogRecord{}
}

// LOG-001: the header severity through the contract's syslog table, with
// the RFC 5424 keyword as text.
func TestProcessLogMessage_ContractSyslogTable(t *testing.T) {
	want := map[int]agentstate.LogSeverity{0: 21, 1: 21, 2: 21, 3: 17, 4: 13, 5: 9, 6: 9, 7: 5}
	for sev, num := range want {
		rec := publishOne(t, sev, "m")
		if rec.Severity != num || rec.SeverityText == "" {
			t.Errorf("severity %d: got %d %q, want %d with a text", sev, rec.Severity, rec.SeverityText, num)
		}
	}
}

// LOG-011: a structured level in the message wins over the header, even
// when it is less severe; the event rail keeps the header code.
func TestProcessLogMessage_MessageLevelWinsOverHeader(t *testing.T) {
	rec := publishOne(t, 3, `{"level":"info","msg":"retry ok"}`)
	if rec.Severity != agentstate.LogSeverityInfo || rec.SeverityText != "info" {
		t.Errorf("got %d %q, want 9 info", rec.Severity, rec.SeverityText)
	}
	if rec.Attributes["syslog.severity_code"] != "3" {
		t.Errorf("syslog.severity_code = %q, want the header's 3", rec.Attributes["syslog.severity_code"])
	}
	if rec.TypedAttributes[agentstate.TransportSeverityAttr] != int64(17) || rec.Attributes[agentstate.TransportSeverityAttr] != "17" {
		t.Errorf("transport severity = %v / %q, want 17 kept", rec.TypedAttributes[agentstate.TransportSeverityAttr], rec.Attributes[agentstate.TransportSeverityAttr])
	}
	rec = publishOne(t, 3, "ERROR: free text keeps the header")
	if _, ok := rec.Attributes[agentstate.TransportSeverityAttr]; ok {
		t.Errorf("free text: transport severity set although the header stood")
	}
	if rec.Severity != agentstate.LogSeverityError || rec.SeverityText != "err" {
		t.Errorf("free text: got %d %q, want 17 err", rec.Severity, rec.SeverityText)
	}
}
