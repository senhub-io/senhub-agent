package linuxlogs

import (
	"bufio"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

func bufioReaderFromString(s string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(s))
}

func testLogger() *logger.ModuleLogger {
	return logger.NewModuleLogger(logger.NewLogger(&cliArgs.ParsedArgs{}), "test")
}

func TestParseConfig_Defaults(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Priority != DefaultPriority {
		t.Errorf("Priority=%d, want %d", cfg.Priority, DefaultPriority)
	}
	if len(cfg.Units) != 0 || len(cfg.Identifiers) != 0 {
		t.Errorf("filters not empty: units=%v ids=%v", cfg.Units, cfg.Identifiers)
	}
	if cfg.IncludeBoot {
		t.Errorf("IncludeBoot should default to false")
	}
}

func TestParseConfig_AllFields(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{
		"units":        []interface{}{"ssh.service", "nginx.service"},
		"identifiers":  []interface{}{"sshd", "kernel"},
		"priority":     float64(4),
		"include_boot": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Priority != 4 {
		t.Errorf("Priority=%d", cfg.Priority)
	}
	if len(cfg.Units) != 2 || cfg.Units[0] != "ssh.service" {
		t.Errorf("Units=%v", cfg.Units)
	}
	if len(cfg.Identifiers) != 2 || cfg.Identifiers[1] != "kernel" {
		t.Errorf("Identifiers=%v", cfg.Identifiers)
	}
	if !cfg.IncludeBoot {
		t.Errorf("IncludeBoot=false")
	}
}

func TestParseConfig_RejectsBadPriority(t *testing.T) {
	_, err := parseConfig(map[string]interface{}{"priority": float64(99)})
	if err == nil || !strings.Contains(err.Error(), "priority") {
		t.Errorf("expected priority error, got: %v", err)
	}
}

// Regression for #136: yaml.v2 decodes integer literals into `int`,
// not `float64`. Pre-fix `parseConfig` only matched float64 so any
// YAML config (the real-world shape) silently fell back to the
// default priority.
func TestParseConfig_AcceptsIntPriority(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{"priority": 3})
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Priority != 3 {
		t.Errorf("Priority=%d, want 3", cfg.Priority)
	}
}

func TestBuildJournalctlArgs_DefaultsSinceNow(t *testing.T) {
	args := buildJournalctlArgs(LinuxLogsProbeConfig{Priority: DefaultPriority}, "")

	requires := []string{"--output=json", "--no-pager", "--follow", "--since=now", "--priority=7"}
	for _, want := range requires {
		if !contains(args, want) {
			t.Errorf("missing %q in args: %v", want, args)
		}
	}
}

func TestBuildJournalctlArgs_OmitsSinceWhenIncludeBoot(t *testing.T) {
	args := buildJournalctlArgs(LinuxLogsProbeConfig{Priority: DefaultPriority, IncludeBoot: true}, "")
	if contains(args, "--since=now") {
		t.Errorf("--since=now leaked when IncludeBoot=true: %v", args)
	}
}

func TestBuildJournalctlArgs_FiltersAndPriority(t *testing.T) {
	args := buildJournalctlArgs(LinuxLogsProbeConfig{
		Priority:    3,
		Units:       []string{"ssh.service"},
		Identifiers: []string{"kernel"},
	}, "")
	for _, want := range []string{"--unit=ssh.service", "--identifier=kernel", "--priority=3"} {
		if !contains(args, want) {
			t.Errorf("missing %q: %v", want, args)
		}
	}
}

func TestParseRealtime_RoundTrip(t *testing.T) {
	// Microseconds since epoch as per __REALTIME_TIMESTAMP.
	got := parseRealtime("1700000000123456")
	want := time.Unix(1700000000, 123456000)
	if !got.Equal(want) {
		t.Errorf("got=%v want=%v", got, want)
	}
}

func TestParseRealtime_FallsBackOnGarbage(t *testing.T) {
	before := time.Now().Add(-time.Second)
	got := parseRealtime("not-a-number")
	after := time.Now().Add(time.Second)
	if got.Before(before) || got.After(after) {
		t.Errorf("garbage timestamp didn't fall back to now: %v", got)
	}
}

func TestParseEntry_PopulatesFields(t *testing.T) {
	entry := journalEntry{
		Priority:         "4", // warning
		Message:          "thing happened",
		Hostname:         "edge-01",
		SystemdUnit:      "ssh.service",
		SyslogIdentifier: "sshd",
		PID:              "4321",
		RealtimeUS:       "1700000000000000",
	}
	got := parseEntry(entry, "linux-logs-1")
	if got.Body != "thing happened" {
		t.Errorf("Body=%q", got.Body)
	}
	if got.Severity != agentstate.LogSeverityWarn {
		t.Errorf("Severity=%d", got.Severity)
	}
	if got.SeverityText != "warning" {
		t.Errorf("SeverityText=%q", got.SeverityText)
	}
	if got.Attributes["systemd.hostname"] != "edge-01" {
		t.Errorf("systemd.hostname=%q", got.Attributes["systemd.hostname"])
	}
	if got.Attributes["systemd.unit"] != "ssh.service" {
		t.Errorf("systemd.unit=%q", got.Attributes["systemd.unit"])
	}
	if got.Attributes["syslog.appname"] != "sshd" {
		t.Errorf("syslog.appname=%q", got.Attributes["syslog.appname"])
	}
	if got.Attributes["process.pid"] != "4321" {
		t.Errorf("process.pid=%q", got.Attributes["process.pid"])
	}
	if got.ProducerProbeName != "linux-logs-1" || got.ProducerProbeType != "linux_logs" {
		t.Errorf("producer identity wrong: name=%q type=%q",
			got.ProducerProbeName, got.ProducerProbeType)
	}
	want := time.Unix(1700000000, 0)
	if !got.Timestamp.Equal(want) {
		t.Errorf("Timestamp=%v want %v", got.Timestamp, want)
	}
}

