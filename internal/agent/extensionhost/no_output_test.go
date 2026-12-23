package extensionhost

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
)

func TestCollectHealthNoOutput(t *testing.T) {
	tests := []struct {
		name        string
		noOutput    bool
		wantHealthy bool
	}{
		{name: "no output", noOutput: true, wantHealthy: false},
		{name: "output configured", noOutput: false, wantHealthy: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			health := CollectHealth(configuration.ConfigurationData{NoOutput: tc.noOutput}, time.Time{})
			if health.Healthy != tc.wantHealthy || health.NoOutput != tc.noOutput {
				t.Fatalf("CollectHealth() = %+v, want Healthy=%v NoOutput=%v", health, tc.wantHealthy, tc.noOutput)
			}
		})
	}
}

type restoreTrackingConfig struct {
	*fakeConfig
	restores int
}

func (f *restoreTrackingConfig) Restore() error {
	f.restores++
	return nil
}

func TestRestoreConfigReachesConfigRestore(t *testing.T) {
	cfg := &restoreTrackingConfig{fakeConfig: &fakeConfig{}}
	h := &host{deps: Deps{Config: cfg}}
	if err := h.RestoreConfig(); err != nil {
		t.Fatalf("RestoreConfig: %v", err)
	}
	if cfg.restores != 1 || cfg.reloads != 0 {
		t.Fatalf("restores=%d reloads=%d, want 1 and 0", cfg.restores, cfg.reloads)
	}
}
