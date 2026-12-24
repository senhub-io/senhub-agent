package sensor

import (
	"context"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func TestNoOutputStopsAndRestartsProbes(t *testing.T) {
	provider := &MockConfigProvider{}
	provider.config.Probes = []configuration.ProbeConfig{{
		Name:   "mem",
		Type:   "memory",
		Params: map[string]interface{}{"interval": 30},
	}}
	add := func([]datapoint.DataPoint, data_store.StrategyRouter) error { return nil }
	s := NewSensor(add, provider, logger.NewLogger(&cliArgs.ParsedArgs{})).(*sensor)
	t.Cleanup(func() {
		for _, p := range s.startedProbes {
			_ = p.Shutdown(context.Background())
		}
	})

	if err := s.SyncConfiguration(); err != nil || len(s.startedProbes) != 1 {
		t.Fatalf("first start: err=%v running=%d", err, len(s.startedProbes))
	}
	provider.config.NoOutput = true
	if err := s.SyncConfiguration(); err != nil {
		t.Fatalf("no-output sync: %v", err)
	}
	if len(s.startedProbes) != 0 {
		t.Fatalf("running probes with no output = %d, want 0", len(s.startedProbes))
	}
	provider.config.NoOutput = false
	if err := s.SyncConfiguration(); err != nil {
		t.Fatalf("output restore sync: %v", err)
	}
	if len(s.startedProbes) != 1 {
		t.Fatalf("running probes after output return = %d, want 1", len(s.startedProbes))
	}
}