func TestDrainReader_ParsesAndPublishes(t *testing.T) {
	// Use the real publish path; verify by subscribing.
	ch := agentstate.SubscribeLogs(8)
	defer agentstate.UnsubscribeLogs(ch)

	// Two valid lines + one malformed line in between.
	input := `{"PRIORITY":"6","MESSAGE":"hi","_HOSTNAME":"h","__REALTIME_TIMESTAMP":"1700000000000000"}
not json at all
{"PRIORITY":"3","MESSAGE":"boom","_HOSTNAME":"h","__REALTIME_TIMESTAMP":"1700000001000000"}
`
	r := bufioReaderFromString(input)
	var emitted atomic.Uint64
	drainReader(r, testLogger(), "linux-logs-test", nil, &emitted, nil)

	// Drain everything that was published.
	deadline := time.After(2 * time.Second)
	got := []agentstate.LogRecord{}
loop:
	for {
		select {
		case rec := <-ch:
			got = append(got, rec)
		case <-deadline:
			break loop
		default:
			break loop
		}
	}
	if len(got) != 2 {
		t.Fatalf("got %d records, want 2 (the two valid lines)", len(got))
	}
	if got[0].Body != "hi" || got[1].Body != "boom" {
		t.Errorf("bodies=%q,%q", got[0].Body, got[1].Body)
	}
	if got[1].Severity != agentstate.LogSeverityError {
		t.Errorf("second record severity=%d, want ERROR (17)", got[1].Severity)
	}
	// The throughput self-metric counts only the published records, not the
	// malformed line (#701).
	if emitted.Load() != 2 {
		t.Errorf("emitted = %d, want 2 (malformed line not counted)", emitted.Load())
	}
}

func TestLinuxLogs_SelfMetricRoutesToOTLP(t *testing.T) {
	// Regression for #701: the conduit's self-metric must route to the
	// metric sinks (it used to return []string{}, dropping any datapoint).
	baseLogger := logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"})
	probe, err := NewLinuxLogsProbe(map[string]interface{}{}, baseLogger)
	if err != nil {
		t.Fatalf("NewLinuxLogsProbe: %v", err)
	}
	p := probe.(*LinuxLogsProbe)

	has := false
	for _, s := range p.GetTargetStrategies() {
		if s == "otlp" {
			has = true
		}
	}
	if !has {
		t.Errorf("GetTargetStrategies %v must include otlp", p.GetTargetStrategies())
	}

	// Collect emits the self-metric (value 0 with no reader running).
	pts, err := p.Collect()
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, dp := range pts {
		if dp.Name == "senhub.linux_logs.records_emitted" {
			found = true
		}
	}
	if !found {
		t.Errorf("Collect did not emit senhub.linux_logs.records_emitted; got %+v", pts)
	}
}

// TestNextBackoff pins the supervisor's restart backoff: it doubles each call
// and saturates at the max so a crash-looping journalctl can't spin.
func TestNextBackoff(t *testing.T) {
	if got := nextBackoff(journalRestartBackoffMin); got != 2*time.Second {
		t.Errorf("nextBackoff(1s) = %v, want 2s", got)
	}
	if got := nextBackoff(4 * time.Second); got != 8*time.Second {
		t.Errorf("nextBackoff(4s) = %v, want 8s", got)
	}
	// Saturates at the cap and never exceeds it.
	if got := nextBackoff(journalRestartBackoffMax); got != journalRestartBackoffMax {
		t.Errorf("nextBackoff(max) = %v, want %v", got, journalRestartBackoffMax)
	}
	if got := nextBackoff(40 * time.Second); got != journalRestartBackoffMax {
		t.Errorf("nextBackoff(40s) = %v, want %v (capped)", got, journalRestartBackoffMax)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// A journal hostname is the short kernel name; emitting it as a
// record-level host.name collides with the canonical FQDN the resource
// carries and splits one host in two downstream (#844).
func TestParseEntry_NeverEmitsRecordLevelHostName(t *testing.T) {
	entry := journalEntry{
		Priority:   "6",
		Message:    "hello",
		Hostname:   "edge-01",
		RealtimeUS: "1700000000000000",
	}
	got := parseEntry(entry, "linux-logs-1")
	if v, ok := got.Attributes["host.name"]; ok {
		t.Errorf("host.name must not be a record attribute, got %q", v)
	}
	if got.Attributes["systemd.hostname"] != "edge-01" {
		t.Errorf("systemd.hostname=%q", got.Attributes["systemd.hostname"])
	}
}
