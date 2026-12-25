package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/extensionhost"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

type managedNetworkPathTable struct {
	Description string                   `json:"description"`
	Code        string                   `json:"code"`
	Cases       []managedNetworkPathCase `json:"cases"`
}

type managedNetworkPathCase struct {
	Name          string         `json:"name"`
	Kind          string         `json:"kind"`
	Type          string         `json:"type"`
	Parameter     string         `json:"parameter"`
	Params        map[string]any `json:"params"`
	Local         map[string]any `json:"local"`
	InForce       map[string]any `json:"in_force"`
	Starts        *bool          `json:"starts"`
	Expect        string         `json:"expect"`
	Code          string         `json:"code"`
	Reason        string         `json:"reason"`
	Detach        bool           `json:"detach"`
	InForceDetach bool           `json:"in_force_detach"`
}

func TestManagedNetworkPathTable(t *testing.T) {
	data, err := os.ReadFile("../internal/agent/probes/spec/testdata/managed_network_paths.json")
	if err != nil {
		t.Fatalf("read managed network-path table: %v", err)
	}

	var table managedNetworkPathTable
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatalf("decode managed network-path table: %v", err)
	}
	if len(table.Cases) < 40 {
		t.Fatalf("managed network-path table has %d cases, want at least 40", len(table.Cases))
	}

	seen := make(map[string]struct{}, len(table.Cases))
	for i, c := range table.Cases {
		if c.Name == "" {
			t.Fatalf("case %d has an empty name", i)
		}
		if _, exists := seen[c.Name]; exists {
			t.Fatalf("duplicate managed network-path case name %q", c.Name)
		}
		seen[c.Name] = struct{}{}
		if strings.TrimSpace(c.Reason) == "" {
			t.Fatalf("managed network-path case %q has an empty reason", c.Name)
		}
	}

	catalog := extension.RegisteredCatalog()
	parameters := make(map[string][]spec.ParamSpec)
	for _, probe := range catalog.Probes {
		parameters["probe\x00"+probe.Type] = probe.Params
	}
	for _, output := range catalog.Outputs {
		parameters["output\x00"+output.Type] = output.Params
	}

	for _, c := range table.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if strings.HasPrefix(c.Type, "azure_") {
				t.Skipf("%s is not in this repository", c.Type)
			}

			key := c.Kind + "\x00" + c.Type
			params, ok := parameters[key]
			if !ok {
				t.Fatalf("unknown %s type %q", c.Kind, c.Type)
			}

			var known []map[string]any
			if c.Local != nil {
				known = append(known, c.Local)
			}
			if c.InForce != nil {
				known = append(known, c.InForce)
			}
			if c.Detach && !c.InForceDetach {
				known = nil
			}
			got := spec.NetworkPath(params, c.Params, known...)

			switch c.Expect {
			case "accepted":
				if c.Starts == nil {
					t.Fatal("accepted case has nil Starts")
				}
				var local []map[string]any
				if c.Local != nil && !c.Detach {
					local = append(local, c.Local)
				}
				starts := spec.NetworkPath(params, c.Params, local...) == ""
				if starts != *c.Starts {
					t.Fatalf("starts = %t, want %t; %s", starts, *c.Starts, c.Reason)
				}
				if got != "" {
					t.Fatalf("NetworkPath() = %q, want no refusal; %s", got, c.Reason)
				}
			case "refused":
				if c.Starts != nil {
					t.Fatalf("refused case Starts = %t, want nil", *c.Starts)
				}
				wantCode := "param_invalid:" + c.Parameter
				if c.Code != wantCode {
					t.Fatalf("case code = %q, want %q", c.Code, wantCode)
				}
				if got != c.Parameter {
					t.Fatalf("NetworkPath() = %q, want %q; %s", got, c.Parameter, c.Reason)
				}
			default:
				t.Fatalf("unknown expectation %q", c.Expect)
			}
		})
	}
}

// TestProbeTestNetworkPathParity asserts that the on-demand probe test judges
// network paths with the same rule and traversal as a revision does, over the
// shared table, evaluating fresh (with no known values to exempt).
func TestProbeTestNetworkPathParity(t *testing.T) {
	data, err := os.ReadFile("../internal/agent/probes/spec/testdata/managed_network_paths.json")
	if err != nil {
		t.Fatalf("read table: %v", err)
	}
	var table managedNetworkPathTable
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatalf("decode table: %v", err)
	}

	catalog := extension.RegisteredCatalog()
	parameters := make(map[string][]spec.ParamSpec, len(catalog.Probes)+len(catalog.Outputs))
	for _, probe := range catalog.Probes {
		parameters["probe\x00"+probe.Type] = probe.Params
	}
	for _, output := range catalog.Outputs {
		parameters["output\x00"+output.Type] = output.Params
	}

	for _, c := range table.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if strings.HasPrefix(c.Type, "azure_") {
				t.Skipf("type %q is not in this repository", c.Type)
			}
			params, ok := parameters[c.Kind+"\x00"+c.Type]
			if !ok {
				t.Fatalf("unknown %s type %q", c.Kind, c.Type)
			}

			revFresh := spec.NetworkPath(params, c.Params) != ""
			got := extensionhost.NetworkPathRefused(params, c.Params)
			if got != revFresh {
				t.Fatalf("NetworkPathRefused = %v, want %v (the revision rule, judged fresh); %s", got, revFresh, c.Reason)
			}

			if c.Local == nil && c.InForce == nil {
				wantRefused := c.Expect == "refused"
				if revFresh != wantRefused {
					t.Fatalf("case %q with no baseline: fresh rule = %v, table expect %q; %s", c.Name, revFresh, c.Expect, c.Reason)
				}
			}
		})
	}
}
