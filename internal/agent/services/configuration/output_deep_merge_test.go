package configuration

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v2"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

var registerDeepfixHeadersOutputOnce sync.Once

var deepfixOutputParams = []spec.ParamSpec{
	{Key: "endpoint", Kind: spec.KindString, Destination: true},
	{Key: "compression", Kind: spec.KindString, AdoptOverridable: true},
	{Key: "token", Kind: spec.KindString, Secret: true, Destination: true},
	{
		Key: "tls", Kind: spec.KindBlock, Destination: true,
		Fields: []spec.ParamSpec{
			{Key: "enabled", Kind: spec.KindBool, Destination: true},
			{Key: "ca_file", Kind: spec.KindString, FileOnly: true},
		},
	},
	{Key: "targets", Kind: spec.KindStringList, Destination: true},
	deepfixHeadersOutputParam(),
	{
		Key: "signals", Kind: spec.KindBlock,
		Fields: []spec.ParamSpec{
			deepfixSignalOutputParam("metrics"),
			deepfixSignalOutputParam("logs"),
		},
	},
}

func registerDeepfixHeadersOutput() {
	registerDeepfixHeadersOutputOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type:        "deepfix",
			DisplayName: "Deep fix",
			Mode:        outputspec.ModePush,
			Summary:     "Deep merge fixture",
			DocsPath:    "docs/x.md",
			Params:      deepfixOutputParams,
		})
	})
}

func deepfixHeadersOutputParam() spec.ParamSpec {
	return spec.ParamSpec{
		Key:          "headers",
		Kind:         spec.KindMap,
		Secret:       true,
		Destination:  true,
		SecretValues: true,
		ReadableKeys: []string{"X-Scope-OrgID"},
	}
}

func deepfixSignalOutputParam(key string) spec.ParamSpec {
	return spec.ParamSpec{
		Key:  key,
		Kind: spec.KindBlock,
		Fields: []spec.ParamSpec{
			{Key: "interval", Kind: spec.KindString, AdoptOverridable: true},
			{Key: "endpoint", Kind: spec.KindString, Destination: true},
			deepfixHeadersOutputParam(),
		},
	}
}

func deepfixHeaderValue() string { return strings.Repeat("r", 24) }

func deepfixManagedOutput(params map[string]any) extension.ManagedOutput {
	return extension.ManagedOutput{Name: "deepfix", Type: "deepfix", Enabled: true, Params: params}
}

func deepfixConfigDocument(yamlText string) string {
	yamlText = strings.TrimSuffix(yamlText, "\n")
	if yamlText == "" {
		return "deepfix:\n"
	}
	return "deepfix:\n  " + strings.ReplaceAll(yamlText, "\n", "\n  ") + "\n"
}

func parseDeepfixParams(t *testing.T, yamlText string) map[string]any {
	t.Helper()
	var params map[string]any
	if err := yaml.Unmarshal([]byte(yamlText), &params); err != nil {
		t.Fatalf("parse local YAML: %v", err)
	}
	return params
}

func adopt(t *testing.T, yamlText string, params map[string]any) (map[string]any, string) {
	t.Helper()
	registerDeepfixHeadersOutput()
	stubOutputsHeadersResolver(t, func(name, def string, optional bool) (string, error) {
		return deepfixHeaderValue(), nil
	})

	configPath := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-deepfix.yaml": deepfixConfigDocument(yamlText),
	})
	localParams := parseDeepfixParams(t, yamlText)
	target := &overlayTarget{
		cfg: &LocalConfigurationData{Storage: []StorageConfig{{
			Name: "deepfix", Params: StorageConfigParams(localParams),
		}}},
		configPath: configPath,
	}
	managed := deepfixManagedOutput(params)

	refusal := OutputAdoptionRefusal(&target.cfg.Storage[0], managed, configPath)
	adoptedRefusal := AdoptedOutputRefusal(configPath, managed)
	if refusal != adoptedRefusal {
		t.Fatalf("refusals disagree: OutputAdoptionRefusal=%q AdoptedOutputRefusal=%q", refusal, adoptedRefusal)
	}
	if adopted := target.AdoptOutput(managed); adopted != (refusal == "") {
		t.Fatalf("AdoptOutput=%v with refusal %q", adopted, refusal)
	}
	return map[string]any(target.cfg.Storage[0].Params), refusal
}

