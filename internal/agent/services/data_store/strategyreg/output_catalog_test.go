package strategyreg

import (
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestPublishedOutputParamsMatchTheGuard(t *testing.T) {
	compared := 0
	results := make(map[string]bool)

	for _, output := range outputspec.Registered() {
		published := configuration.PublishedOutputParams(output.Params)
		var visit func([]spec.ParamSpec, []string)
		visit = func(params []spec.ParamSpec, prefix []string) {
			for _, param := range params {
				path := append(append([]string(nil), prefix...), param.Key)
				nested := make(map[string]any)
				current := nested
				for _, segment := range path[:len(path)-1] {
					next := make(map[string]any)
					current[segment] = next
					current = next
				}
				current[path[len(path)-1]] = publishedOutputParamValue(param)

				managed := extension.ManagedOutput{
					Name:    output.Type,
					Type:    output.Type,
					Enabled: true,
					Params:  nested,
				}
				want := param.FileOnly
				refusal := configuration.OutputAdoptionRefusal(nil, managed, "")
				got := refusal == "param_file_only"
				// Another check rejects secrets nested in blocks first, with a different code.
				if param.Secret && param.Kind != spec.KindMap && len(path) > 1 {
					got = refusal != ""
				}
				key := output.Type + "." + strings.Join(path, ".")
				results[key] = want
				compared++
				if got != want {
					t.Errorf("output %q path %q: want file_only %t, got %t (refusal %q)", output.Type, strings.Join(path, "."), want, got, refusal)
				}

				visit(param.Fields, path)
			}
		}
		visit(published, nil)
	}

	if compared < 20 {
		t.Errorf("compared %d parameters, want at least 20", compared)
	}
	for key, want := range map[string]bool{
		"otlp.tls.ca_file":      true,
		"otlp.persistence.path": true,
		"http.port":             true,
		"otlp.endpoint":         false,
	} {
		got, found := results[key]
		if !found || got != want {
			t.Errorf("output/path %q: want file_only %t, got %t (found %t)", key, want, got, found)
		}
	}
}

func TestPublishedOutputParamsLeaveTheRegistryUntouched(t *testing.T) {
	registered, _ := outputspec.For("otlp")
	published := configuration.PublishedOutputParams(registered.Params)

	registryCAFile := publishedOutputParamAt(registered.Params, "tls", "ca_file")
	if registryCAFile == nil {
		t.Fatal("registry otlp tls.ca_file parameter not found")
	}
	if registryCAFile.FileOnly {
		t.Error("Publishing changed the registry's tls.ca_file FileOnly value")
	}

	publishedCAFile := publishedOutputParamAt(published, "tls", "ca_file")
	if publishedCAFile == nil {
		t.Fatal("published otlp tls.ca_file parameter not found")
	}
	publishedCAFile.FileOnly = !publishedCAFile.FileOnly

	registryCAFile = publishedOutputParamAt(registered.Params, "tls", "ca_file")
	if registryCAFile == nil {
		t.Fatal("registry otlp tls.ca_file parameter disappeared")
	}
	if registryCAFile.FileOnly {
		t.Error("changing published nested Fields changed the registry")
	}
}

func publishedOutputParamValue(param spec.ParamSpec) any {
	if param.Kind == spec.KindBlock {
		return map[string]any{"undeclared": "value"}
	}
	if param.Secret {
		if param.Kind == spec.KindMap {
			return map[string]any{"X-Test": "${secret:fleet.test}"}
		}
		return "${secret:fleet.test}"
	}
	if param.Kind == spec.KindMap {
		return map[string]any{"name": "value"}
	}
	return "changed"
}

func publishedOutputParamAt(params []spec.ParamSpec, path ...string) *spec.ParamSpec {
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
