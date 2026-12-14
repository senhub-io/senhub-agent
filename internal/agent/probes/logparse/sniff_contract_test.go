package logparse

import (
	"testing"

	"senhub-agent.go/internal/agent/services/agentstate"
)

func TestSniffContract(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantSev  agentstate.LogSeverity
		wantText string
		wantOK   bool
	}{
		{
			name:    "free text with level word is not a level",
			line:    "Failed password for level=info from 192.0.2.7",
			wantSev: agentstate.LogSeverityUnspecified,
		},
		{
			name:     "logfmt empty quoted value stays structured",
			line:     `level=error msg=""`,
			wantSev:  agentstate.LogSeverityError,
			wantText: "error",
			wantOK:   true,
		},
		{
			name:     "logfmt empty unquoted value stays structured",
			line:     "level=warn err=",
			wantSev:  agentstate.LogSeverityWarn,
			wantText: "warn",
			wantOK:   true,
		},
		{
			name:     "logfmt quoted value with space",
			line:     `msg="a b" level=info`,
			wantSev:  agentstate.LogSeverityInfo,
			wantText: "info",
			wantOK:   true,
		},
		{
			name:     "logfmt escaped quotes in value",
			line:     `msg="say \"hi\" now" level=info`,
			wantSev:  agentstate.LogSeverityInfo,
			wantText: "info",
			wantOK:   true,
		},
		{
			name:    "logfmt bare word is prose",
			line:    "msg=a b level=info",
			wantSev: agentstate.LogSeverityUnspecified,
		},
		{
			name:     "json level field",
			line:     `{"level":"error","msg":"x"}`,
			wantSev:  agentstate.LogSeverityError,
			wantText: "error",
			wantOK:   true,
		},
		{
			name:    "json level word inside value is not a level",
			line:    `{"msg":"level=debug"}`,
			wantSev: agentstate.LogSeverityUnspecified,
		},
		{
			name:     "klog prefix",
			line:     "E1214 09:01:02.123456 1 x.go:1] boom",
			wantSev:  agentstate.LogSeverityError,
			wantText: "E",
			wantOK:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sev, text := SniffSeverity(tt.line)
			if sev != tt.wantSev || text != tt.wantText {
				t.Fatalf("SniffSeverity(%q) = (%v, %q), want (%v, %q)",
					tt.line, sev, text, tt.wantSev, tt.wantText)
			}
			msgSev, _, ok := MessageLevel(tt.line)
			if ok != tt.wantOK {
				t.Fatalf("MessageLevel(%q) ok = %v, want %v", tt.line, ok, tt.wantOK)
			}
			if ok && msgSev != tt.wantSev {
				t.Fatalf("MessageLevel(%q) severity = %v, want %v", tt.line, msgSev, tt.wantSev)
			}
		})
	}
}

func TestLogfmtHasBareWord(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{line: `level=info msg="a b"`, want: false},
		{line: `level=info msg=a b`, want: true},
		{line: `msg="say \"hi\"" level=info`, want: false},
		{line: "err= level=warn", want: false},
		{line: "Failed password for level=info from 192.0.2.7", want: true},
	}
	for _, tt := range tests {
		if got := logfmtHasBareWord(tt.line); got != tt.want {
			t.Errorf("logfmtHasBareWord(%q) = %v, want %v", tt.line, got, tt.want)
		}
	}
}
