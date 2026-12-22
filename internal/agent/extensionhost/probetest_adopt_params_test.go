package extensionhost

import (
	"context"
	"reflect"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestProbeTestAdoptNestedParams(t *testing.T) {
	const suppliedValue = "supplied-value"
	const nestedType = "probetest_nested_x"

	registerProbeTestNestedFake()

	prepare := func(t *testing.T) (*fakeConfig, map[string]interface{}) {
		t.Helper()
		resetProbeTestFake()
		cfg, params := newProbeTestAdoptConfig(t)
		cfg.data.Probes[0].Type = nestedType
		params["select"] = map[string]interface{}{
			"include":  []interface{}{"a"},
			"key_file": "/etc/x",
		}
		setProbeTestAuthorizer(t, true)
		return cfg, params
	}

	request := func(selectParams map[string]interface{}) extension.ProbeTest {
		return extension.ProbeTest{
			Name: "nested",
			Type: nestedType,
			Params: map[string]interface{}{
				"password": suppliedValue,
				"select":   selectParams,
			},
			Adopts:   "local1",
			Secrets:  []string{suppliedValue},
			Deadline: time.Second,
		}
	}

	t.Run("accepted", func(t *testing.T) {
		cfg, params := prepare(t)
		result := newProbeTestHost(cfg).TestProbe(context.Background(), request(map[string]interface{}{
			"include":  []interface{}{"b"},
			"key_file": "/etc/x",
		}))
		if result.Status != probes.RunOnceOK {
			t.Fatalf("TestProbe() status = %v, reason = %q, error = %q", result.Status, result.Reason, result.Error)
		}
		wantStored := map[string]interface{}{
			"include":  []interface{}{"a"},
			"key_file": "/etc/x",
		}
		if !reflect.DeepEqual(params["select"], wantStored) {
			t.Fatalf("stored select = %#v, want %#v", params["select"], wantStored)
		}
	})

	tests := []struct {
		name         string
		selectParams map[string]interface{}
	}{
		{
			name: "key_file not overridable",
			selectParams: map[string]interface{}{
				"include":  []interface{}{"b"},
				"key_file": "/etc/y",
			},
		},
		{
			name: "unknown field",
			selectParams: map[string]interface{}{
				"include": []interface{}{"b"},
				"other":   1,
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := prepare(t)
			result := newProbeTestHost(cfg).TestProbe(context.Background(), request(tc.selectParams))
			requireProbeTestRefusal(t, result, probeTestParamNotOverridable)
			requireProbeTestNotRun(t)
		})
	}
}
