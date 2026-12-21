package extension

import (
	"sort"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

// TestRegisteredCatalogCarriesFullSpecs verifies that registered catalogs retain complete probe and output specifications.
func TestRegisteredCatalogCarriesFullSpecs(t *testing.T) {
	const (
		probeType  = "zz_catalog_test_probe"
		outputType = "zz_catalog_test_output"
	)

	spec.Register(spec.Probe{
		Type:     probeType,
		Testable: false,
		Params: []spec.ParamSpec{
			{Key: "host", Kind: spec.KindString, Label: "Host"},
			{
				Key:  "tls",
				Kind: spec.KindBlock,
				Fields: []spec.ParamSpec{
					{Key: "ca_file", Kind: spec.KindString},
				},
			},
		},
	})
	outputspec.Register(outputspec.Output{
		Type:        outputType,
		DisplayName: "Test output",
		Mode:        outputspec.ModePush,
		Singleton:   true,
		Params: []spec.ParamSpec{
			{Key: "endpoint", Kind: spec.KindString},
		},
	})

	catalog := RegisteredCatalog()

	if !sort.SliceIsSorted(catalog.Probes, func(i, j int) bool {
		return catalog.Probes[i].Type < catalog.Probes[j].Type
	}) {
		t.Fatal("probes are not sorted by type")
	}
	if !sort.SliceIsSorted(catalog.Outputs, func(i, j int) bool {
		return catalog.Outputs[i].Type < catalog.Outputs[j].Type
	}) {
		t.Fatal("outputs are not sorted by type")
	}

	var probe *spec.Probe
	for i := range catalog.Probes {
		if catalog.Probes[i].Type == probeType {
			probe = &catalog.Probes[i]
			break
		}
	}
	if probe == nil {
		t.Fatalf("probe %q is missing from the catalog", probeType)
	}
	if probe.Testable {
		t.Error("probe Testable changed to true")
	}
	if len(probe.Params) != 2 {
		t.Fatalf("probe has %d params, want 2", len(probe.Params))
	}
	if probe.Params[0].Label != "Host" {
		t.Errorf("host param label = %q, want %q", probe.Params[0].Label, "Host")
	}
	if len(probe.Params[1].Fields) != 1 || probe.Params[1].Fields[0].Key != "ca_file" {
		t.Errorf("nested tls fields were not preserved: %#v", probe.Params[1].Fields)
	}

	var output *CatalogOutput
	for i := range catalog.Outputs {
		if catalog.Outputs[i].Type == outputType {
			output = &catalog.Outputs[i]
			break
		}
	}
	if output == nil {
		t.Fatalf("output %q is missing from the catalog", outputType)
	}
	if output.DisplayName != "Test output" {
		t.Errorf("output display name = %q, want %q", output.DisplayName, "Test output")
	}
	if output.Mode != "push" {
		t.Errorf("output mode = %q, want %q", output.Mode, "push")
	}
	if !output.Singleton {
		t.Error("output Singleton = false, want true")
	}
	if len(output.Params) != 1 || output.Params[0].Key != "endpoint" {
		t.Errorf("output params were not preserved: %#v", output.Params)
	}
}
