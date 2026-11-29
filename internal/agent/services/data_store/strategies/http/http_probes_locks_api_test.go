package http

import (
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestProbeWriteRefusesAFleetLockedField(t *testing.T) {
	registerTestSpec(spec.Probe{Type: "pglock", DisplayName: "PG lock", Params: []spec.ParamSpec{
		{Key: "host", Kind: spec.KindString, Required: true},
		{Key: "connect_timeout", Kind: spec.KindInt},
		{Key: "port", Kind: spec.KindInt},
	}})
	router, _ := newOutputsTestRouter(t)
	base := "/api/" + testAdminKey
	if code, resp := doJSON(t, router, "POST", base+"/config/probes", map[string]interface{}{
		"name": "pg", "type": "pglock", "params": map[string]interface{}{"host": "db1", "port": 5432, "connect_timeout": 5},
	}); code != 201 {
		t.Fatalf("create: %d %v", code, resp)
	}
	restore := extension.SetManagedFieldsSource(func() map[string]extension.ManagedFields {
		return map[string]extension.ManagedFields{
			"pg":    {Type: "pglock", Set: []string{"params.port", "params.connect_timeout", "enabled"}, Open: []string{"params.connect_timeout"}},
			"fleet": {Added: true, Type: "pglock"},
		}
	})
	t.Cleanup(restore)

	code, resp := doJSON(t, router, "PUT", base+"/config/probes/pg", map[string]interface{}{
		"name": "pg", "type": "pglock", "params": map[string]interface{}{"host": "db1", "port": 6432, "connect_timeout": 5},
	})
	if code != 409 || resp["code"] != "managed_field_locked" || resp["path"] != "/managed_probes/pg/params/port" {
		t.Fatalf("a locked field change must be refused with its path, got %d %v", code, resp)
	}
	if code, resp := doJSON(t, router, "PUT", base+"/config/probes/pg", map[string]interface{}{
		"name": "pg", "type": "pglock", "params": map[string]interface{}{"host": "db1", "port": 5432, "connect_timeout": 9},
	}); code != 200 {
		t.Fatalf("an open field change must pass, got %d %v", code, resp)
	}
	if code, resp := doJSON(t, router, "DELETE", base+"/config/probes/pg", nil); code != 409 {
		t.Fatalf("deleting a fleet-managed probe must be refused, got %d %v", code, resp)
	}
	if code, resp := doJSON(t, router, "POST", base+"/config/probes", map[string]interface{}{
		"name": "fleet", "type": "pglock", "params": map[string]interface{}{"host": "db2"},
	}); code != 409 {
		t.Fatalf("creating a probe under a fleet-added name must be refused, got %d %v", code, resp)
	}
}
