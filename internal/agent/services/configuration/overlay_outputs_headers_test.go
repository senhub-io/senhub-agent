package configuration

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

const (
	localAuth              = "local-auth-fixture"
	mergefixStrategiesFile = "strategies.d/20-mergefix.yaml"
)

func mergeRef(name string) string {
	return "${secret:fleet." + name + "}"
}

var registerMergefixHeadersOutputOnce sync.Once

func mergefixHeadersOutputParam() spec.ParamSpec {
	return spec.ParamSpec{
		Key:          "headers",
		Kind:         spec.KindMap,
		Secret:       true,
		SecretValues: true,
		Destination:  true,
		ReadableKeys: []string{"X-Scope-OrgID"},
	}
}

func mergefixSignalOutputParam(key string) spec.ParamSpec {
	return spec.ParamSpec{
		Key:              key,
		Kind:             spec.KindBlock,
		AdoptOverridable: true,
		Fields: []spec.ParamSpec{
			{
				Key:              "interval",
				Kind:             spec.KindString,
				AdoptOverridable: true,
			},
			{
				Key:         "endpoint",
				Kind:        spec.KindString,
				Destination: true,
			},
			mergefixHeadersOutputParam(),
		},
	}
}

func registerMergefixHeadersOutput() {
	registerMergefixHeadersOutputOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type:        "mergefix",
			DisplayName: "Merge",
			Mode:        outputspec.ModePush,
			Summary:     "Merge fixture",
			DocsPath:    "docs/x.md",
			Params: []spec.ParamSpec{
				{
					Key:         "endpoint",
					Kind:        spec.KindString,
					Destination: true,
				},
				{
					Key:              "compression",
					Kind:             spec.KindString,
					AdoptOverridable: true,
				},
				mergefixHeadersOutputParam(),
				{
					Key:              "resource",
					Kind:             spec.KindMap,
					AdoptOverridable: true,
				},
				{
					Key:              "signals",
					Kind:             spec.KindBlock,
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						mergefixSignalOutputParam("metrics"),
						mergefixSignalOutputParam("logs"),
					},
				},
			},
		})
	})
}

func cloneOutputsHeadersMap(input map[string]any) map[string]any {
	output := make(map[string]any, len(input))
	for key, value := range input {
		switch typed := value.(type) {
		case map[string]any:
			output[key] = cloneOutputsHeadersMap(typed)
		case []any:
			items := make([]any, len(typed))
			for i, item := range typed {
				if object, ok := item.(map[string]any); ok {
					items[i] = cloneOutputsHeadersMap(object)
				} else {
					items[i] = item
				}
			}
			output[key] = items
		default:
			output[key] = value
		}
	}
	return output
}

func cloneOutputsHeadersStorageParams(input StorageConfigParams) StorageConfigParams {
	return StorageConfigParams(cloneOutputsHeadersMap(map[string]any(input)))
}

func outputsHeadersValue(t *testing.T, params map[string]any, path ...string) any {
	t.Helper()
	var current any = params
	for _, field := range path {
		object, ok := current.(map[string]any)
		if !ok {
			t.Fatalf("field %s is not a map", field)
		}
		current, ok = object[field]
		if !ok {
			t.Fatalf("field %s is missing", field)
		}
	}
	return current
}

func outputsHeadersObject(t *testing.T, params map[string]any, path ...string) map[string]any {
	t.Helper()
	value := outputsHeadersValue(t, params, path...)
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("field %s is not a map", path[len(path)-1])
	}
	return object
}

func mergefixHeadersLocalParams() StorageConfigParams {
	return StorageConfigParams{
		"endpoint": "a",
		"headers": map[string]any{
			"Authorization": localAuth,
			"X-Scope-OrgID": "tenant-a",
		},
	}
}

func writeMergefixHeadersLocalConfig(t *testing.T) string {
	t.Helper()
	return writeOutputsTestConfig(t, map[string]string{
		mergefixStrategiesFile: "mergefix:\n" +
			"  endpoint: a\n" +
			"  headers:\n" +
			"    Authorization: " + localAuth + "\n" +
			"    X-Scope-OrgID: tenant-a\n",
	})
}

func managedMergefixHeadersOutput(params map[string]any) extension.ManagedOutput {
	return extension.ManagedOutput{
		Name:    "mergefix",
		Type:    "mergefix",
		Enabled: true,
		Params:  cloneOutputsHeadersMap(params),
	}
}

