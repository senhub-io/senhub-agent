package discover

import (
	"reflect"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
)

func boolPtr(b bool) *bool { return &b }

func targetsCatalog() Catalog {
	return NewCatalog([]CatalogEntry{
		{Type: "mysql", DefaultPorts: []uint32{3306}},
		{Type: "http", DefaultPorts: []uint32{80, 443}},
	})
}

func TestTargetsFromConfig(t *testing.T) {
	cat := targetsCatalog()

	tests := []struct {
		name   string
		probes []configuration.ProbeConfig
		want   []ProbeTarget
	}{
		{
			name:   "catalog default port when no explicit port",
			probes: []configuration.ProbeConfig{{Type: "mysql"}},
			want:   []ProbeTarget{{Type: "mysql", Ports: []uint32{3306}}},
		},
		{
			name: "explicit integer port overrides default",
			probes: []configuration.ProbeConfig{{
				Type:   "mysql",
				Params: configuration.ProbeConfigParams{"port": 3307},
			}},
			want: []ProbeTarget{{Type: "mysql", Ports: []uint32{3307}}},
		},
		{
			name: "explicit port as numeric string",
			probes: []configuration.ProbeConfig{{
				Type:   "mysql",
				Params: configuration.ProbeConfigParams{"port": "3307"},
			}},
			want: []ProbeTarget{{Type: "mysql", Ports: []uint32{3307}}},
		},
		{
			name: "ports list sorted ascending",
			probes: []configuration.ProbeConfig{{
				Type:   "http",
				Params: configuration.ProbeConfigParams{"ports": []interface{}{9090, 8080}},
			}},
			want: []ProbeTarget{{Type: "http", Ports: []uint32{8080, 9090}}},
		},
		{
			name: "disabled probe skipped",
			probes: []configuration.ProbeConfig{
				{Type: "mysql", Enabled: boolPtr(false)},
				{Type: "http"},
			},
			want: []ProbeTarget{{Type: "http", Ports: []uint32{80, 443}}},
		},
		{
			name:   "empty type skipped",
			probes: []configuration.ProbeConfig{{Type: ""}, {Type: "mysql"}},
			want:   []ProbeTarget{{Type: "mysql", Ports: []uint32{3306}}},
		},
		{
			name:   "unknown type with no explicit port yields nil ports",
			probes: []configuration.ProbeConfig{{Type: "unknown"}},
			want:   []ProbeTarget{{Type: "unknown", Ports: nil}},
		},
		{
			name: "input order preserved",
			probes: []configuration.ProbeConfig{
				{Type: "http"},
				{Type: "mysql"},
			},
			want: []ProbeTarget{
				{Type: "http", Ports: []uint32{80, 443}},
				{Type: "mysql", Ports: []uint32{3306}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TargetsFromConfig(tt.probes, cat)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// TestTargetsFromConfigReadsHostPortFromURL verifies that when a probe is
// configured with a full endpoint, both host and port are extracted from it.
// Regression test: the old code ignored the endpoint and fell back to the
// catalog default port (3306).
func TestTargetsFromConfigReadsHostPortFromURL(t *testing.T) {
	probes := []configuration.ProbeConfig{{
		Type:   "mysql",
		Params: configuration.ProbeConfigParams{"endpoint": "mysql://user@localhost:3310/db"},
	}}

	got := TargetsFromConfig(probes, targetsCatalog())
	want := []ProbeTarget{{Type: "mysql", Hosts: []string{"localhost"}, TargetConfigured: true, Ports: []uint32{3310}}}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("TargetsFromConfig mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestTargetsFromConfigReadsHostPortFromScalarField(t *testing.T) {
	// A scalar "address: host:port" field must yield both the parsed host
	// and the port, not the raw string with a catalog default port.
	probes := []configuration.ProbeConfig{{
		Type:   "http",
		Params: configuration.ProbeConfigParams{"address": "somehost:6379"},
	}}

	got := TargetsFromConfig(probes, targetsCatalog())
	want := []ProbeTarget{{Type: "http", Hosts: []string{"somehost"}, TargetConfigured: true, Ports: []uint32{6379}}}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("TargetsFromConfig() = %+v, want %+v", got, want)
	}
}
