package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "senhub-agent.go/internal/agent/probes/event"
)

// Verify that config validation accepts known log outputs and rejects outputs that cannot receive logs.
func TestConfigCheckEventProbeLogStrategies(t *testing.T) {
	tests := []struct {
		name            string
		probes          string
		wantZeroErrors  bool
		wantLoadSuccess bool
		minErrors       int
		wantOutput      string
	}{
		{
			name: "otlp accepted",
			probes: `probes:
  - name: event
    type: event
    log_strategies: [otlp]
`,
			wantZeroErrors:  true,
			wantLoadSuccess: true,
			wantOutput:      "logs routed to otlp",
		},
		{
			name: "removed event output warned, not refused",
			probes: `probes:
  - name: event
    type: event
    log_strategies: [event, otlp]
`,
			wantZeroErrors:  true,
			wantLoadSuccess: true,
			wantOutput:      `log_strategies names "event", removed in 0.7.5; the name is ignored`,
		},
		{
			name: "only removed event output routes nowhere",
			probes: `probes:
  - name: event
    type: event
    log_strategies: [event]
`,
			wantZeroErrors:  true,
			wantLoadSuccess: true,
			wantOutput:      "logs now go to no output until you set log_strategies",
		},
		{
			name: "prometheus refused",
			probes: `probes:
  - name: event
    type: event
    log_strategies: [otlp, prometheus]
`,
			wantLoadSuccess: true,
			minErrors:       1,
			wantOutput:      `log_strategies names "prometheus", which cannot receive logs`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent-config.yaml")
			config := parityConfig(parityStorage, tc.probes)
			if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}

			var outcome checkOutcome
			out := captureStdout(t, func() {
				outcome = checkConfig(path)
			})

			if tc.wantZeroErrors && outcome.errors != 0 {
				t.Errorf("error count = %d, want 0; output:\n%s", outcome.errors, out)
			}
			if outcome.errors < tc.minErrors {
				t.Errorf("error count = %d, want at least %d; output:\n%s", outcome.errors, tc.minErrors, out)
			}
			if tc.wantLoadSuccess && outcome.loadErr != nil {
				t.Errorf("load error = %v, want nil; output:\n%s", outcome.loadErr, out)
			}
			if !strings.Contains(out, tc.wantOutput) {
				t.Errorf("output does not contain %q; output:\n%s", tc.wantOutput, out)
			}
		})
	}
}