func stubOutputsHeadersResolver(t *testing.T, resolver func(name, def string, optional bool) (string, error)) {
	t.Helper()
	previous := resolveSecretFunc
	resolveSecretFunc = resolver
	t.Cleanup(func() {
		resolveSecretFunc = previous
	})
}

func TestOverlayOutputsHeadersAdoptionPreservesLocalInputs(t *testing.T) {
	registerMergefixHeadersOutput()

	localParams := StorageConfigParams{
		"signals": map[string]any{
			"metrics": map[string]any{
				"interval": "30s",
			},
			"logs": map[string]any{
				"interval": "5s",
				"headers": map[string]any{
					"Authorization": localAuth,
					"X-Scope-OrgID": "tenant-a",
				},
			},
		},
	}
	localSnapshot := cloneOutputsHeadersStorageParams(localParams)
	localSignalsInput := localParams["signals"]

	revisionParams := map[string]any{
		"signals": map[string]any{
			"metrics": map[string]any{
				"interval": "60s",
			},
		},
	}
	revisionSnapshot := cloneOutputsHeadersMap(revisionParams)

	path := writeOutputsTestConfig(t, map[string]string{
		mergefixStrategiesFile: "mergefix:\n" +
			"  signals:\n" +
			"    metrics:\n" +
			"      interval: 30s\n" +
			"    logs:\n" +
			"      interval: 5s\n" +
			"      headers:\n" +
			"        Authorization: " + localAuth + "\n" +
			"        X-Scope-OrgID: tenant-a\n",
	})
	target := &overlayTarget{
		cfg: &LocalConfigurationData{
			Storage: []StorageConfig{{Name: "mergefix", Params: localParams}},
		},
		configPath: path,
	}

	output := extension.ManagedOutput{
		Name: "mergefix", Type: "mergefix", Enabled: true, Params: revisionParams,
	}
	if !target.AdoptOutput(output) {
		t.Fatal("adoption was refused")
	}
	if len(target.cfg.Storage) != 1 {
		t.Fatalf("got %d storage entries", len(target.cfg.Storage))
	}

	result := map[string]any(target.cfg.Storage[0].Params)
	if got := outputsHeadersValue(t, result, "signals", "metrics", "interval"); got != "60s" {
		t.Error("signals.metrics.interval was not adopted")
	}
	logs := outputsHeadersObject(t, result, "signals", "logs")
	if got := logs["interval"]; got != "5s" {
		t.Error("signals.logs.interval was not preserved")
	}
	headers := outputsHeadersObject(t, result, "signals", "logs", "headers")
	if got := headers["Authorization"]; got != localAuth {
		t.Error("signals.logs.headers.Authorization was not preserved")
	}
	if got := headers["X-Scope-OrgID"]; got != "tenant-a" {
		t.Error("signals.logs.headers.X-Scope-OrgID was not preserved")
	}

	if !reflect.DeepEqual(localSignalsInput, localSnapshot["signals"]) {
		t.Error("adoption modified the local signals input map")
	}
	if !reflect.DeepEqual(revisionParams, revisionSnapshot) {
		t.Error("adoption modified the revision input map")
	}
}

