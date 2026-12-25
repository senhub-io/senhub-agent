package discover

import (
	"testing"

	"senhub-agent.go/internal/agent/probes"
)

func TestBuildCatalogDefaultPorts(t *testing.T) {
	tests := []struct {
		name string
		spec probes.ProbeSpec
		want []uint32
	}{
		{
			name: "int default",
			spec: probes.ProbeSpec{Type: "mysql", Params: []probes.ParamSpec{
				{Key: "port", Default: 3306},
			}},
			want: []uint32{3306},
		},
		{
			name: "int64 default",
			spec: probes.ProbeSpec{Type: "redis", Params: []probes.ParamSpec{
				{Key: "port", Default: int64(6379)},
			}},
			want: []uint32{6379},
		},
		{
			name: "float64 default",
			spec: probes.ProbeSpec{Type: "http", Params: []probes.ParamSpec{
				{Key: "port", Default: 8080.0},
			}},
			want: []uint32{8080},
		},
		{
			name: "no port param",
			spec: probes.ProbeSpec{Type: "icmp", Params: []probes.ParamSpec{
				{Key: "timeout", Default: 5},
			}},
			want: nil,
		},
		{
			name: "non-numeric default ignored",
			spec: probes.ProbeSpec{Type: "weird", Params: []probes.ParamSpec{
				{Key: "port", Default: "open"},
			}},
			want: nil,
		},
		{
			name: "zero default ignored",
			spec: probes.ProbeSpec{Type: "zero", Params: []probes.ParamSpec{
				{Key: "port", Default: 0},
			}},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cat := BuildCatalog([]probes.ProbeSpec{tt.spec})
			entry, ok := cat.Entry(tt.spec.Type)
			if !ok {
				t.Fatalf("Entry(%q) not found", tt.spec.Type)
			}
			if len(entry.DefaultPorts) != len(tt.want) {
				t.Fatalf("DefaultPorts = %v, want %v", entry.DefaultPorts, tt.want)
			}
			for i, p := range tt.want {
				if entry.DefaultPorts[i] != p {
					t.Errorf("DefaultPorts[%d] = %d, want %d", i, entry.DefaultPorts[i], p)
				}
			}
			for _, p := range tt.want {
				types := cat.TypesForPort(p)
				found := false
				for _, ty := range types {
					if ty == tt.spec.Type {
						found = true
					}
				}
				if !found {
					t.Errorf("TypesForPort(%d) = %v, want to contain %q", p, types, tt.spec.Type)
				}
			}
		})
	}
}

func TestBuildCatalogNeedsCredentials(t *testing.T) {
	tests := []struct {
		name string
		spec probes.ProbeSpec
		want bool
	}{
		{
			name: "secret auth param",
			spec: probes.ProbeSpec{Type: "mysql", Params: []probes.ParamSpec{
				{Key: "password", Secret: true, Group: "auth"},
			}},
			want: true,
		},
		{
			name: "no credentials",
			spec: probes.ProbeSpec{Type: "http", Params: []probes.ParamSpec{
				{Key: "port", Default: 80},
			}},
			want: false,
		},
		{
			name: "secret nested in block",
			spec: probes.ProbeSpec{Type: "snmp", Params: []probes.ParamSpec{
				{Key: "v3", Fields: []probes.ParamSpec{
					{Key: "auth_pass", Secret: true},
				}},
			}},
			want: true,
		},
		{
			name: "auth group only",
			spec: probes.ProbeSpec{Type: "ssh", Params: []probes.ParamSpec{
				{Key: "username", Group: "auth"},
			}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cat := BuildCatalog([]probes.ProbeSpec{tt.spec})
			entry, ok := cat.Entry(tt.spec.Type)
			if !ok {
				t.Fatalf("Entry(%q) not found", tt.spec.Type)
			}
			if entry.NeedsCredentials != tt.want {
				t.Errorf("NeedsCredentials = %v, want %v", entry.NeedsCredentials, tt.want)
			}
		})
	}
}

func TestBuildCatalogSkipsEmptyType(t *testing.T) {
	cat := BuildCatalog([]probes.ProbeSpec{
		{Type: "", Params: []probes.ParamSpec{{Key: "port", Default: 1}}},
		{Type: "real", Params: []probes.ParamSpec{{Key: "port", Default: 2}}},
	})
	if _, ok := cat.Entry(""); ok {
		t.Error("empty type should be skipped")
	}
	if _, ok := cat.Entry("real"); !ok {
		t.Error("non-empty type should be present")
	}
}
