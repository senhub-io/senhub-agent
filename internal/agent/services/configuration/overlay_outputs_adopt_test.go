package configuration

import (
	"errors"
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestOverlayAdoptOutputMergesKeyByKey(t *testing.T) {
	registerTestOutputSpecs()
	configPath := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-pushfix.yaml": "pushfix:\n  endpoint: https://a.example\n  compression: gzip\n",
	})

	localParams := func() StorageConfigParams {
		return StorageConfigParams{
			"endpoint":    "https://a.example",
			"compression": "gzip",
			"signals":     map[string]any{"metrics": map[string]any{"enabled": true, "interval": "30s"}},
		}
	}
	newTarget := func() *overlayTarget {
		return &overlayTarget{
			cfg: &LocalConfigurationData{
				Storage: []StorageConfig{{Name: "pushfix", Params: localParams()}},
			},
			configPath: configPath,
		}
	}

	t.Run("merge and replace", func(t *testing.T) {
		target := newTarget()
		adopted := target.AdoptOutput(extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: true,
			Params: map[string]any{
				"compression": "none",
				"signals":     map[string]any{"metrics": map[string]any{"interval": "60s"}},
			},
		})
		if !adopted {
			t.Fatal("AdoptOutput() = false, want true")
		}

		want := StorageConfigParams{
			"endpoint":    "https://a.example",
			"compression": "none",
			"signals":     map[string]any{"metrics": map[string]any{"enabled": true, "interval": "60s"}},
		}
		if len(target.cfg.Storage) != 1 {
			t.Fatalf("len(Storage) = %d, want 1", len(target.cfg.Storage))
		}
		if got := target.cfg.Storage[0].Params; !reflect.DeepEqual(got, want) {
			t.Errorf("Params = %#v, want %#v", got, want)
		}
	})

	t.Run("empty params preserve local values", func(t *testing.T) {
		target := newTarget()
		want := localParams()
		adopted := target.AdoptOutput(extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: true,
			Params:  map[string]any{},
		})
		if !adopted {
			t.Fatal("AdoptOutput() = false, want true")
		}
		if got := target.cfg.Storage[0].Params; !reflect.DeepEqual(got, want) {
			t.Errorf("Params = %#v, want original %#v", got, want)
		}
	})
}

func TestOverlayAdoptOutputRefusals(t *testing.T) {
	registerTestOutputSpecs()
	configPath := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-pushfix.yaml": "pushfix:\n  endpoint: https://a.example\n  token: ${secret:otlp.token}\n",
	})

	storage := func() []StorageConfig {
		return []StorageConfig{{
			Name: "pushfix",
			Params: StorageConfigParams{
				"endpoint": "https://a.example",
				"token":    "resolved",
			},
		}}
	}
	newTarget := func() *overlayTarget {
		return &overlayTarget{
			cfg:        &LocalConfigurationData{Storage: storage()},
			configPath: configPath,
		}
	}

	refusals := []struct {
		name   string
		output extension.ManagedOutput
	}{
		{
			name:   "unknown name",
			output: extension.ManagedOutput{Name: "zabbix", Type: "zabbix"},
		},
		{
			name:   "type mismatch",
			output: extension.ManagedOutput{Name: "pushfix", Type: "pullfix"},
		},
		{
			name: "retarget with local secret left behind",
			output: extension.ManagedOutput{
				Name:    "pushfix",
				Type:    "pushfix",
				Enabled: true,
				Params:  map[string]any{"endpoint": "https://evil.example"},
			},
		},
	}

	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			target := newTarget()
			if target.AdoptOutput(tt.output) {
				t.Fatal("AdoptOutput() = true, want false")
			}
			if got, want := target.cfg.Storage, storage(); !reflect.DeepEqual(got, want) {
				t.Errorf("Storage = %#v, want unchanged %#v", got, want)
			}
			if len(target.cfg.DisabledOutputs) != 0 {
				t.Errorf("DisabledOutputs = %#v, want unchanged empty slice", target.cfg.DisabledOutputs)
			}
		})
	}

	t.Run("retarget carrying the secret", func(t *testing.T) {
		previousResolveSecret := resolveSecretFunc
		t.Cleanup(func() { resolveSecretFunc = previousResolveSecret })
		resolveSecretFunc = func(name, _ string, _ bool) (string, error) {
			if name == "fleet.tok" {
				return "fleet-tok", nil
			}
			return "", errors.New("unexpected secret: " + name)
		}

		target := newTarget()
		adopted := target.AdoptOutput(extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: true,
			Params: map[string]any{
				"endpoint": "https://b.example",
				"token":    "${secret:fleet.tok}",
			},
		})
		if !adopted {
			t.Fatal("AdoptOutput() = false, want true")
		}
		params := target.cfg.Storage[0].Params
		if got := params["token"]; got != "fleet-tok" {
			t.Errorf("Params[token] = %#v, want fleet-tok", got)
		}
		if got := params["endpoint"]; got != "https://b.example" {
			t.Errorf("Params[endpoint] = %#v, want https://b.example", got)
		}
	})

	t.Run("same endpoint value", func(t *testing.T) {
		target := newTarget()
		adopted := target.AdoptOutput(extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: true,
			Params:  map[string]any{"endpoint": "https://a.example"},
		})
		if !adopted {
			t.Fatal("AdoptOutput() = false, want true")
		}
		params := target.cfg.Storage[0].Params
		if got := params["endpoint"]; got != "https://a.example" {
			t.Errorf("Params[endpoint] = %#v, want https://a.example", got)
		}
		if got := params["token"]; got != "resolved" {
			t.Errorf("Params[token] = %#v, want resolved", got)
		}
	})
}

