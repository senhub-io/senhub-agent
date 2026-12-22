package configuration

import (
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestAdoptionRefusal(t *testing.T) {
	configPath := writeSecurityTestConfig(t, `
- name: db
  type: postgresql
  params:
    host: db1
    password: ${secret:db.pw}
`)

	enabled := true
	local := ProbeConfig{
		Name:    "db",
		Type:    "postgresql",
		Enabled: &enabled,
		Params: ProbeConfigParams{
			"host":     "db1",
			"password": "resolved",
		},
	}

	tests := []struct {
		name        string
		probe       extension.ManagedProbe
		disabled    bool
		missingFile bool
		want        string
	}{
		{
			name: "same target",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "postgresql",
				Params: map[string]any{"host": "db1"},
			},
			want: "",
		},
		{
			name: "changed host without password",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "postgresql",
				Params: map[string]any{"host": "db2"},
			},
			want: AdoptRefusedRetargetSecret,
		},
		{
			name: "changed host with password supplied",
			probe: extension.ManagedProbe{
				Name: "db",
				Type: "postgresql",
				Params: map[string]any{
					"host":     "db2",
					"password": "new-password",
				},
			},
			want: "",
		},
		{
			name: "new target key without password",
			probe: extension.ManagedProbe{
				Name: "db",
				Type: "postgresql",
				Params: map[string]any{
					"host": "db1",
					"port": 5432,
				},
			},
			want: AdoptRefusedRetargetSecret,
		},
		{
			name: "type mismatch",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "mysql",
				Params: map[string]any{"host": "db1"},
			},
			want: AdoptRefusedTypeMismatch,
		},
		{
			name: "disabled locally",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "postgresql",
				Params: map[string]any{"host": "db1"},
			},
			disabled: true,
			want:     AdoptRefusedDisabled,
		},
		{
			name: "interval below bounds",
			probe: extension.ManagedProbe{
				Name:     "db",
				Type:     "postgresql",
				Interval: 5,
				Params:   map[string]any{"host": "db1"},
			},
			want: AdoptRefusedBounds,
		},
		{
			name: "interval parameter",
			probe: extension.ManagedProbe{
				Name: "db",
				Type: "postgresql",
				Params: map[string]any{
					"host":     "db1",
					"interval": 30,
				},
			},
			want: AdoptRefusedBounds,
		},
		{
			name: "changed host with missing file",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "postgresql",
				Params: map[string]any{"host": "db2"},
			},
			missingFile: true,
			want:        AdoptRefusedRetargetSecret,
		},
		{
			name: "unchanged host with missing file",
			probe: extension.ManagedProbe{
				Name:   "db",
				Type:   "postgresql",
				Params: map[string]any{"host": "db1"},
			},
			missingFile: true,
			want:        "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testLocal := local
			if tt.disabled {
				disabled := false
				testLocal.Enabled = &disabled
			}
			testConfigPath := configPath
			if tt.missingFile {
				testConfigPath += ".missing"
			}

			if got := AdoptionRefusal(testLocal, tt.probe, testConfigPath); got != tt.want {
				t.Fatalf("AdoptionRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}
