package http

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func TestLockedProbeChange(t *testing.T) {
	mf := extension.ManagedFields{
		Set:  []string{"enabled", "interval", "params.port", "params.timeout", "params.password"},
		Open: []string{"params.timeout"},
	}
	cur := probeFields{
		Type:    "postgresql",
		Enabled: boolPtr(true),
		Params:  map[string]interface{}{"port": 5432, "timeout": 5, "interval": 30, "password": "${secret:pg.password}"},
	}
	full := func(over map[string]interface{}) map[string]interface{} {
		out := map[string]interface{}{"port": 5432, "timeout": 5, "interval": 30}
		for k, v := range over {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
		return out
	}
	kept := map[string]bool{"password": true}
	tests := []struct {
		name  string
		probe string
		next  probeFields
		want  string
	}{
		{"enabled changed and locked", "pg-a", probeFields{Enabled: boolPtr(false), Params: full(nil), Kept: kept}, "/managed_probes/pg-a/enabled"},
		{"enabled unchanged", "pg-a", probeFields{Enabled: boolPtr(true), Params: full(nil), Kept: kept}, ""},
		{"open param changed", "pg-a", probeFields{Params: full(map[string]interface{}{"timeout": 9}), Kept: kept}, ""},
		{"closed param changed", "pg-a", probeFields{Params: full(map[string]interface{}{"port": 6432}), Kept: kept}, "/managed_probes/pg-a/params/port"},
		{"closed param resent unchanged", "pg-a", probeFields{Params: full(map[string]interface{}{"port": float64(5432)}), Kept: kept}, ""},
		{"closed param left out is removed", "pg-a", probeFields{Params: full(map[string]interface{}{"port": nil}), Kept: kept}, "/managed_probes/pg-a/params/port"},
		{"kept secret left out", "pg-a", probeFields{Params: full(nil), Kept: kept}, ""},
		{"interval as a string", "pg-a", probeFields{Params: full(map[string]interface{}{"interval": "60"}), Kept: kept}, "/managed_probes/pg-a/interval"},
		{"interval left out", "pg-a", probeFields{Params: full(map[string]interface{}{"interval": nil}), Kept: kept}, "/managed_probes/pg-a/interval"},
		{"interval resent as a float", "pg-a", probeFields{Params: full(map[string]interface{}{"interval": float64(30)}), Kept: kept}, ""},
		{"type changed", "pg-a", probeFields{Type: "mysql", Params: full(nil), Kept: kept}, "/managed_probes/pg-a/type"},
		{"name with slash", "pg/a", probeFields{Enabled: boolPtr(false), Params: full(nil), Kept: kept}, "/managed_probes/pg~1a/enabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := lockedProbeChange(tt.probe, mf, cur, tt.next); got != tt.want {
				t.Errorf("lockedProbeChange() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWriteManagedFieldLocked(t *testing.T) {
	rec := httptest.NewRecorder()
	writeManagedFieldLocked(rec, "/managed_probes/pg-a/enabled")
	if rec.Code != 409 {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	var body managedProbeError
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("bad body: %v", err)
	}
	if body.Code != "managed_field_locked" {
		t.Errorf("code = %q, want managed_field_locked", body.Code)
	}
	if body.Path != "/managed_probes/pg-a/enabled" {
		t.Errorf("path = %q, want /managed_probes/pg-a/enabled", body.Path)
	}
	if body.Error != "this field is set by the fleet server and not open to local settings" {
		t.Errorf("unexpected error message: %q", body.Error)
	}
}

func TestLockedProbeChangeNestedBlock(t *testing.T) {
	mf := extension.ManagedFields{Set: []string{"params.auth"}}
	cur := probeFields{Params: map[string]interface{}{"auth": map[string]interface{}{"user": "u", "port": 1, "password": "${secret:pg.auth.password}"}}}
	kept := map[string]bool{"auth.password": true}
	same := probeFields{Params: map[string]interface{}{"auth": map[string]interface{}{"user": "u", "port": float64(1)}}, Kept: kept}
	if got := lockedProbeChange("pg", mf, cur, same); got != "" {
		t.Errorf("a block resent without its kept secret and with JSON numbers must pass, got %q", got)
	}
	changed := probeFields{Params: map[string]interface{}{"auth": map[string]interface{}{"user": "other", "port": 1}}, Kept: kept}
	if got := lockedProbeChange("pg", mf, cur, changed); got != "/managed_probes/pg/params/auth" {
		t.Errorf("a changed value inside a locked block must be refused, got %q", got)
	}
}
