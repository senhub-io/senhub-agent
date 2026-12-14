package linuxlogs

import (
	"strconv"
	"testing"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// Telemetry contract, section 6: PRIORITY through the contract's syslog
// table; a level the message states in a structured field wins (LOG-010);
// free text never yields a level of its own (LOG-012).
func TestParseEntry_ContractSeverity(t *testing.T) {
	cases := []struct {
		id       string
		priority string
		message  string
		want     agentstate.LogSeverity
		text     string
	}{
		{"LOG-002 err", "3", "Failed to start nginx.service", agentstate.LogSeverityError, "err"},
		{"LOG-002 info", "6", "Started session 42 of user deploy.", agentstate.LogSeverityInfo, "info"},
		{"LOG-010 message level wins", "6", `level=error msg="db down"`, agentstate.LogSeverityError, "error"},
		{"LOG-011 less severe message wins", "3", `{"level":"info","msg":"retry ok"}`, agentstate.LogSeverityInfo, "info"},
		{"LOG-012 free text keeps priority", "4", "disk almost full on /var", agentstate.LogSeverityWarn, "warning"},
		{"free text word is not a level", "6", "ERROR in the banner", agentstate.LogSeverityInfo, "info"},
		{"unknown message level keeps priority", "4", "level=chatty msg=x", agentstate.LogSeverityWarn, "warning"},
	}
	for _, c := range cases {
		rec := parseEntry(journalEntry{Priority: c.priority, Message: c.message}, "j")
		if rec.Severity != c.want || rec.SeverityText != c.text {
			t.Errorf("%s: got %d %q, want %d %q", c.id, rec.Severity, rec.SeverityText, c.want, c.text)
		}
		_, kept := rec.TypedAttributes[agentstate.TransportSeverityAttr]
		if differs := rec.Severity != agentstate.SyslogPriorityToSeverity(mustAtoi(t, c.priority)); kept != differs {
			t.Errorf("%s: transport severity kept = %v, want %v", c.id, kept, differs)
		}
		if rec.Body != c.message {
			t.Errorf("%s: body changed to %q", c.id, rec.Body)
		}
	}
}

func TestParseEntry_ProseCannotLowerPriority(t *testing.T) {
	rec := parseEntry(journalEntry{Priority: "3", Message: "Failed password for level=info from 192.0.2.7"}, "j")
	if rec.Severity != agentstate.LogSeverityError {
		t.Errorf("got %d %q, want the PRIORITY err to stand", rec.Severity, rec.SeverityText)
	}
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
