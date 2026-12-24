package http

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutputsCatalogOmitsFileOnlyAndConfigWritesFileParam(t *testing.T) {
	router, dir := newOutputsTestRouter(t)
	base := "/api/" + testAdminKey

	code, catalog := doJSON(t, router, "GET", base+"/catalog/outputs", nil)
	if code != 200 {
		t.Fatalf("GET output catalog: status %d, response %#v", code, catalog)
	}
	otlp := fileParamsTestOutput(t, catalog, "otlp")
	tls := fileParamsTestParam(t, otlp["params"], "tls")
	caFile := fileParamsTestParam(t, tls["fields"], "ca_file")
	if value, found := caFile["file_only"]; found {
		t.Errorf("console tls.ca_file file_only = %#v, want the field omitted", value)
	}

	caPath := filepath.Join(t.TempDir(), "fleet-ca.pem")
	if err := os.WriteFile(caPath, []byte("test CA\n"), 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}
	body := map[string]interface{}{
		"type": "otlp",
		"params": map[string]interface{}{
			"endpoint": "collector:4317",
			"tls": map[string]interface{}{
				"enabled": true,
				"ca_file": caPath,
			},
		},
	}
	code, response := doJSON(t, router, "POST", base+"/config/outputs", body)
	if code != 201 {
		t.Fatalf("POST otlp output: status %d, response %#v", code, response)
	}

	contents, err := os.ReadFile(filepath.Join(dir, "strategies.d", "50-otlp.yaml")) // #nosec G304 - file under t.TempDir()
	if err != nil {
		t.Fatalf("read generated otlp strategy: %v", err)
	}
	if !strings.Contains(string(contents), caPath) {
		t.Errorf("generated otlp strategy does not contain CA path %q:\n%s", caPath, contents)
	}
}

func fileParamsTestOutput(t *testing.T, catalog map[string]interface{}, outputType string) map[string]interface{} {
	t.Helper()
	outputs, ok := catalog["outputs"].([]interface{})
	if !ok {
		t.Fatalf("catalog outputs have type %T, want a list", catalog["outputs"])
	}
	for _, raw := range outputs {
		entry, ok := raw.(map[string]interface{})
		if ok && entry["type"] == outputType {
			return entry
		}
	}
	t.Fatalf("output %q not found in catalog", outputType)
	return nil
}

func fileParamsTestParam(t *testing.T, raw interface{}, key string) map[string]interface{} {
	t.Helper()
	params, ok := raw.([]interface{})
	if !ok {
		t.Fatalf("parameters for %q have type %T, want a list", key, raw)
	}
	for _, rawParam := range params {
		param, ok := rawParam.(map[string]interface{})
		if ok && param["key"] == key {
			return param
		}
	}
	t.Fatalf("parameter %q not found", key)
	return nil
}