func TestOverlayAdoptOutputDisabled(t *testing.T) {
	registerTestOutputSpecs()
	configPath := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-outputs.yaml": "pullfix:\n  endpoint: https://h.example\npushfix:\n  endpoint: https://a.example\n",
	})

	original := []StorageConfig{
		{Name: "pullfix"},
		{
			Name: "pushfix",
			Params: StorageConfigParams{
				"endpoint": "https://a.example",
			},
		},
	}
	originalHeader := original
	originalNames := []string{originalHeader[0].Name, originalHeader[1].Name}

	target := &overlayTarget{
		cfg:        &LocalConfigurationData{Storage: original},
		configPath: configPath,
	}

	adopted := target.AdoptOutput(extension.ManagedOutput{
		Name:    "pushfix",
		Type:    "pushfix",
		Enabled: false,
	})
	if !adopted {
		t.Fatal("AdoptOutput() = false, want true")
	}

	if len(target.cfg.Storage) != 1 || target.cfg.Storage[0].Name != "pullfix" {
		t.Errorf("Storage = %#v, want only pullfix", target.cfg.Storage)
	}
	wantDisabled := []StorageConfig{{
		Name: "pushfix",
		Params: StorageConfigParams{
			"endpoint": "https://a.example",
		},
	}}
	if !reflect.DeepEqual(target.cfg.DisabledOutputs, wantDisabled) {
		t.Errorf("DisabledOutputs = %#v, want %#v", target.cfg.DisabledOutputs, wantDisabled)
	}

	afterNames := []string{originalHeader[0].Name, originalHeader[1].Name}
	if !reflect.DeepEqual(afterNames, originalNames) {
		t.Errorf("original slice names = %v, want unchanged %v", afterNames, originalNames)
	}

	target.rollback()
	if len(target.cfg.Storage) != 2 {
		t.Fatalf("len(Storage) after rollback = %d, want 2", len(target.cfg.Storage))
	}
	rollbackNames := []string{target.cfg.Storage[0].Name, target.cfg.Storage[1].Name}
	if !reflect.DeepEqual(rollbackNames, originalNames) {
		t.Errorf("Storage names after rollback = %v, want %v", rollbackNames, originalNames)
	}
	if len(target.cfg.DisabledOutputs) != 0 {
		t.Errorf("DisabledOutputs after rollback = %#v, want empty", target.cfg.DisabledOutputs)
	}
}
