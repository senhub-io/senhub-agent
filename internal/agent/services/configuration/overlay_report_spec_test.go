package configuration

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

var registerOverlayReportSpecsOnce sync.Once

func overlayReportHeadersSpec() spec.ParamSpec {
	return spec.ParamSpec{
		Key:          "headers",
		Kind:         spec.KindMap,
		Secret:       true,
		ReadableKeys: []string{"X-Scope-OrgID"},
	}
}

func registerOverlayReportSpecs() {
	registerOverlayReportSpecsOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type:        "reportfix",
			DisplayName: "Report",
			Mode:        outputspec.ModePush,
			Summary:     "Report fixture",
			DocsPath:    "docs/x.md",
			Params: []spec.ParamSpec{
				{Key: "endpoint", Kind: spec.KindString, Destination: true},
				overlayReportHeadersSpec(),
				{
					Key:  "signals",
					Kind: spec.KindBlock,
					Fields: []spec.ParamSpec{
						{
							Key:  "metrics",
							Kind: spec.KindBlock,
							Fields: []spec.ParamSpec{
								{Key: "interval", Kind: spec.KindDuration},
								overlayReportHeadersSpec(),
							},
						},
						{
							Key:  "logs",
							Kind: spec.KindBlock,
							Fields: []spec.ParamSpec{
								{Key: "interval", Kind: spec.KindDuration},
								overlayReportHeadersSpec(),
							},
						},
					},
				},
				{
					Key:  "peers",
					Kind: spec.KindBlockList,
					Fields: []spec.ParamSpec{
						{Key: "name", Kind: spec.KindString},
						{Key: "code", Kind: spec.KindString, Secret: true},
					},
				},
				{
					Key:         "plain_code",
					Kind:        spec.KindString,
					Secret:      true,
					AlsoAccepts: []string{"old_code"},
				},
			},
		})
		spec.Register(spec.Probe{
			Type: "reportprobe",
			Params: []spec.ParamSpec{
				{Key: "host", Kind: spec.KindString},
				{Key: "code", Kind: spec.KindString, Secret: true},
				{
					Key:  "block",
					Kind: spec.KindBlock,
					Fields: []spec.ParamSpec{
						{Key: "code", Kind: spec.KindString, Secret: true},
					},
				},
			},
		})
	})
}

func decodeOverlayReportParams(t *testing.T, params any) map[string]any {
	t.Helper()
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode params: %v", err)
	}
	return decoded
}

func overlayReportValue(t *testing.T, params map[string]any, path ...string) any {
	t.Helper()
	var current any = params
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			t.Fatalf("parameter path %s is not an object", strings.Join(path, "."))
		}
		current, ok = object[key]
		if !ok {
			t.Fatalf("missing parameter path %s", strings.Join(path, "."))
		}
	}
	return current
}

func requireOverlayReportValue(t *testing.T, params map[string]any, want any, path ...string) {
	t.Helper()
	if got := overlayReportValue(t, params, path...); !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected value at %s", strings.Join(path, "."))
	}
}

func requireOverlayReportSecrets(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SecretParams = %v, want %v", got, want)
	}
}

func requireNoOverlayReportSecrets(t *testing.T, caseName string, report any, secrets []string) {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("%s: marshal report: %v", caseName, err)
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(string(data), secret) {
			t.Fatalf("%s: marshaled report contains a secret value", caseName)
		}
	}
}

