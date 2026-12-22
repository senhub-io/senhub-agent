package status

import (
	"strings"
	"testing"
)

func TestCLIFormatterRemovedOutputsEmpty(t *testing.T) {
	f := &CLIFormatter{}
	if got := f.formatRemovedOutputs(nil); got != "" {
		t.Fatalf("formatRemovedOutputs(nil) = %q, want empty string", got)
	}
}

func TestCLIFormatterRemovedOutputsEntries(t *testing.T) {
	f := &CLIFormatter{}
	got := f.formatRemovedOutputs([]RemovedOutput{
		{
			Output:      "senhub",
			File:        "/etc/senhub/outputs.yaml",
			RemovedIn:   "0.7.5",
			Replacement: "otlp",
		},
		{
			Output:      "event",
			Probe:       "probe-a",
			RemovedIn:   "0.7.5",
			Replacement: "otlp",
		},
	})

	for _, want := range []string{"senhub", "event", "/etc/senhub/outputs.yaml", "log_strategies of probe", "use "} {
		if !strings.Contains(got, want) {
			t.Errorf("formatRemovedOutputs() output %q does not contain %q", got, want)
		}
	}
}
