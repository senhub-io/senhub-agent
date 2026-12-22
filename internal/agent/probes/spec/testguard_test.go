package spec

import "testing"

func TestAmbient(t *testing.T) {
	tests := []struct {
		name  string
		value bool
	}{
		{name: "false", value: false},
		{name: "true", value: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Ambient(tt.value)
			if got == nil {
				t.Fatal("Ambient returned nil")
			}
			if *got != tt.value {
				t.Fatalf("Ambient(%t) points to %t", tt.value, *got)
			}
		})
	}
}

func TestProbeUsesAmbientCredentials(t *testing.T) {
	tests := []struct {
		name  string
		probe Probe
		want  bool
	}{
		{name: "unset", probe: Probe{}, want: true},
		{name: "false", probe: Probe{AmbientCredentials: Ambient(false)}, want: false},
		{name: "true", probe: Probe{AmbientCredentials: Ambient(true)}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.probe.UsesAmbientCredentials(); got != tt.want {
				t.Fatalf("UsesAmbientCredentials() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestProbeParam(t *testing.T) {
	probe := Probe{Params: []ParamSpec{
		{Key: "host", Kind: KindString},
		{Key: "tls", Kind: KindBlock, Fields: []ParamSpec{{Key: "ca_file"}}},
	}}

	tests := []struct {
		name   string
		key    string
		wantOK bool
	}{
		{name: "top-level", key: "host", wantOK: true},
		{name: "missing", key: "timeout", wantOK: false},
		{name: "nested is not top-level", key: "ca_file", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := probe.Param(tt.key)
			if ok != tt.wantOK {
				t.Fatalf("Param(%q) ok = %t, want %t", tt.key, ok, tt.wantOK)
			}
			if ok && got.Key != tt.key {
				t.Fatalf("Param(%q) returned key %q", tt.key, got.Key)
			}
		})
	}
}

func TestProbeIsTarget(t *testing.T) {
	probe := Probe{Params: []ParamSpec{
		{Key: "service", Destination: true},
		{Key: "timeout"},
	}}

	tests := []struct {
		name string
		key  string
		want bool
	}{
		{name: "declared destination", key: "service", want: true},
		{name: "pattern key", key: "host", want: true},
		{name: "not a target", key: "timeout", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := probe.IsTarget(tt.key); got != tt.want {
				t.Fatalf("IsTarget(%q) = %t, want %t", tt.key, got, tt.want)
			}
		})
	}
}

func TestIsFilePathParam(t *testing.T) {
	tests := []struct {
		key  string
		want bool
	}{
		{key: "tls_ca_file", want: true},
		{key: "sslrootcert", want: true},
		{key: "ca_file", want: true},
		{key: "ca_cert", want: true},
		{key: "kubeconfig", want: true},
		{key: "socket_path", want: true},
		{key: "tls_key_file", want: true},
		{key: "client_cert", want: true},
		{key: "TLS_CA_FILE", want: true},
		{key: "private_key", want: true},
		{key: "ssh_key", want: true},
		{key: "keytab", want: true},
		{key: "identity_file", want: true},
		{key: "key_path", want: true},
		{key: "client_key_file", want: true},
		{key: "client_keytab", want: true},
		{key: "host", want: false},
		{key: "timeout", want: false},
		{key: "include", want: false},
		{key: "database", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if got := IsFilePathParam(tt.key); got != tt.want {
				t.Fatalf("IsFilePathParam(%q) = %t, want %t", tt.key, got, tt.want)
			}
		})
	}
}

func TestHasUNCPath(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  bool
	}{
		{
			name: "nested map and list with backslashes",
			value: map[string]any{
				"outer": []any{
					map[string]any{"path": `\\server\share`},
				},
			},
			want: true,
		},
		{
			name:  "string list with double slash",
			value: []string{"/etc/x", "//server/share"},
			want:  true,
		},
		{
			name:  "SMB scheme",
			value: "smb://server/share",
			want:  true,
		},
		{
			name:  "case-insensitive SMB scheme",
			value: "SMB://server/share",
			want:  true,
		},
		{
			name:  "file scheme",
			value: "file:///etc/passwd",
			want:  true,
		},
		{
			name:  "case-insensitive file scheme",
			value: "FiLe:///etc/passwd",
			want:  true,
		},
		{
			name:  "leading whitespace and UTF-8 BOM",
			value: " \t\uFEFF \n//server/share",
			want:  true,
		},
		{
			name:  "Unix absolute path",
			value: map[string]any{"path": "/etc/x"},
			want:  false,
		},
		{
			name:  "URL",
			value: []any{"http://x"},
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HasUNCPath(tt.value); got != tt.want {
				t.Fatalf("HasUNCPath(%#v) = %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}
