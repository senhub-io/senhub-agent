package configuration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func writeOutputsTestConfig(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	agentPath := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(agentPath, []byte("config_version: 3\nagent:\n  name: t\n"), 0o600); err != nil {
		t.Fatalf("write agent.yaml: %v", err)
	}

	for _, name := range []string{"probes.d", "strategies.d"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o750); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	for name, contents := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	return agentPath
}

func TestOverlayOutputsReportMaskedParams(t *testing.T) {
	registerTestOutputSpecs()
	configPath := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/00-pullfix.yaml": "pullfix:\n  port: 8080\n",
		"strategies.d/20-pushfix.yaml": "pushfix:\n  endpoint: https://collector.example:4318\n  headers:\n    Authorization: Bearer abc123\n  token: s3cret\n",
	})

	target := overlayTarget{
		cfg: &LocalConfigurationData{
			Storage: []StorageConfig{
				{Name: "pullfix", Params: StorageConfigParams{"port": 8080}},
				{Name: "pushfix", Params: StorageConfigParams{"endpoint": "https://collector.example:4318"}},
			},
		},
		configPath: configPath,
	}

	outputs := target.Outputs()
	if len(outputs) != 2 {
		t.Fatalf("Outputs() returned %d entries, want 2", len(outputs))
	}

	var httpOutput, otlpOutput *extension.OverlayOutput
	for i := range outputs {
		switch outputs[i].Name {
		case "pullfix":
			httpOutput = &outputs[i]
		case "pushfix":
			otlpOutput = &outputs[i]
		}
	}
	if httpOutput == nil {
		t.Fatal("pullfix output is missing")
	}
	if otlpOutput == nil {
		t.Fatal("pushfix output is missing")
	}

	if otlpOutput.File != "strategies.d/20-pushfix.yaml" {
		t.Errorf("pushfix File = %q, want %q", otlpOutput.File, "strategies.d/20-pushfix.yaml")
	}
	if otlpOutput.Type != "pushfix" {
		t.Errorf("pushfix Type = %q, want %q", otlpOutput.Type, "pushfix")
	}
	if got := otlpOutput.Params["token"]; got != "***" {
		t.Errorf("pushfix token = %#v, want %q", got, "***")
	}
	if !containsOutputString(otlpOutput.TargetParams, "endpoint") {
		t.Errorf("pushfix TargetParams = %v, want endpoint", otlpOutput.TargetParams)
	}
	if !containsOutputString(otlpOutput.SecretParams, "token") {
		t.Errorf("pushfix SecretParams = %v, want token", otlpOutput.SecretParams)
	}

	reported := fmt.Sprint(otlpOutput.Params)
	for _, secret := range []string{"s3cret", "abc123"} {
		if strings.Contains(reported, secret) {
			t.Errorf("reported pushfix params contain secret %q: %s", secret, reported)
		}
	}

	if want := []string{"port"}; !reflect.DeepEqual(httpOutput.TargetParams, want) {
		t.Errorf("pullfix TargetParams = %v, want %v", httpOutput.TargetParams, want)
	}
}

func TestOverlayAddOutput(t *testing.T) {
	registerTestOutputSpecs()
	originalResolveSecret := resolveSecretFunc
	resolveSecretFunc = func(name, def string, optional bool) (string, error) {
		return "", errors.New("secret resolution disabled")
	}
	t.Cleanup(func() {
		resolveSecretFunc = originalResolveSecret
	})

	tests := []struct {
		name         string
		output       extension.ManagedOutput
		wantOK       bool
		wantStorage  int
		wantDisabled int
		wantName     string
		wantLabel    string
	}{
		{
			name: "enabled output",
			output: extension.ManagedOutput{
				Name:    "pushfix",
				Type:    "pushfix",
				Enabled: true,
				Params:  map[string]any{"endpoint": "https://a.example"},
			},
			wantOK:      true,
			wantStorage: 2,
			wantName:    "pushfix",
		},
		{
			name: "labeled output",
			output: extension.ManagedOutput{
				Name:    "central",
				Type:    "pushfix",
				Enabled: true,
			},
			wantOK:      true,
			wantStorage: 2,
			wantName:    "pushfix",
			wantLabel:   "central",
		},
		{
			name: "type already configured",
			output: extension.ManagedOutput{
				Name:    "http2",
				Type:    "pullfix",
				Enabled: true,
			},
			wantStorage: 1,
		},
		{
			name: "empty name",
			output: extension.ManagedOutput{
				Type: "pushfix",
			},
			wantStorage: 1,
		},
		{
			name: "disabled output",
			output: extension.ManagedOutput{
				Name:    "pushfix",
				Type:    "pushfix",
				Enabled: false,
			},
			wantOK:       true,
			wantStorage:  1,
			wantDisabled: 1,
			wantName:     "pushfix",
		},
		{
			name: "environment reference is not resolvable",
			output: extension.ManagedOutput{
				Name:    "pushfix",
				Type:    "pushfix",
				Enabled: true,
				Params:  map[string]any{"token": "${env:X}"}, // #nosec G101 - a reference, not a credential
			},
			wantStorage: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := overlayTarget{
				cfg: &LocalConfigurationData{
					Storage: []StorageConfig{{Name: "pullfix"}},
				},
			}
			initialStorage := append([]StorageConfig(nil), target.cfg.Storage...)
			initialDisabled := append([]StorageConfig(nil), target.cfg.DisabledOutputs...)

			if got := target.AddOutput(tt.output); got != tt.wantOK {
				t.Fatalf("AddOutput() = %v, want %v", got, tt.wantOK)
			}
			if got := len(target.cfg.Storage); got != tt.wantStorage {
				t.Errorf("Storage length = %d, want %d", got, tt.wantStorage)
			}
			if got := len(target.cfg.DisabledOutputs); got != tt.wantDisabled {
				t.Errorf("DisabledOutputs length = %d, want %d", got, tt.wantDisabled)
			}

			if !tt.wantOK {
				if !reflect.DeepEqual(target.cfg.Storage, initialStorage) {
					t.Errorf("Storage changed after rejected add: %#v", target.cfg.Storage)
				}
				if !reflect.DeepEqual(target.cfg.DisabledOutputs, initialDisabled) {
					t.Errorf("DisabledOutputs changed after rejected add: %#v", target.cfg.DisabledOutputs)
				}
				return
			}

			if tt.wantDisabled > 0 {
				added := target.cfg.DisabledOutputs[len(target.cfg.DisabledOutputs)-1]
				if added.Name != tt.wantName {
					t.Errorf("disabled output Name = %q, want %q", added.Name, tt.wantName)
				}
				if added.Label != tt.wantLabel {
					t.Errorf("disabled output Label = %q, want %q", added.Label, tt.wantLabel)
				}
			} else if tt.wantStorage > len(initialStorage) {
				added := target.cfg.Storage[len(target.cfg.Storage)-1]
				if added.Name != tt.wantName {
					t.Errorf("added output Name = %q, want %q", added.Name, tt.wantName)
				}
				if added.Label != tt.wantLabel {
					t.Errorf("added output Label = %q, want %q", added.Label, tt.wantLabel)
				}
			}

			target.rollback()
			if got := len(target.cfg.Storage); got != len(initialStorage) {
				t.Errorf("Storage length after rollback = %d, want %d", got, len(initialStorage))
			}
			if got := len(target.cfg.DisabledOutputs); got != len(initialDisabled) {
				t.Errorf("DisabledOutputs length after rollback = %d, want %d", got, len(initialDisabled))
			}
		})
	}
}

func containsOutputString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
