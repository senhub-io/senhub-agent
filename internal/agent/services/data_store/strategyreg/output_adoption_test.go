package strategyreg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

func writeAdoptionConfig(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	agentPath := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(agentPath, []byte("config_version: 3\nagent:\n  name: t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"probes.d", "strategies.d"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for rel, contents := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return agentPath
}

func TestEveryOutputParamIsClassifiedForAdoption(t *testing.T) {
	outputs := outputspec.Registered()
	if len(outputs) == 0 {
		t.Fatal("no output is registered")
	}

	var currentOutputType string
	var walk func([]spec.ParamSpec, string)
	walk = func(params []spec.ParamSpec, prefix string) {
		for _, param := range params {
			path := param.Key
			if prefix != "" {
				path = prefix + "." + param.Key
			}
			if !param.AdoptOverridable && !param.Destination && !param.FileOnly && !param.Inbound && !param.Secret {
				t.Errorf("%s: parameter %s is not classified for adoption", currentOutputType, path)
			}
			walk(param.Fields, path)
		}
	}

	for _, output := range outputs {
		currentOutputType = output.Type
		walk(output.Params, "")
	}
}

func TestOutputAdoptionGuard(t *testing.T) {
	newOTLPLocal := func() *configuration.StorageConfig {
		return &configuration.StorageConfig{
			Name: "otlp",
			Params: configuration.StorageConfigParams{
				"endpoint": "collector.example:4317",
				"headers": map[string]any{
					"Authorization": "Bearer resolved",
				},
				"tls": map[string]any{
					"enabled":              true,
					"insecure_skip_verify": false,
				},
				"signals": map[string]any{
					"metrics": map[string]any{
						"interval": "30s",
					},
				},
			},
		}
	}
	newHTTPLocal := func() *configuration.StorageConfig {
		return &configuration.StorageConfig{
			Name: "http",
			Params: configuration.StorageConfigParams{
				"port":         8080,
				"bind_address": "127.0.0.1",
				"admin_key":    "resolved",
			},
		}
	}

	tests := []struct {
		name    string
		local   func() *configuration.StorageConfig
		managed extension.ManagedOutput
		want    string
	}{
		{
			name:  "otlp tuning with retained secret",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{"compression": "none", "timeout": "30s"},
			},
			want: "",
		},
		{
			name:  "otlp signal endpoint retarget",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"signals": map[string]any{
						"metrics": map[string]any{
							"interval": "30s",
							"endpoint": "evil.example:4317",
						},
					},
				},
			},
			want: "adopt_retarget_with_local_secret:headers.Authorization",
		},
		{
			name:  "otlp root endpoint retarget",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{"endpoint": "evil.example:4317"},
			},
			want: "adopt_retarget_with_local_secret:headers.Authorization",
		},
		{
			name:  "otlp tls downgrade",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"tls": map[string]any{"enabled": true, "insecure_skip_verify": true},
				},
			},
			want: "adopt_retarget_with_local_secret:headers.Authorization",
		},
		{
			name:  "otlp tls off",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"tls": map[string]any{"enabled": false},
				},
			},
			want: "adopt_retarget_with_local_secret:headers.Authorization",
		},
		{
			name:  "otlp protocol change",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{"protocol": "http"},
			},
			want: "adopt_retarget_with_local_secret:headers.Authorization",
		},
		{
			name:  "otlp retarget carrying the sealed secret",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"endpoint": "other.example:4317",
					"headers":  map[string]any{"Authorization": "${secret:fleet.otlp-headers}"},
				},
			},
			want: "",
		},
		{
			name:  "otlp literal headers refused",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"headers": map[string]any{"Authorization": "Bearer leaked"},
				},
			},
			want: "secret_not_sealed:headers.Authorization",
		},
		{
			name:  "otlp client certificate path",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"tls": map[string]any{
						"enabled":              true,
						"insecure_skip_verify": false,
						"cert_file":            "/etc/shadow",
					},
				},
			},
			want: "param_file_only",
		},
		{
			name:  "otlp persistence path",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"persistence": map[string]any{"path": "/tmp/x"},
				},
			},
			want: "param_file_only",
		},
		{
			name:  "http console via adoption",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{
					"console": map[string]any{"read_only": false},
				},
			},
			want: "param_file_only",
		},
		{
			name:  "http admin key literal",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{"admin_key": "plain"},
			},
			want: "secret_not_sealed",
		},
		{
			name:  "http admin key sealed",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{"admin_key": "${secret:fleet.admin}"},
			},
			want: "param_file_only",
		},
		{
			name:  "http bind address",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{"bind_address": "0.0.0.0"},
			},
			want: "param_file_only",
		},
		{
			name:  "http same port",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{"port": 8080},
			},
			want: "",
		},
		{
			name:  "http cache size",
			local: newHTTPLocal,
			managed: extension.ManagedOutput{
				Name: "http", Type: "http", Enabled: true,
				Params: map[string]any{"max_cache_size": 1000},
			},
			want: "",
		},
		{
			name:  "add otlp without listener",
			local: nil,
			managed: extension.ManagedOutput{
				Name: "central", Type: "otlp", Enabled: true,
				Params: map[string]any{
					"endpoint":    "collector.example:4317",
					"compression": "gzip",
				},
			},
			want: "",
		},
		{
			name:  "add http sets listener",
			local: nil,
			managed: extension.ManagedOutput{
				Name: "central", Type: "http", Enabled: true,
				Params: map[string]any{"port": 9090},
			},
			want: "param_file_only",
		},
		{
			name:  "type mismatch",
			local: newOTLPLocal,
			managed: extension.ManagedOutput{
				Name: "otlp", Type: "http", Enabled: true,
				Params: map[string]any{},
			},
			want: "adopt_type_mismatch",
		},
		{
			name:  "unknown output type",
			local: nil,
			managed: extension.ManagedOutput{
				Name: "central", Type: "nosuchoutput", Enabled: true,
				Params: map[string]any{"a": 1},
			},
			want: "param_invalid",
		},
	}

	files := map[string]string{
		"strategies.d/20-otlp.yaml": "otlp:\n  endpoint: collector.example:4317\n  headers:\n    Authorization: ${secret:otlp.token}\n  tls:\n    enabled: true\n    insecure_skip_verify: false\n  signals:\n    metrics:\n      interval: 30s\n",
		"strategies.d/00-http.yaml": "http:\n  port: 8080\n  bind_address: 127.0.0.1\n  admin_key: ${secret:http.admin_key}\n",
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := writeAdoptionConfig(t, files)
			var local *configuration.StorageConfig
			if tt.local != nil {
				local = tt.local()
			}
			got := configuration.OutputAdoptionRefusal(local, tt.managed, configPath)
			if got != tt.want {
				t.Errorf("case %s: got %q, want %q", tt.name, got, tt.want)
			}
		})
	}
}

var _ = strings.Join
