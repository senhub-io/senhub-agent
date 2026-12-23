package configuration

import (
	"reflect"
	"sync"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestEmptyManagedObjectKeepsLocalName(t *testing.T) {
	registerAliasSpecs()
	tests := []struct {
		name   string
		params func(aliasNames) map[string]any
	}{
		{"endpoint", func(n aliasNames) map[string]any {
			return map[string]any{n.endpoint: map[string]any{}}
		}},
		{"listen", func(n aliasNames) map[string]any {
			return map[string]any{n.listen: map[string]any{}}
		}},
		{"spool", func(n aliasNames) map[string]any {
			return map[string]any{n.spool: map[string]any{}}
		}},
		{"nested_target", func(n aliasNames) map[string]any {
			return map[string]any{"signals": map[string]any{n.target: map[string]any{}}}
		}},
	}
	for _, direction := range aliasDirections {
		for _, test := range tests {
			t.Run(direction.name+"/"+test.name, func(t *testing.T) {
				cfg := LocalConfigurationData{Storage: []StorageConfig{{
					Name: "aliasout", Params: aliasOutputParams(direction.local),
				}}}
				target := overlayTarget{cfg: &cfg, configPath: aliasOutputConfigPath(t, direction.local)}
				managed := extension.ManagedOutput{
					Name: "aliasout", Type: "aliasout", Enabled: true, Params: test.params(direction.managed),
				}
				if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "" {
					t.Fatalf("OutputAdoptionRefusal = %q, want empty", refusal)
				}
				if !target.AdoptOutput(managed) {
					t.Fatal("AdoptOutput failed")
				}
				if want := aliasOutputParams(direction.local); !reflect.DeepEqual(cfg.Storage[0].Params, want) {
					t.Fatalf("merged params = %#v, want %#v", cfg.Storage[0].Params, want)
				}
			})
		}
	}
}

func TestRenameWithoutChangeIsAccepted(t *testing.T) {
	registerAliasSpecs()
	for _, direction := range aliasDirections {
		t.Run(direction.name, func(t *testing.T) {
			cfg := LocalConfigurationData{Storage: []StorageConfig{{
				Name: "aliasout", Params: aliasOutputParams(direction.local),
			}}}
			target := overlayTarget{cfg: &cfg, configPath: aliasOutputConfigPath(t, direction.local)}
			managed := extension.ManagedOutput{Name: "aliasout", Type: "aliasout", Enabled: true, Params: map[string]any{
				direction.managed.endpoint: "https://local.example",
				direction.managed.listen:   "127.0.0.1:1",
				direction.managed.spool:    "/tmp/local-spool",
				"signals": map[string]any{
					direction.managed.target: "https://signals.local",
				},
			}}
			if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "" {
				t.Fatalf("OutputAdoptionRefusal = %q, want empty", refusal)
			}
			if !target.AdoptOutput(managed) {
				t.Fatal("AdoptOutput failed")
			}

			want := aliasOutputParams(direction.local)
			rename := func(values map[string]any, oldName, newName string) {
				value, ok := values[oldName]
				if !ok {
					return
				}
				if oldName != newName {
					delete(values, oldName)
				}
				values[newName] = value
			}
			for _, names := range [][2]string{
				{direction.local.endpoint, direction.managed.endpoint},
				{direction.local.listen, direction.managed.listen},
				{direction.local.spool, direction.managed.spool},
			} {
				rename(want, names[0], names[1])
			}
			rename(want["signals"].(map[string]any), direction.local.target, direction.managed.target)
			if !reflect.DeepEqual(cfg.Storage[0].Params, want) {
				t.Fatalf("merged params = %#v, want %#v", cfg.Storage[0].Params, want)
			}
		})
	}
}

func TestRemovedLocalValueIsAChange(t *testing.T) {
	registerAliasSpecs()
	local := StorageConfigParams{
		"endpoint": "https://a.example",
		"url":      "https://b.example",
		"token":    "kept",
	}
	cfg := LocalConfigurationData{Storage: []StorageConfig{{Name: "aliasout", Params: local}}}
	path := writeOutputsTestConfig(t, map[string]string{"strategies.d/20-x.yaml": `aliasout:
  endpoint: https://a.example
  url: https://b.example
  token: kept
`})
	target := overlayTarget{cfg: &cfg, configPath: path}
	managed := extension.ManagedOutput{
		Name: "aliasout", Type: "aliasout", Enabled: true,
		Params: map[string]any{"url": "https://b.example"},
	}
	if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "adopt_retarget_with_local_secret:token" {
		t.Fatalf("OutputAdoptionRefusal = %q, want token refusal", refusal)
	}
}

var aliasBlockSpecOnce sync.Once

func registerAliasBlockSpec() {
	aliasBlockSpecOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type: "aliasblock", DisplayName: "Alias block output", Mode: outputspec.ModePush,
			Params: []spec.ParamSpec{{
				Key: "remote", Kind: spec.KindBlock, AlsoAccepts: []string{"upstream"},
				Fields: []spec.ParamSpec{
					{Key: "address", Kind: spec.KindString, Destination: true},
					{Key: "password", Kind: spec.KindString, Secret: true},
					{Key: "timeout", Kind: spec.KindInt, AdoptOverridable: true},
				},
			}},
		})
	})
}

