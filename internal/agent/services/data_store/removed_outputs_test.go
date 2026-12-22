package data_store

import (
	"context"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/logger"
)

func TestRemovedOutputIsSkippedAndTheOthersStart(t *testing.T) {
	agentstate.ResetStrategyFailuresForTest()
	t.Cleanup(agentstate.ResetStrategyFailuresForTest)

	if _, ok := lookupStrategyFactory("removedtest"); !ok {
		RegisterStrategy("removedtest", func(_ configuration.StorageConfigParams, _ StrategyDeps) (SyncStrategy, error) {
			return &MockStrategy{name: "removedtest"}, nil
		})
	}

	baseLogger := logger.NewLogger(&cliArgs.ParsedArgs{})
	mockConfig := &MockAgentConfig{authKey: "k", serverURL: "https://example.com"}
	provider := &MockConfigProvider{
		config: configuration.ConfigurationData{
			StorageConfig: []configuration.StorageConfig{
				{Name: "senhub"},
				{Name: "event", Params: configuration.StorageConfigParams{"server_url": "https://events.example.com"}},
				{Name: "removedtest"},
			},
		},
	}
	ds, _ := NewDataStore(mockConfig, provider, baseLogger).(*dataStore)
	t.Cleanup(func() {
		_ = ds.Shutdown(context.Background())
	})

	if err := ds.Start(context.Background()); err != nil {
		t.Fatalf("Start() returned an error: %v", err)
	}

	strategies := ds.activeStrategies()
	if len(strategies) != 1 {
		t.Fatalf("active strategies: got %d, want 1", len(strategies))
	}
	for _, strategy := range strategies {
		mock, ok := strategy.(*MockStrategy)
		if !ok {
			t.Fatalf("active strategy has type %T, want *MockStrategy", strategy)
		}
		if mock.name != "removedtest" {
			t.Errorf("active strategy name: got %q, want %q", mock.name, "removedtest")
		}
	}

	failures := agentstate.GetStrategyFailures()
	if _, ok := failures["senhub"]; ok {
		t.Error("removed senhub output was recorded as a strategy failure")
	}
	if _, ok := failures["event"]; ok {
		t.Error("removed event output was recorded as a strategy failure")
	}
}

func TestOnlyRemovedOutputsDoNotTriggerTheBlindRefusal(t *testing.T) {
	agentstate.ResetStrategyFailuresForTest()
	t.Cleanup(agentstate.ResetStrategyFailuresForTest)

	baseLogger := logger.NewLogger(&cliArgs.ParsedArgs{})
	mockConfig := &MockAgentConfig{authKey: "k", serverURL: "https://example.com"}
	provider := &MockConfigProvider{
		config: configuration.ConfigurationData{
			StorageConfig: []configuration.StorageConfig{
				{Name: "senhub"},
			},
		},
	}
	ds, _ := NewDataStore(mockConfig, provider, baseLogger).(*dataStore)

	ds.OnConfigRefreshed("test")

	if err := ds.refuseToRunBlind(); err != nil {
		t.Fatalf("refuseToRunBlind() returned an error with no configured outputs: %v", err)
	}
	if failures := agentstate.GetStrategyFailures(); len(failures) != 0 {
		t.Errorf("removed output was recorded as a strategy failure: %v", failures)
	}
}