func checkDeepfixFinal(t *testing.T, got map[string]any, want any) {
	t.Helper()
	gotNormalized := convertMapTypes(got)
	wantNormalized := convertMapTypes(want)
	if !reflect.DeepEqual(gotNormalized, wantNormalized) {
		t.Fatalf("final configuration mismatch:\n got: %#v\nwant: %#v", gotNormalized, wantNormalized)
	}
}

func requireDeepfixRefusal(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("refusal=%q, want %q", got, want)
	}
}

func TestDeepMergeOutputAdoption(t *testing.T) {
	t.Run("nested merge retains logs and token endpoint", func(t *testing.T) {
		token := strings.Repeat("t", 16)
		authorization := strings.Repeat("a", 16)
		localYAML := fmt.Sprintf(`endpoint: https://local.example
token: %s
signals:
  logs:
    endpoint: https://logs.example
    interval: 30s
    headers:
      Authorization: %s
`, token, authorization)
		got, refusal := adopt(t, localYAML, map[string]any{
			"signals": map[string]any{
				"metrics": map[string]any{"interval": "60s"},
			},
		})
		requireDeepfixRefusal(t, refusal, "")
		checkDeepfixFinal(t, got, map[string]any{
			"endpoint": "https://local.example",
			"token":    token,
			"signals": map[string]any{
				"logs": map[string]any{
					"endpoint": "https://logs.example",
					"interval": "30s",
					"headers":  map[string]any{"Authorization": authorization},
				},
				"metrics": map[string]any{"interval": "60s"},
			},
		})
	})

	t.Run("omitted endpoint stays local", func(t *testing.T) {
		localYAML := `signals:
  metrics:
    endpoint: https://metrics.example
    interval: 30s
`
		got, refusal := adopt(t, localYAML, map[string]any{
			"signals": map[string]any{
				"metrics": map[string]any{"interval": "60s"},
			},
		})
		requireDeepfixRefusal(t, refusal, "")
		checkDeepfixFinal(t, got, map[string]any{
			"signals": map[string]any{
				"metrics": map[string]any{
					"endpoint": "https://metrics.example",
					"interval": "60s",
				},
			},
		})
	})

	t.Run("tls", func(t *testing.T) {
		localYAML := `tls:
  enabled: false
  ca_file: /etc/ca.pem
`
		t.Run("enabled changes and ca file remains", func(t *testing.T) {
			got, refusal := adopt(t, localYAML, map[string]any{
				"tls": map[string]any{"enabled": true},
			})
			requireDeepfixRefusal(t, refusal, "")
			checkDeepfixFinal(t, got, map[string]any{
				"tls": map[string]any{"enabled": true, "ca_file": "/etc/ca.pem"},
			})
		})
		t.Run("file only change is refused", func(t *testing.T) {
			got, refusal := adopt(t, localYAML, map[string]any{
				"tls": map[string]any{"ca_file": "/other"},
			})
			if !strings.Contains(refusal, "param_file_only") {
				t.Fatalf("refusal=%q, want param_file_only", refusal)
			}
			checkDeepfixFinal(t, got, parseDeepfixParams(t, localYAML))
		})
		t.Run("unchanged false is accepted with retained token", func(t *testing.T) {
			token := strings.Repeat("t", 16)
			local := fmt.Sprintf("token: %s\ntls:\n  enabled: false\n", token)
			got, refusal := adopt(t, local, map[string]any{
				"tls": map[string]any{"enabled": false},
			})
			requireDeepfixRefusal(t, refusal, "")
			checkDeepfixFinal(t, got, parseDeepfixParams(t, local))
		})
		t.Run("true change is refused with retained token", func(t *testing.T) {
			token := strings.Repeat("t", 16)
			local := fmt.Sprintf("token: %s\ntls:\n  enabled: false\n", token)
			got, refusal := adopt(t, local, map[string]any{
				"tls": map[string]any{"enabled": true},
			})
			requireDeepfixRefusal(t, refusal, AdoptRefusedRetargetSecret+":token")
			checkDeepfixFinal(t, got, parseDeepfixParams(t, local))
		})
	})

	t.Run("retained nested secret refuses destination changes", func(t *testing.T) {
		authorization := strings.Repeat("a", 16)
		localYAML := fmt.Sprintf(`signals:
  logs:
    endpoint: https://logs.example
    headers:
      Authorization: %s
`, authorization)
		tests := []struct {
			name   string
			params map[string]any
		}{
			{
				name: "sibling signal endpoint",
				params: map[string]any{"signals": map[string]any{
					"metrics": map[string]any{"endpoint": "https://metrics.example"},
				}},
			},
			{
				name: "same signal endpoint",
				params: map[string]any{"signals": map[string]any{
					"logs": map[string]any{"endpoint": "https://new-logs.example"},
				}},
			},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, refusal := adopt(t, localYAML, test.params)
				requireDeepfixRefusal(t, refusal, AdoptRefusedRetargetSecret+":signals.logs.headers.Authorization")
				checkDeepfixFinal(t, got, parseDeepfixParams(t, localYAML))
			})
		}
	})

	t.Run("lists are replaced whole", func(t *testing.T) {
		got, refusal := adopt(t, "targets: [a, b]\n", map[string]any{
			"targets": []any{"c"},
		})
		requireDeepfixRefusal(t, refusal, "")
		checkDeepfixFinal(t, got, map[string]any{"targets": []any{"c"}})
	})

	t.Run("empty objects change nothing", func(t *testing.T) {
		tests := []struct {
			name   string
			local  string
			params map[string]any
		}{
			{
				name:  "signals",
				local: "endpoint: https://local.example\nsignals:\n  logs:\n    interval: 30s\n",
				params: map[string]any{
					"signals": map[string]any{},
				},
			},
			{
				name:  "signal",
				local: "signals:\n  logs:\n    endpoint: https://logs.example\n    interval: 30s\n",
				params: map[string]any{
					"signals": map[string]any{"logs": map[string]any{}},
				},
			},
			{
				name:  "headers",
				local: fmt.Sprintf("headers:\n  Authorization: %s\n", strings.Repeat("a", 16)),
				params: map[string]any{
					"headers": map[string]any{},
				},
			},
			{
				name:  "tls",
				local: "tls:\n  enabled: true\n  ca_file: /etc/ca.pem\n",
				params: map[string]any{
					"tls": map[string]any{},
				},
			},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, refusal := adopt(t, test.local, test.params)
				requireDeepfixRefusal(t, refusal, "")
				checkDeepfixFinal(t, got, parseDeepfixParams(t, test.local))
			})
		}
	})

	t.Run("null is invalid", func(t *testing.T) {
		signalLocal := "signals:\n  logs:\n    endpoint: https://logs.example\n"
		tests := []struct {
			name    string
			local   string
			params  map[string]any
			refusal string
		}{
			{
				name: "endpoint", local: "endpoint: https://local.example\n",
				params: map[string]any{"endpoint": nil}, refusal: "param_invalid:endpoint",
			},
			{
				name: "signal", local: signalLocal,
				params:  map[string]any{"signals": map[string]any{"logs": nil}},
				refusal: "param_invalid:signals.logs",
			},
			{
				name: "nested endpoint", local: signalLocal,
				params: map[string]any{"signals": map[string]any{
					"logs": map[string]any{"endpoint": nil},
				}},
				refusal: "param_invalid:signals.logs.endpoint",
			},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, refusal := adopt(t, test.local, test.params)
				requireDeepfixRefusal(t, refusal, test.refusal)
				checkDeepfixFinal(t, got, parseDeepfixParams(t, test.local))
			})
		}
	})

	t.Run("header names", func(t *testing.T) {
		t.Run("sealed lowercase value replaces uppercase local value", func(t *testing.T) {
			localYAML := fmt.Sprintf("headers:\n  Authorization: %s\n", strings.Repeat("a", 16))
			got, refusal := adopt(t, localYAML, map[string]any{
				"headers": map[string]any{"authorization": mergeRef("authorization")},
			})
			requireDeepfixRefusal(t, refusal, "")
			checkDeepfixFinal(t, got, map[string]any{
				"headers": map[string]any{"authorization": deepfixHeaderValue()},
			})
		})

		t.Run("retained vendor secret refuses endpoint change", func(t *testing.T) {
			localYAML := fmt.Sprintf(`endpoint: https://local.example
headers:
  Authorization: %s
  X-Vendor: %s
`, strings.Repeat("a", 16), strings.Repeat("v", 16))
			got, refusal := adopt(t, localYAML, map[string]any{
				"endpoint": "https://new.example",
				"headers": map[string]any{
					"Authorization": mergeRef("upper"),
				},
			})
			requireDeepfixRefusal(t, refusal, AdoptRefusedRetargetSecret+":headers.X-Vendor")
			checkDeepfixFinal(t, got, parseDeepfixParams(t, localYAML))
		})

		t.Run("both spellings are invalid", func(t *testing.T) {
			localYAML := fmt.Sprintf("headers:\n  Authorization: %s\n", strings.Repeat("a", 16))
			got, refusal := adopt(t, localYAML, map[string]any{
				"headers": map[string]any{
					"Authorization": mergeRef("upper"),
					"authorization": mergeRef("authorization"),
				},
			})
			requireDeepfixRefusal(t, refusal, "param_invalid:headers")
			checkDeepfixFinal(t, got, parseDeepfixParams(t, localYAML))
		})
	})

	t.Run("case matters outside header maps", func(t *testing.T) {
		const localEndpoint = "https://local.example"
		merged, _ := mergeOutputParams(
			deepfixOutputParams,
			map[string]any{"endpoint": localEndpoint},
			map[string]any{"Endpoint": "https://managed.example"},
		)
		if got := merged["endpoint"]; got != localEndpoint {
			t.Fatalf("endpoint=%#v, want %q", got, localEndpoint)
		}
	})

	t.Run("resolved environment token still refuses retargeting", func(t *testing.T) {
		registerDeepfixHeadersOutput()
		configPath := writeOutputsTestConfig(t, map[string]string{
			"strategies.d/20-deepfix.yaml": deepfixConfigDocument(
				"endpoint: https://local.example\ntoken: ${env:DEEPFIX_TOKEN}\n",
			),
		})
		local := &StorageConfig{
			Name: "deepfix",
			Params: StorageConfigParams{
				"endpoint": "https://local.example",
				"token":    strings.Repeat("t", 16),
			},
		}
		managed := deepfixManagedOutput(map[string]any{"endpoint": "https://new.example"})
		refusal := OutputAdoptionRefusal(local, managed, configPath)
		requireDeepfixRefusal(t, refusal, AdoptRefusedRetargetSecret+":token")
	})
}