func TestOverlayOutputsHeadersRefusals(t *testing.T) {
	registerMergefixHeadersOutput()

	retargetRefusal := AdoptRefusedRetargetSecret + ":headers.Authorization"
	literalRefusal := AdoptRefusedSecretLiteral + ":headers.Authorization"
	tests := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{
			name:   "compression changed",
			params: map[string]any{"compression": "gzip"},
		},
		{
			name: "readable header unchanged",
			params: map[string]any{"headers": map[string]any{
				"X-Scope-OrgID": "tenant-a",
			}},
		},
		{
			name: "readable header lower case unchanged",
			params: map[string]any{"headers": map[string]any{
				"x-scope-orgid": "tenant-a",
			}},
		},
		{
			name: "readable header changed",
			params: map[string]any{"headers": map[string]any{
				"X-Scope-OrgID": "tenant-b",
			}},
			want: retargetRefusal,
		},
		{
			name: "vendor header added sealed",
			params: map[string]any{"headers": map[string]any{
				"X-Vendor": mergeRef("vendor"),
			}},
			want: retargetRefusal,
		},
		{
			name:   "endpoint changed",
			params: map[string]any{"endpoint": "b"},
			want:   retargetRefusal,
		},
		{
			name:   "endpoint unchanged",
			params: map[string]any{"endpoint": "a"},
		},
		{
			name: "nested readable header changed",
			params: map[string]any{"signals": map[string]any{
				"logs": map[string]any{"headers": map[string]any{
					"X-Scope-OrgID": "tenant-b",
				}},
			}},
			want: retargetRefusal,
		},
		{
			name: "nested interval added",
			params: map[string]any{"signals": map[string]any{
				"metrics": map[string]any{"interval": "60s"},
			}},
		},
		{
			name: "authorization sealed and endpoint changed",
			params: map[string]any{
				"endpoint": "b",
				"headers": map[string]any{
					"Authorization": mergeRef("auth"),
				},
			},
		},
		{
			name: "authorization lower case sealed and endpoint changed",
			params: map[string]any{
				"endpoint": "b",
				"headers": map[string]any{
					"authorization": mergeRef("auth"),
				},
			},
		},
		{
			name:   "headers empty",
			params: map[string]any{"headers": map[string]any{}},
		},
		{
			name: "authorization literal",
			params: map[string]any{"headers": map[string]any{
				"Authorization": "clear-text-auth",
			}},
			want: literalRefusal,
		},
		{
			name:   "headers single reference",
			params: map[string]any{"headers": mergeRef("headers")},
			want:   "param_invalid:headers",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := writeMergefixHeadersLocalConfig(t)
			local := &StorageConfig{Name: "mergefix", Params: mergefixHeadersLocalParams()}

			got := OutputAdoptionRefusal(local, managedMergefixHeadersOutput(test.params), path)
			if got != test.want {
				t.Errorf("OutputAdoptionRefusal returned %q, want %q", got, test.want)
			}
			got = AdoptedOutputRefusal(path, managedMergefixHeadersOutput(test.params))
			if got != test.want {
				t.Errorf("AdoptedOutputRefusal returned %q, want %q", got, test.want)
			}
		})
	}
}

func TestOverlayOutputsHeadersAdoptionTakesTheRevisionSpelling(t *testing.T) {
	registerMergefixHeadersOutput()

	const resolved = "resolved-authorization"
	stubOutputsHeadersResolver(t, func(name, def string, optional bool) (string, error) {
		return resolved, nil
	})

	path := writeMergefixHeadersLocalConfig(t)
	target := &overlayTarget{
		cfg: &LocalConfigurationData{
			Storage: []StorageConfig{{
				Name: "mergefix", Params: mergefixHeadersLocalParams(),
			}},
		},
		configPath: path,
	}
	output := managedMergefixHeadersOutput(map[string]any{
		"headers": map[string]any{"authorization": mergeRef("auth")},
	})
	if !target.AdoptOutput(output) {
		t.Fatal("adoption was refused")
	}

	headers := outputsHeadersObject(
		t, map[string]any(target.cfg.Storage[0].Params), "headers",
	)
	if got := headers["authorization"]; got != resolved {
		t.Error("headers.authorization does not contain the resolved value")
	}
	if _, exists := headers["Authorization"]; exists {
		t.Error("headers.Authorization remains alongside the revision spelling")
	}
	count := 0
	for name := range headers {
		if strings.EqualFold(name, "Authorization") {
			count++
		}
	}
	if count != 1 {
		t.Error("headers.authorization does not have exactly one case-insensitive entry")
	}
	if got := headers["X-Scope-OrgID"]; got != "tenant-a" {
		t.Error("headers.X-Scope-OrgID was not preserved")
	}
}

func TestOverlayOutputsHeadersRejectsInvalidResolvedValues(t *testing.T) {
	registerMergefixHeadersOutput()

	tests := []struct {
		name  string
		value string
		err   error
	}{
		{name: "error", err: errors.New("resolution failed")},
		{name: "empty", value: ""},
		{name: "line feed", value: "resolved\nauthorization"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stubOutputsHeadersResolver(t, func(name, def string, optional bool) (string, error) {
				return test.value, test.err
			})
			newOutput := func() extension.ManagedOutput {
				return managedMergefixHeadersOutput(map[string]any{
					"headers": map[string]any{"Authorization": mergeRef("auth")},
				})
			}

			t.Run("adoption", func(t *testing.T) {
				path := writeMergefixHeadersLocalConfig(t)
				newTarget := func() *overlayTarget {
					return &overlayTarget{
						cfg: &LocalConfigurationData{Storage: []StorageConfig{{
							Name: "mergefix", Params: mergefixHeadersLocalParams(),
						}}},
						configPath: path,
					}
				}
				target := newTarget()
				before := newTarget().cfg.Storage
				if target.AdoptOutput(newOutput()) {
					t.Error("AdoptOutput accepted an invalid resolved header")
				}
				if !reflect.DeepEqual(target.cfg.Storage, before) {
					t.Error("AdoptOutput changed cfg.Storage")
				}
			})

			t.Run("add", func(t *testing.T) {
				path := writeOutputsTestConfig(t, nil)
				target := &overlayTarget{cfg: &LocalConfigurationData{}, configPath: path}
				before := target.cfg.Storage
				if target.AddOutput(newOutput()) {
					t.Error("AddOutput accepted an invalid resolved header")
				}
				if !reflect.DeepEqual(target.cfg.Storage, before) {
					t.Error("AddOutput changed cfg.Storage")
				}
			})
		})
	}
}

