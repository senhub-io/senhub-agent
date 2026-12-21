package http

import (
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
)

func TestCatalogEndpointsPublishSchemaVersionAndGroupLabels(t *testing.T) {
	router, _ := newOutputsTestRouter(t)

	for _, path := range []string{"/catalog/probes", "/catalog/outputs"} {
		t.Run(path, func(t *testing.T) {
			status, body := doJSON(t, router, "GET", "/api/"+testAdminKey+path, nil)
			if status != 200 {
				t.Fatalf("GET %s returned status %d, want 200", path, status)
			}

			if got, want := body["schema_version"], float64(spec.SchemaVersion); got != want {
				t.Errorf("schema_version = %v, want %v", got, want)
			}

			groupLabels, ok := body["group_labels"].(map[string]interface{})
			if !ok {
				t.Fatalf("group_labels = %T, want JSON object", body["group_labels"])
			}
			if got := groupLabels["connection"]; got != "Connection" {
				t.Errorf("group_labels[connection] = %v, want Connection", got)
			}
			if got, want := len(groupLabels), len(spec.GroupLabels()); got != want {
				t.Errorf("len(group_labels) = %d, want %d", got, want)
			}
		})
	}
}