func TestOverlayOutputReportMasksSpecSecrets(t *testing.T) {
	registerOverlayReportSpecs()

	tests := []struct {
		name         string
		yaml         string
		secrets      []string
		secretParams []string
		check        func(*testing.T, map[string]any)
	}{
		{
			name: "root headers mask all but readable keys",
			yaml: `endpoint: https://example.invalid
headers:
  X-Vendor: value-one
  Authorization: value-two
  x-scope-orgid: tenant-a
`,
			secrets:      []string{"value-one", "value-two"},
			secretParams: []string{"headers"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "headers", "X-Vendor")
				requireOverlayReportValue(t, params, "***", "headers", "Authorization")
				requireOverlayReportValue(t, params, "tenant-a", "headers", "x-scope-orgid")
			},
		},
		{
			name: "headers with only a vendor key",
			yaml: `endpoint: https://example.invalid
headers:
  X-Vendor: value-three
`,
			secrets:      []string{"value-three"},
			secretParams: []string{"headers"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "headers", "X-Vendor")
			},
		},
		{
			name: "headers with only a readable key",
			yaml: `endpoint: https://example.invalid
headers:
  X-Scope-OrgID: tenant-b
`,
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "tenant-b", "headers", "X-Scope-OrgID")
			},
		},
		{
			name: "nested signal headers",
			yaml: `endpoint: https://example.invalid
signals:
  metrics:
    interval: 10s
    headers:
      X-Vendor: value-four
  logs:
    interval: 20s
    headers:
      X-Vendor: value-five
`,
			secrets:      []string{"value-four", "value-five"},
			secretParams: []string{"signals"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "signals", "metrics", "headers", "X-Vendor")
				requireOverlayReportValue(t, params, "***", "signals", "logs", "headers", "X-Vendor")
				requireOverlayReportValue(t, params, "10s", "signals", "metrics", "interval")
				requireOverlayReportValue(t, params, "20s", "signals", "logs", "interval")
			},
		},
		{
			name: "peer list",
			yaml: `endpoint: https://example.invalid
peers:
  - name: peer-a
    code: value-six
  - name: peer-b
    code: value-seven
`,
			secrets:      []string{"value-six", "value-seven"},
			secretParams: []string{"peers"},
			check: func(t *testing.T, params map[string]any) {
				peers, ok := overlayReportValue(t, params, "peers").([]any)
				if !ok || len(peers) != 2 {
					t.Fatalf("unexpected peers value")
				}
				for i, wantName := range []string{"peer-a", "peer-b"} {
					peer, ok := peers[i].(map[string]any)
					if !ok {
						t.Fatalf("peer %d is not an object", i)
					}
					if peer["code"] != "***" || peer["name"] != wantName {
						t.Errorf("unexpected peer %d values", i)
					}
				}
			},
		},
		{
			name: "accepted legacy secret key",
			yaml: `endpoint: https://example.invalid
old_code: value-eight
`,
			secrets:      []string{"value-eight"},
			secretParams: []string{"old_code"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "old_code")
			},
		},
		{
			name: "whole environment reference is preserved",
			yaml: `endpoint: https://example.invalid
headers:
  X-Vendor: ${env:VENDOR_VALUE}
`,
			secretParams: []string{"headers"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "${env:VENDOR_VALUE}", "headers", "X-Vendor")
			},
		},
		{
			name: "signals with a scalar value",
			yaml: `endpoint: https://example.invalid
signals: value-eleven
`,
			secrets:      []string{"value-eleven"},
			secretParams: []string{"signals"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "signals")
			},
		},
		{
			name: "peer list with scalar elements",
			yaml: `endpoint: https://example.invalid
peers:
  - value-twelve
  - value-twelve
`,
			secrets:      []string{"value-twelve"},
			secretParams: []string{"peers"},
			check: func(t *testing.T, params map[string]any) {
				peers, ok := overlayReportValue(t, params, "peers").([]any)
				if !ok || len(peers) != 2 {
					t.Fatalf("unexpected peers value")
				}
				for i, peer := range peers {
					if peer != "***" {
						t.Errorf("unexpected peer %d value", i)
					}
				}
			},
		},
		{
			name: "readable header key with a structured value",
			yaml: `endpoint: https://example.invalid
headers:
  X-Scope-OrgID:
    inner: value-thirteen
`,
			secrets:      []string{"value-thirteen"},
			secretParams: []string{"headers"},
			check: func(t *testing.T, params map[string]any) {
				requireOverlayReportValue(t, params, "***", "headers", "X-Scope-OrgID")
			},
		},
		{
			name: "signals with an integer key",
			yaml: `endpoint: https://example.invalid
signals:
  1: x
  logs:
    headers:
      X-Vendor: value-fourteen
`,
			secrets:      []string{"value-fourteen"},
			secretParams: []string{"signals"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var strategiesYAML strings.Builder
			strategiesYAML.WriteString("reportfix:\n")
			for _, line := range strings.Split(test.yaml, "\n") {
				if line != "" {
					strategiesYAML.WriteString("  ")
					strategiesYAML.WriteString(line)
					strategiesYAML.WriteByte('\n')
				}
			}
			configPath := writeOutputsTestConfig(t, map[string]string{
				"strategies.d/reportfix.yaml": strategiesYAML.String(),
			})
			target := overlayTarget{
				cfg: &LocalConfigurationData{
					Storage: []StorageConfig{{Name: "reportfix"}},
					Probes:  []ProbeConfig{{Name: "p", Type: "reportprobe"}},
				},
				configPath: configPath,
			}
			outputs := target.Outputs()
			if len(outputs) != 1 {
				t.Fatalf("got %d outputs, want 1", len(outputs))
			}
			output := outputs[0]
			requireOverlayReportSecrets(t, output.SecretParams, test.secretParams)
			if test.check != nil {
				test.check(t, decodeOverlayReportParams(t, output.Params))
			}
			requireNoOverlayReportSecrets(t, test.name, output, test.secrets)
		})
	}
}

func TestOverlayProbeReportMasksSpecSecrets(t *testing.T) {
	registerOverlayReportSpecs()

	const caseName = "probe root and nested secrets"
	configPath := writeOutputsTestConfig(t, map[string]string{
		"probes.d/p.yaml": `- name: p
  type: reportprobe
  params:
    host: probe.local
    code: value-nine
    block:
      code: value-ten
`,
	})
	target := overlayTarget{
		cfg: &LocalConfigurationData{
			Storage: []StorageConfig{{Name: "reportfix"}},
			Probes:  []ProbeConfig{{Name: "p", Type: "reportprobe"}},
		},
		configPath: configPath,
	}
	probes := target.Probes()
	if len(probes) != 1 {
		t.Fatalf("got %d probes, want 1", len(probes))
	}
	probe := probes[0]
	requireOverlayReportSecrets(t, probe.SecretParams, []string{"block", "code"})
	params := decodeOverlayReportParams(t, probe.Params)
	requireOverlayReportValue(t, params, "probe.local", "host")
	requireOverlayReportValue(t, params, "***", "code")
	requireOverlayReportValue(t, params, "***", "block", "code")
	requireNoOverlayReportSecrets(t, caseName, probe, []string{"value-nine", "value-ten"})
}
