package strategyreg

import (
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestOutputAdoptionRefusalOTLPTenantAlias(t *testing.T) {
	tests := []struct {
		name         string
		managedValue any
		want         string
		wantPrefix   bool
	}{
		{name: "empty object", managedValue: map[string]any{}, want: ""},
		{name: "same tenant", managedValue: "team-a", want: ""},
		{
			name:         "different tenant with local secret",
			managedValue: "team-b",
			want:         "adopt_retarget_with_local_secret:",
			wantPrefix:   true,
		},
	}

	files := map[string]string{
		"strategies.d/20-otlp.yaml": "otlp:\n  endpoint: collector.example:4317\n  tenant: team-a\n  headers:\n    Authorization: ${secret:otlp.token}\n",
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			local := &configuration.StorageConfig{
				Name: "otlp",
				Params: configuration.StorageConfigParams{
					"endpoint": "collector.example:4317",
					"tenant":   "team-a",
					"headers": map[string]any{
						"Authorization": "resolved-value-0001",
					},
				},
			}
			managed := extension.ManagedOutput{
				Name:    "otlp",
				Type:    "otlp",
				Enabled: true,
				Params:  map[string]any{"org_id": tt.managedValue},
			}
			configPath := writeAdoptionConfig(t, files)

			got := configuration.OutputAdoptionRefusal(local, managed, configPath)
			if tt.wantPrefix {
				if !strings.HasPrefix(got, tt.want) {
					t.Errorf("OutputAdoptionRefusal() = %q, want prefix %q", got, tt.want)
				}
				return
			}
			if got != tt.want {
				t.Errorf("OutputAdoptionRefusal() = %q, want %q", got, tt.want)
			}
		})
	}
}
