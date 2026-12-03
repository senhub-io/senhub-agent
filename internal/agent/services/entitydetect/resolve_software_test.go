package entitydetect

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
)

func TestResolveSoftwareDefaultsOff(t *testing.T) {
	cfg := Resolve(&configuration.EntitiesConfig{Enabled: true}, nil, "agent")
	if cfg.SoftwareEnabled {
		t.Fatal("an entities block without software must leave the inventory off")
	}
	if cfg.SoftwareInterval != time.Hour {
		t.Fatalf("default software interval = %v, want 1h", cfg.SoftwareInterval)
	}
}

func TestResolveSoftwareReadsItsBlock(t *testing.T) {
	cfg := Resolve(&configuration.EntitiesConfig{Enabled: true, Software: &configuration.EntitiesSoftwareConfig{Enabled: true, Interval: "30m"}}, nil, "agent")
	if !cfg.SoftwareEnabled || cfg.SoftwareInterval != 30*time.Minute {
		t.Fatalf("software = %v every %v, want on every 30m", cfg.SoftwareEnabled, cfg.SoftwareInterval)
	}
}