func aliasBlockLocalParams() StorageConfigParams {
	return StorageConfigParams{"remote": map[string]any{
		"address": "https://local.example", "password": "kept", "timeout": 30,
	}}
}

func newAliasBlockTarget(t *testing.T) (*LocalConfigurationData, *overlayTarget) {
	t.Helper()
	cfg := &LocalConfigurationData{Storage: []StorageConfig{{
		Name: "aliasblock", Params: aliasBlockLocalParams(),
	}}}
	path := writeOutputsTestConfig(t, map[string]string{"strategies.d/20-x.yaml": `aliasblock:
  remote:
    address: https://local.example
    password: kept
    timeout: 30
`})
	return cfg, &overlayTarget{cfg: cfg, configPath: path}
}

func aliasBlockManaged(params map[string]any) extension.ManagedOutput {
	return extension.ManagedOutput{
		Name: "aliasblock", Type: "aliasblock", Enabled: true, Params: params,
	}
}

func TestRenamedBlockKeepsItsSecret(t *testing.T) {
	registerAliasBlockSpec()
	t.Run("destination_change_is_refused", func(t *testing.T) {
		_, target := newAliasBlockTarget(t)
		managed := aliasBlockManaged(map[string]any{"upstream": map[string]any{
			"address": "https://changed.example",
		}})
		if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "adopt_retarget_with_local_secret:remote.password" {
			t.Fatalf("OutputAdoptionRefusal = %q, want password refusal", refusal)
		}
	})
	t.Run("overridable_change_is_adopted", func(t *testing.T) {
		cfg, target := newAliasBlockTarget(t)
		managed := aliasBlockManaged(map[string]any{"upstream": map[string]any{"timeout": 60}})
		if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "" {
			t.Fatalf("OutputAdoptionRefusal = %q, want empty", refusal)
		}
		if !target.AdoptOutput(managed) {
			t.Fatal("AdoptOutput failed")
		}
		want := StorageConfigParams{"upstream": map[string]any{
			"address": "https://local.example", "password": "kept", "timeout": 60,
		}}
		if !reflect.DeepEqual(cfg.Storage[0].Params, want) {
			t.Fatalf("merged params = %#v, want %#v", cfg.Storage[0].Params, want)
		}
	})
	t.Run("scalar_is_invalid", func(t *testing.T) {
		_, target := newAliasBlockTarget(t)
		managed := aliasBlockManaged(map[string]any{"upstream": "text"})
		if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "param_invalid:upstream" {
			t.Fatalf("OutputAdoptionRefusal = %q, want invalid upstream", refusal)
		}
	})
}
