package logparse

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// The telemetry contract (section 6) reads a level only where the source
// states it in a structured form; a level word in free text is never a level.
func TestSniffSeverity_StructuredFormsOnly(t *testing.T) {
	cases := []struct {
		line string
		want agentstate.LogSeverity
		text string
	}{
		{`ts=2026-12-14T08:00:00Z level=error msg="upstream unreachable" upstream=10.0.0.5`, agentstate.LogSeverityError, "error"},
		{`ts=2026-12-14T08:00:01Z level=warn msg="slow query"`, agentstate.LogSeverityWarn, "warn"},
		{`ts=2026-10-12T14:00:00Z lvl="error" msg="boom"`, agentstate.LogSeverityError, "error"},
		{`level=notice msg=hello`, agentstate.LogSeverityInfo, "notice"},
		{`level=chatty msg="something"`, agentstate.LogSeverityUnspecified, "chatty"},
		{`LEVEL=warn msg=x`, agentstate.LogSeverityWarn, "warn"},
		{`ts=1 Severity=error msg=x`, agentstate.LogSeverityError, "error"},
		{`{"time":"2026-12-14T08:00:00Z","level":"ERROR","msg":"payment failed"}`, agentstate.LogSeverityError, "ERROR"},
		{`{"time":"2026-12-14T08:00:00Z","level":"debug","msg":"cache hit"}`, agentstate.LogSeverityDebug, "debug"},
		{`{"severity":"ERROR"}`, agentstate.LogSeverityError, "ERROR"},
		{`{"lvl":"dbg","msg":"x"}`, agentstate.LogSeverityDebug, "dbg"},
		{`E1214 08:00:00.123456    1234 controller.go:114] failed to sync pod`, agentstate.LogSeverityError, "E"},
		{`I1214 08:00:00.123456    1234 controller.go:120] synced`, agentstate.LogSeverityInfo, "I"},
		{`W0907 10:00:00.123456 12345 klog.go:42] message`, agentstate.LogSeverityWarn, "W"},
		{`F0907 10:00:00.123456 12345 klog.go:42] message`, agentstate.LogSeverityFatal, "F"},
	}
	for _, c := range cases {
		got, text := SniffSeverity(c.line)
		if got != c.want || text != c.text {
			t.Errorf("%q: got %d %q, want %d %q", c.line, got, text, c.want, c.text)
		}
	}
}

func TestSniffSeverity_FreeTextStaysUnspecified(t *testing.T) {
	lines := []string{
		"Backup finished with 0 errors in 42 s",
		"The error page template was updated",
		"WARNING: this is a banner, not a level",
		"ERROR something",
		"error: connection refused",
		"2026-09-07T15:31:52Z INFO tick 25 replica=x",
		"2026/09/07 19:55:26 [error] 9#9: *80 open() failed",
		"[core:error] something",
		"2026-09-07 10:00:00 [WRN] Disk usage above 80%",
		"Sep 07, 2026 10:00:00 AM com.example.Main main SEVERE: something failed",
		"2026-09-07 10:00:00 UTC [12345]: LOG:  statement: SELECT 1",
		`203.0.113.7 - - [13/Oct/2026:10:01:02 +0200] "GET /x HTTP/1.1" 500 157 "-" "curl/8.5.0"`,
		"request levelled=error by the user",
		"I0907 is a ticket number",
		"",
	}
	for _, line := range lines {
		if got, text := SniffSeverity(line); got != agentstate.LogSeverityUnspecified || text != "" {
			t.Errorf("%q: got %d %q, want no level", line, got, text)
		}
	}
}

func TestParseLine_RawKeepsBodyAndLeavesFreeTextUnspecified(t *testing.T) {
	line := `level=info msg="caractères accentués et \"guillemets\""  extra=1`
	rec, _ := ParseLine(ParserConfig{Type: ParserRaw}, line, time.Now(), "p", "filetail")
	if rec.Body != line {
		t.Errorf("body changed: %q", rec.Body)
	}
	if rec.Severity != agentstate.LogSeverityInfo || rec.SeverityText != "info" {
		t.Errorf("got %d %q, want info", rec.Severity, rec.SeverityText)
	}
	rec, _ = ParseLine(ParserConfig{Type: ParserRaw}, "2026-09-07 10:00:00 WARN disk almost full", time.Now(), "p", "filetail")
	if rec.Severity != agentstate.LogSeverityUnspecified || rec.SeverityText != "" {
		t.Errorf("free text must carry no level, got %d %q", rec.Severity, rec.SeverityText)
	}
}

func TestParseLine_ParsedLevelIsNotOverriddenByMessageText(t *testing.T) {
	rec, _ := ParseLine(ParserConfig{Type: ParserJSON}, `{"level":"debug","msg":"ERROR-looking text"}`, time.Now(), "p", "filetail")
	if rec.Severity != agentstate.LogSeverityDebug {
		t.Errorf("got %v, want debug", rec.Severity)
	}
}

// A message overrides its transport priority only when the whole message is
// structured; a key=value fragment inside prose must not lower a severity.
func TestMessageLevel_WholeMessageMustBeStructured(t *testing.T) {
	cases := []struct {
		body string
		ok   bool
	}{
		{`level=error msg="db down"`, true},
		{`ts=2026-12-14T08:00:00Z level=info msg=x`, true},
		{`{"level":"info","msg":"retry ok"}`, true},
		{`E1214 08:00:00.123456    1234 controller.go:114] failed`, true},
		{`Failed password for level=info from 192.0.2.7 port 22`, false},
		{`user "x level=debug" denied`, false},
		{`{"level":"info"} trailing prose`, false},
		{`ERROR something`, false},
		{`E2024 01:02:03:04 not a klog header`, false},
		{`msg=Failed password for level=info from 192.0.2.7`, false},
		{`level=error msg=x level=info`, false},
		{`user=x level=info status=denied`, true},
		{`msg="user level=info" status=denied`, false},
		{`{"msg":"x \"level\":\"info\"","status":"denied"}`, false},
		{`{"level":50,"msg":"pino error"}`, true},
	}
	for _, c := range cases {
		if _, _, ok := MessageLevel(c.body); ok != c.ok {
			t.Errorf("%q: ok = %v, want %v", c.body, ok, c.ok)
		}
	}
}
