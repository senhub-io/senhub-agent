package configuration

import (
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestObjectOfEmptyObjectsKeepsLocalName(t *testing.T) {
	registerAliasSpecs()
	for _, direction := range aliasDirections {
		t.Run(direction.name, func(t *testing.T) {
			localParams := aliasOutputParams(direction.local)
			cfg := LocalConfigurationData{Storage: []StorageConfig{{
				Name: "aliasout", Params: localParams,
			}}}
			target := overlayTarget{cfg: &cfg, configPath: aliasOutputConfigPath(t, direction.local)}
			managed := extension.ManagedOutput{
				Name: "aliasout", Type: "aliasout", Enabled: true,
				Params: map[string]any{direction.managed.endpoint: map[string]any{
					"x": map[string]any{},
				}},
			}
			if refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, target.configPath); refusal != "" {
				t.Fatalf("OutputAdoptionRefusal = %q, want empty", refusal)
			}
			if !target.AdoptOutput(managed) {
				t.Fatal("AdoptOutput failed")
			}
			if !reflect.DeepEqual(cfg.Storage[0].Params, localParams) {
				t.Fatalf("merged params = %#v, want %#v", cfg.Storage[0].Params, localParams)
			}
		})
	}
}

func TestEmptyObjectUnderTheOtherNameKeepsTheBlock(t *testing.T) {
	registerAliasBlockSpec()
	cfg, target := newAliasBlockTarget(t)
	managed := aliasBlockManaged(map[string]any{
		"upstream": map[string]any{"timeout": 60},
		"remote":   map[string]any{},
	})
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
}