func TestEmptyObjectNeverReplacesALocalValue(t *testing.T) {
	local := map[string]any{
		"a": "text",
		"b": []any{"x"},
		"c": nil,
		"d": map[string]any{"e": 1},
	}

	for _, key := range []string{"a", "b", "c", "d", "f"} {
		t.Run(key, func(t *testing.T) {
			managed := map[string]any{key: map[string]any{}}
			merged, invalid := mergeOutputParams(nil, local, managed)
			if !reflect.DeepEqual(merged, local) {
				t.Fatalf("merged = %#v, want %#v", merged, local)
			}
			if invalid != "" {
				t.Fatalf("invalid = %q, want empty", invalid)
			}
		})
	}
}

func TestScalarOverALocalObjectIsRefused(t *testing.T) {
	local := map[string]any{"tls": map[string]any{"enabled": true}}
	for _, managed := range []map[string]any{{"tls": "on"}, {"tls": []any{"on"}}} {
		merged, invalid := mergeOutputParams(deepfixOutputParams, local, managed)
		if !reflect.DeepEqual(merged, local) || invalid != "tls" {
			t.Fatalf("mergeOutputParams() = %#v, %q; want local, tls", merged, invalid)
		}
	}
}

func TestSecretObjectCountsEveryValueBelowIt(t *testing.T) {
	params := []spec.ParamSpec{{Key: "login", Kind: spec.KindBlock, Secret: true, Fields: []spec.ParamSpec{
		{Key: "user", Kind: spec.KindString}, {Key: "region", Kind: spec.KindString},
	}}}
	got := map[string]bool{}
	for _, path := range outputSecretLeaves(params, map[string]any{"login": map[string]any{"user": "u", "region": "r"}}) {
		got[strings.Join(path, ".")] = true
	}
	want := map[string]bool{"login": true, "login.region": true, "login.user": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("outputSecretLeaves() = %v; want %v", got, want)
	}
}

func TestAdoptionWithoutAReadableFileKeepsEverySecret(t *testing.T) {
	registerDeepfixHeadersOutput()
	config := &StorageConfig{Name: "deepfix", Params: StorageConfigParams{"endpoint": "a"}}
	if got := OutputAdoptionRefusal(config, deepfixManagedOutput(map[string]any{"endpoint": "b"}), ""); got != AdoptRefusedRetargetSecret+":deepfix" {
		t.Fatalf("OutputAdoptionRefusal() = %q", got)
	}
	if got := OutputAdoptionRefusal(config, deepfixManagedOutput(map[string]any{"compression": "gzip"}), ""); got != "" {
		t.Fatalf("OutputAdoptionRefusal() = %q; want empty", got)
	}
}
