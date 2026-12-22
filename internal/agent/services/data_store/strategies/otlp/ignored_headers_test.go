package otlp

import (
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
)

func TestIgnoredHeadersNamesNonTextValues(t *testing.T) {
	tests := []struct {
		name   string
		params configuration.StorageConfigParams
		want   []string
	}{
		{
			name: "non-text header values",
			params: configuration.StorageConfigParams{
				"headers": map[string]any{
					"X-Tenant": 42,
					"X-Vendor": "a",
					"X-Flag":   true,
				},
				"signals": map[string]any{
					"logs": map[string]any{
						"headers": map[string]any{
							"X-Id": 7,
						},
					},
				},
			},
			want: []string{
				"headers.X-Flag",
				"headers.X-Tenant",
				"signals.logs.headers.X-Id",
			},
		},
		{
			name:   "no headers",
			params: configuration.StorageConfigParams{},
			want:   []string{},
		},
		{
			name: "headers are text",
			params: configuration.StorageConfigParams{
				"headers": "X-Tenant: a",
			},
			want: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ignoredHeaders(tt.params)
			if got == nil {
				got = []string{}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ignoredHeaders() = %q, want %q", got, tt.want)
			}
		})
	}
}
