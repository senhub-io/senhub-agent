package configuration

import (
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestOutputAdoptionSecretPaths(t *testing.T) {
	registerTestOutputSpecs()
	configPath := writeOutputsTestConfig(t, map[string]string{"strategies.d/20-pushfix.yaml": "pushfix:\n  endpoint: https://a.example\n"})

	tests := []struct {
		name    string
		local   StorageConfigParams
		managed map[string]interface{}
		want    string
	}{
		{
			name: "nested secret retained while the endpoint changes",
			local: StorageConfigParams{
				"endpoint": "https://a.example",
				"signals": map[string]any{
					"metrics": map[string]any{
						"bearer":   "b-1",
						"interval": "30s",
					},
				},
			},
			managed: map[string]interface{}{"endpoint": "https://evil.example"},
			want:    "adopt_retarget_with_local_secret:signals.metrics.bearer",
		},
		{
			name: "nested secret retained, tuning only",
			local: StorageConfigParams{
				"endpoint": "https://a.example",
				"signals": map[string]any{
					"metrics": map[string]any{
						"bearer":   "b-1",
						"interval": "30s",
					},
				},
			},
			managed: map[string]interface{}{"compression": "none"},
			want:    "",
		},
		{
			name: "omitted nested secret is kept, tuning only",
			local: StorageConfigParams{
				"endpoint": "https://a.example",
				"token":    "t-1",
				"signals": map[string]any{
					"metrics": map[string]any{
						"bearer": "b-1",
					},
				},
			},
			managed: map[string]interface{}{
				"signals": map[string]any{
					"metrics": map[string]any{
						"interval": "60s",
					},
				},
			},
			want: "",
		},
		{
			name: "sealed reference outside a header mapping",
			local: StorageConfigParams{
				"endpoint": "https://a.example",
				"token":    "t-1",
				"signals": map[string]any{
					"metrics": map[string]any{
						"bearer": "b-1",
					},
				},
			},
			managed: map[string]interface{}{
				"signals": map[string]any{
					"metrics": map[string]any{
						"bearer": "${secret:fleet.bearer}",
					},
				},
			},
			want: "param_invalid:signals.metrics.bearer",
		},
		{
			name: "every secret sealed, endpoint changes",
			local: StorageConfigParams{
				"endpoint": "https://a.example",
				"token":    "t-1",
			},
			managed: map[string]interface{}{
				"endpoint": "https://b.example",
				"token":    "${secret:fleet.tok}",
			},
			want: "",
		},
		{
			name:    "literal secret refused",
			local:   StorageConfigParams{"endpoint": "https://a.example"},
			managed: map[string]interface{}{"token": "plain"},
			want:    "secret_not_sealed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := &StorageConfig{Name: "pushfix", Params: tt.local}
			managed := extension.ManagedOutput{
				Name:    "pushfix",
				Type:    "pushfix",
				Enabled: true,
				Params:  tt.managed,
			}

			if got := OutputAdoptionRefusal(local, managed, configPath); got != tt.want {
				t.Fatalf("OutputAdoptionRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}
