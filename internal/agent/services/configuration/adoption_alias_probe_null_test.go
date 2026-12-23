package configuration

import (
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestAdoptProbeAliasNullAndTrue(t *testing.T) {
	registerAliasSpecs()

	tests := []struct {
		name         string
		managedValue any
		wantLocal    bool
	}{
		{name: "null keeps local name", managedValue: nil, wantLocal: true},
		{name: "true uses managed name", managedValue: true, wantLocal: false},
	}

	for _, direction := range aliasDirections {
		t.Run(direction.name, func(t *testing.T) {
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					enabled := true
					cfg := LocalConfigurationData{
						Probes: []ProbeConfig{
							{
								Name:    "p1",
								Type:    "aliasprobe",
								Enabled: &enabled,
								Params: ProbeConfigParams{
									direction.local.server: "probe.local",
									direction.local.detail: false,
								},
							},
						},
					}
					target := overlayTarget{cfg: &cfg, configPath: aliasProbeConfigPath(t, direction.local)}
					managed := extension.ManagedProbe{
						Name:    "p1",
						Type:    "aliasprobe",
						Enabled: true,
						Params:  map[string]any{direction.managed.detail: tt.managedValue},
					}

					if !target.AdoptProbe(managed) {
						t.Fatal("AdoptProbe() = false, want true")
					}

					params := cfg.Probes[0].Params
					if got := params[direction.local.server]; got != "probe.local" {
						t.Errorf("server = %#v, want probe.local", got)
					}
					if tt.wantLocal {
						if got := params[direction.local.detail]; got != false {
							t.Errorf("local detail = %#v, want false", got)
						}
						return
					}
					if got := params[direction.managed.detail]; got != true {
						t.Errorf("managed detail = %#v, want true", got)
					}
					if _, ok := params[direction.local.detail]; ok {
						t.Errorf("local detail %q still present", direction.local.detail)
					}
				})
			}
		})
	}
}
