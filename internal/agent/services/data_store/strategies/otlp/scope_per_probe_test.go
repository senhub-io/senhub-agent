package otlp

import (
	"regexp"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
)

func probeScopeTestRecords() []otelmapper.OtelRecord {
	return []otelmapper.OtelRecord{
		{Name: "system_cpu_usage", Unit: "1", Type: "gauge", ProbeType: "system", Attributes: map[string]string{}, Value: 1},
		{Name: "mysql_connections", Unit: "1", Type: "gauge", ProbeType: "mysql", Attributes: map[string]string{}, Value: 1},
		{Name: "logs_collected", Unit: "1", Type: "gauge", ProbeType: "linux-logs", Attributes: map[string]string{}, Value: 1},
		{Name: "agent_uptime", Unit: "1", Type: "gauge", Attributes: map[string]string{}, Value: 1},
	}
}

func TestBuildResourceMetrics_PerProbeScope(t *testing.T) {
	startTime := time.Now()
	now := time.Now()

	rm := buildResourceMetrics(probeScopeTestRecords(), resource.Empty(), "1.2.3", startTime, now, true)

	want := []struct {
		scope  string
		metric string
	}{
		{scope: "senhub.probe.system", metric: "system_cpu_usage"},
		{scope: "senhub.probe.mysql", metric: "mysql_connections"},
		{scope: "senhub.probe.linux_logs", metric: "logs_collected"},
		{scope: "senhub.probe.agent", metric: "agent_uptime"},
	}

	if len(rm.ScopeMetrics) != len(want) {
		t.Fatalf("got %d scopes, want %d", len(rm.ScopeMetrics), len(want))
	}

	scopeNameRe := regexp.MustCompile(`^senhub\.probe\.[a-z0-9_]+$`)
	for i, w := range want {
		sm := rm.ScopeMetrics[i]
		if sm.Scope.Name != w.scope {
			t.Errorf("scope %d: name = %q, want %q", i, sm.Scope.Name, w.scope)
		}
		if !scopeNameRe.MatchString(sm.Scope.Name) {
			t.Errorf("scope %d: name %q does not match ^senhub\\.probe\\.[a-z0-9_]+$", i, sm.Scope.Name)
		}
		if sm.Scope.Version != "1.2.3" {
			t.Errorf("scope %d: version = %q, want %q", i, sm.Scope.Version, "1.2.3")
		}
		if len(sm.Metrics) != 1 {
			t.Fatalf("scope %d (%s): got %d metrics, want 1", i, sm.Scope.Name, len(sm.Metrics))
		}
		if sm.Metrics[0].Name != w.metric {
			t.Errorf("scope %d (%s): metric = %q, want %q", i, sm.Scope.Name, sm.Metrics[0].Name, w.metric)
		}
	}
}

func TestBuildResourceMetrics_SingleScopeWhenDisabled(t *testing.T) {
	startTime := time.Now()
	now := time.Now()

	rm := buildResourceMetrics(probeScopeTestRecords(), resource.Empty(), "1.2.3", startTime, now, false)

	if len(rm.ScopeMetrics) != 1 {
		t.Fatalf("got %d scopes, want 1", len(rm.ScopeMetrics))
	}
	sm := rm.ScopeMetrics[0]
	if sm.Scope.Name != scopeName {
		t.Errorf("scope name = %q, want %q", sm.Scope.Name, scopeName)
	}
	if sm.Scope.Version != "1.2.3" {
		t.Errorf("scope version = %q, want %q", sm.Scope.Version, "1.2.3")
	}

	wantMetrics := map[string]bool{
		"system_cpu_usage":  false,
		"mysql_connections": false,
		"logs_collected":    false,
		"agent_uptime":      false,
	}
	if len(sm.Metrics) != len(wantMetrics) {
		t.Fatalf("got %d metrics, want %d", len(sm.Metrics), len(wantMetrics))
	}
	for _, m := range sm.Metrics {
		if _, ok := wantMetrics[m.Name]; !ok {
			t.Errorf("unexpected metric %q in single scope", m.Name)
			continue
		}
		wantMetrics[m.Name] = true
	}
	for name, seen := range wantMetrics {
		if !seen {
			t.Errorf("metric %q missing from single scope", name)
		}
	}
}