func TestOverlayOutputsHeadersAddOutputResolvesSecrets(t *testing.T) {
	registerMergefixHeadersOutput()

	const (
		resolvedAuth   = "resolved-authorization"
		resolvedVendor = "resolved-vendor"
	)
	stubOutputsHeadersResolver(t, func(name, def string, optional bool) (string, error) {
		switch {
		case strings.Contains(name, "auth") || strings.Contains(def, "auth"):
			return resolvedAuth, nil
		case strings.Contains(name, "vendor") || strings.Contains(def, "vendor"):
			return resolvedVendor, nil
		default:
			return "", errors.New("unexpected secret")
		}
	})

	target := &overlayTarget{
		cfg:        &LocalConfigurationData{},
		configPath: writeOutputsTestConfig(t, nil),
	}
	output := managedMergefixHeadersOutput(map[string]any{
		"headers": map[string]any{
			"Authorization": mergeRef("auth"),
			"X-Scope-OrgID": "tenant-a",
		},
		"signals": map[string]any{
			"logs": map[string]any{
				"headers": map[string]any{"X-Vendor": mergeRef("vendor")},
			},
		},
	})
	if !target.AddOutput(output) {
		t.Fatal("AddOutput refused the output")
	}
	if len(target.cfg.Storage) != 1 {
		t.Fatalf("got %d storage entries", len(target.cfg.Storage))
	}

	result := map[string]any(target.cfg.Storage[0].Params)
	headers := outputsHeadersObject(t, result, "headers")
	if got := headers["Authorization"]; got != resolvedAuth {
		t.Error("headers.Authorization was not resolved")
	}
	if got := headers["X-Scope-OrgID"]; got != "tenant-a" {
		t.Error("headers.X-Scope-OrgID was not preserved")
	}
	nested := outputsHeadersObject(t, result, "signals", "logs", "headers")
	if got := nested["X-Vendor"]; got != resolvedVendor {
		t.Error("signals.logs.headers.X-Vendor was not resolved")
	}
}

func TestDetachedOutputSecretParamsHeaders(t *testing.T) {
	registerMergefixHeadersOutput()

	t.Run("secret fields", func(t *testing.T) {
		path := writeOutputsTestConfig(t, map[string]string{
			mergefixStrategiesFile: "mergefix:\n" +
				"  headers:\n" +
				"    Authorization: " + mergeRef("auth") + "\n" +
				"    X-Vendor: " + mergeRef("vendor") + "\n" +
				"    X-Scope-OrgID: tenant-a\n" +
				"  signals:\n" +
				"    logs:\n" +
				"      headers:\n" +
				"        Authorization: " + mergeRef("nested") + "\n",
		})
		got, err := DetachedOutputSecretParams(path, mergefixStrategiesFile, "mergefix")
		if err != nil {
			t.Fatal("DetachedOutputSecretParams returned an error")
		}
		want := []string{
			"headers.Authorization",
			"headers.X-Vendor",
			"signals.logs.headers.Authorization",
		}
		if !reflect.DeepEqual(got, want) {
			t.Error("DetachedOutputSecretParams returned the wrong secret field list")
		}
	})

	t.Run("environment reference", func(t *testing.T) {
		path := writeOutputsTestConfig(t, map[string]string{
			mergefixStrategiesFile: "mergefix:\n" +
				"  headers:\n" +
				"    X-Scope-OrgID: ${env:TENANT}\n",
		})
		got, err := DetachedOutputSecretParams(path, mergefixStrategiesFile, "mergefix")
		if err != nil {
			t.Fatal("DetachedOutputSecretParams returned an error")
		}
		if len(got) != 0 {
			t.Error("DetachedOutputSecretParams returned fields for an environment reference")
		}
	})
}
