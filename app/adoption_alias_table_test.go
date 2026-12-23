package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/logger"
)

type adoptionAliasCase struct {
	Name   string         `json:"name"`
	Kind   string         `json:"kind"`
	Type   string         `json:"type"`
	Reason string         `json:"reason"`
	Local  map[string]any `json:"local"`
	Params map[string]any `json:"params"`
	Expect map[string]any `json:"expect"`
}

type adoptionAliasTable struct {
	Description string              `json:"description"`
	Cases       []adoptionAliasCase `json:"cases"`
}

func TestAdoptionAliasTable(t *testing.T) {
	raw, err := os.ReadFile("../internal/agent/probes/spec/testdata/adoption_aliases.json")
	if err != nil {
		t.Fatalf("read adoption alias table: %v", err)
	}
	var table adoptionAliasTable
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatalf("decode adoption alias table: %v", err)
	}
	if len(table.Cases) < 18 {
		t.Fatalf("adoption alias table has %d cases, want at least 18", len(table.Cases))
	}

	names := make(map[string]struct{}, len(table.Cases))
	for _, c := range table.Cases {
		if c.Name == "" {
			t.Fatal("adoption alias table contains an empty case name")
		}
		if _, exists := names[c.Name]; exists {
			t.Fatalf("duplicate adoption alias case name %q", c.Name)
		}
		names[c.Name] = struct{}{}
	}

	for _, c := range table.Cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			dir := t.TempDir()
			agentYAML := []byte("config_version: 3\nagent:\n  key: 11111111-2222-4333-8444-555555555555\n")
			if err := os.WriteFile(filepath.Join(dir, "agent.yaml"), agentYAML, 0600); err != nil {
				t.Fatalf("%s: write agent.yaml: %v", c.Reason, err)
			}
			for _, name := range []string{"probes.d", "strategies.d"} {
				if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
					t.Fatalf("%s: create %s: %v", c.Reason, name, err)
				}
			}

			var element any
			var elementPath string
			switch c.Kind {
			case "probe":
				element = []any{map[string]any{
					"name": "element", "type": c.Type, "enabled": true, "params": c.Local,
				}}
				elementPath = filepath.Join(dir, "probes.d", "10-element.yaml")
			case "output":
				element = map[string]any{c.Type: c.Local}
				elementPath = filepath.Join(dir, "strategies.d", "10-element.yaml")
			default:
				t.Fatalf("%s: unknown case kind %q", c.Reason, c.Kind)
			}
			elementBytes, err := json.Marshal(element)
			if err != nil {
				t.Fatalf("%s: marshal element: %v", c.Reason, err)
			}
			if err := os.WriteFile(elementPath, elementBytes, 0600); err != nil {
				t.Fatalf("%s: write element: %v", c.Reason, err)
			}
			if c.Kind == "probe" {
				outputYAML := []byte("otlp:\n  endpoint: 127.0.0.1:4317\n")
				if err := os.WriteFile(filepath.Join(dir, "strategies.d", "00-output.yaml"), outputYAML, 0600); err != nil {
					t.Fatalf("%s: write output: %v", c.Reason, err)
				}
			}

			adopt := false
			accepted := false
			registerSample(t, extension.Extension{Overlay: func(target extension.OverlayTarget) {
				if !adopt {
					return
				}
				if c.Kind == "probe" {
					accepted = target.AdoptProbe(extension.ManagedProbe{
						Name: "element", Type: c.Type, Enabled: true, Params: c.Params,
					})
				} else {
					accepted = target.AdoptOutput(extension.ManagedOutput{
						Name: c.Type, Type: c.Type, Enabled: true, Params: c.Params,
					})
				}
			}})

			load := func() map[string]any {
				cfg := configuration.NewLocalConfiguration(
					&cliArgs.ParsedArgs{ConfigPath: filepath.Join(dir, "agent.yaml")},
					logger.NewLogger(&cliArgs.ParsedArgs{}),
				)
				data := cfg.GetConfiguration()
				if c.Kind == "probe" {
					for _, probe := range data.Probes {
						if probe.Name == "element" {
							return map[string]any(probe.Params)
						}
					}
				} else {
					for _, output := range data.StorageConfig {
						if output.Name == c.Type {
							return map[string]any(output.Params)
						}
					}
				}
				t.Fatalf("%s: loaded element is missing", c.Reason)
				return nil
			}
			compare := func(got, want map[string]any) {
				t.Helper()
				if _, ok := want["interval"]; !ok {
					delete(got, "interval")
				}
				gotJSON, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("%s: marshal loaded params: %v", c.Reason, err)
				}
				wantJSON, err := json.Marshal(want)
				if err != nil {
					t.Fatalf("%s: marshal wanted params: %v", c.Reason, err)
				}
				if !bytes.Equal(gotJSON, wantJSON) {
					t.Fatalf("%s: params = %s, want %s", c.Reason, gotJSON, wantJSON)
				}
			}

			adopt = true
			compare(load(), c.Expect)
			if !accepted {
				t.Fatalf("%s: adoption was not accepted", c.Reason)
			}
			adopt = false
			compare(load(), c.Local)

			finalBytes, err := os.ReadFile(elementPath) // #nosec G304 - path is under the test directory
			if err != nil {
				t.Fatalf("%s: read final element: %v", c.Reason, err)
			}
			if !bytes.Equal(finalBytes, elementBytes) {
				t.Fatalf("%s: element file changed: got %q, want %q", c.Reason, finalBytes, elementBytes)
			}
		})
	}
}
