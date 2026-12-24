package extensionhost

import (
	"encoding/json"
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	_ "senhub-agent.go/internal/agent/services/data_store/strategyreg"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestFullCatalogPublishesFileOnlyParams(t *testing.T) {
	h := &host{}
	catalog := h.FullCatalog()

	otlp := -1
	for i := range catalog.Outputs {
		if catalog.Outputs[i].Type == "otlp" {
			otlp = i
			break
		}
	}
	if otlp < 0 {
		t.Fatal("otlp output not found in full catalog")
	}

	encoded, err := json.Marshal(spec.CatalogParams(catalog.Outputs[otlp].Params))
	if err != nil {
		t.Fatalf("marshal otlp catalog params: %v", err)
	}
	var decoded []spec.ParamSpec
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode otlp catalog params: %v", err)
	}
	caFile := fullCatalogParamAt(decoded, "tls", "ca_file")
	if caFile == nil {
		t.Fatal("decoded otlp tls.ca_file parameter not found")
	}
	if !caFile.FileOnly {
		t.Error("otlp tls.ca_file file_only = false, want true")
	}

	if !reflect.DeepEqual(catalog.Probes, extension.RegisteredCatalog().Probes) {
		t.Error("FullCatalog changed the registered probes")
	}
}

func fullCatalogParamAt(params []spec.ParamSpec, path ...string) *spec.ParamSpec {
	current := params
	for depth, key := range path {
		found := false
		for i := range current {
			if current[i].Key != key {
				continue
			}
			if depth == len(path)-1 {
				return &current[i]
			}
			current = current[i].Fields
			found = true
			break
		}
		if !found {
			return nil
		}
	}
	return nil
}
