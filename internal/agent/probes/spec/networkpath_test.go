package spec

import "testing"

func TestIsManagedNetworkPath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"UNC", `\\srv\share`, true},
		{"forward slashes", `//srv/share`, true},
		{"mixed leading slashes", `\/srv\share`, true},
		{"BOM and blanks before UNC", "\uFEFF \t\\\\srv\\share", true},
		{"question UNC", `\\?\UNC\srv\share`, true},
		{"dot UNC", `\\.\UNC\srv\share`, true},
		{"question query UNC", `\??\UNC\srv\share`, true},
		{"GLOBALROOT Mup", `\\?\GLOBALROOT\Device\Mup\srv\share`, true},
		{"cleaned dot UNC", `\\.\C:\..\UNC\srv\share`, true},
		{"parent segment with a trailing blank", `\\?\C:\a\.. \b`, true},
		{"cleaned pipe UNC", `\\.\pipe\..\UNC\srv\share`, true},
		{"dot pipe", `\\.\pipe\a\b`, true},
		{"question pipe", `\\?\pipe\a`, true},
		{"physical drive", `\\.\PhysicalDrive0`, false},
		{"physical drive child", `\\.\PhysicalDrive0\x`, true},
		{"question physical drive", `\\?\PhysicalDrive0`, true},
		{"question volume", `\\?\Volume{12345678-1234-1234-1234-123456789abc}`, false},
		{"question volume child", `\\?\Volume{12345678-1234-1234-1234-123456789abc}\x`, false},
		{"dot volume", `\\.\Volume{12345678-1234-1234-1234-123456789abc}`, true},
		{"bad volume GUID", `\\?\Volume{nothex}`, true},
		{"file host", `file://srv/share`, true},
		{"file UNC", `file:////srv/share`, true},
		{"file escaped UNC", `file:///%5C%5Csrv/share`, true},
		{"file escaped host", `file://%73rv/x`, true},
		{"file localhost", `file://localhost/etc/x`, false},
		{"file local drive", `file:///C:/x`, false},
		{"uppercase file scheme", `FILE:/etc/x`, false},
		{"bad file escape", `file:///%zz`, true},
		{"SMB", `smb://srv/x`, true},
		{"NFS", `NFS:srv`, true},
		{"local drive", `C:\a`, false},
		{"local absolute", `/var/log/a`, false},
		{"relative", `relative\a`, false},
		{"HTTPS", `https://srv/x`, false},
		{"empty", ``, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isManagedNetworkPath(tt.in); got != tt.want {
				t.Fatalf("isManagedNetworkPath(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestNetworkPath(t *testing.T) {
	block := func() []ParamSpec {
		return []ParamSpec{{Key: `block`, Fields: []ParamSpec{{Key: `ca_file`}}}}
	}
	tests := []struct {
		name    string
		params  []ParamSpec
		managed map[string]any
		known   []map[string]any
		want    string
	}{
		{
			name:    "nested block",
			params:  block(),
			managed: map[string]any{`block`: map[string]any{`ca_file`: `\\srv\share\ca`}},
			want:    `block.ca_file`,
		},
		{
			name:    "block in a list adds no index",
			params:  block(),
			managed: map[string]any{`block`: []any{map[string]any{`ca_file`: `//srv/share/ca`}}},
			want:    `block.ca_file`,
		},
		{
			name:    "undeclared key inside block",
			params:  block(),
			managed: map[string]any{`block`: map[string]any{`other`: `\\srv\share\ca`}},
			want:    `block.other`,
		},
		{
			name:    "map values",
			params:  block(),
			managed: map[string]any{`block`: map[string]string{`ca_file`: `\\srv\share\ca`}},
			want:    `block.ca_file`,
		},
		{
			name:    "map any any",
			params:  block(),
			managed: map[string]any{`block`: map[any]any{`ca_file`: `\\srv\share\ca`}},
			want:    `block.ca_file`,
		},
		{
			name:    "free text skipped",
			params:  []ParamSpec{{Key: `note`, FreeText: true}},
			managed: map[string]any{`note`: `\\srv\share\x`},
			want:    ``,
		},
		{
			name:    "password skipped",
			params:  []ParamSpec{{Key: `password`, Secret: true}},
			managed: map[string]any{`password`: `\\srv\share\x`}, // #nosec G101 - test value
			want:    ``,
		},
		{
			name:    "secret file parameter checked",
			params:  []ParamSpec{{Key: `ca_file`, Secret: true}},
			managed: map[string]any{`ca_file`: `\\srv\share\ca`},
			want:    `ca_file`,
		},
		{
			name:    "comma list bad second item",
			params:  []ParamSpec{{Key: `ca_file`, CommaList: true}},
			managed: map[string]any{`ca_file`: `/etc/good,\\srv\share\bad`},
			want:    `ca_file`,
		},
		{
			name:    "same string without comma list accepted",
			params:  []ParamSpec{{Key: `ca_file`}},
			managed: map[string]any{`ca_file`: `/etc/good,\\srv\share\bad`},
			want:    ``,
		},
		{
			name:    "known value skipped",
			params:  []ParamSpec{{Key: `ca_file`}},
			managed: map[string]any{`ca_file`: `\\srv\share\ca`},
			known:   []map[string]any{{`ca_file`: `\\srv\share\ca`}},
			want:    ``,
		},
		{
			name:    "known list with one new bad item refused",
			params:  []ParamSpec{{Key: `ca_file`}},
			managed: map[string]any{`ca_file`: []any{`\\srv\share\old`, `\\srv\share\new`}},
			known:   []map[string]any{{`ca_file`: []any{`\\srv\share\old`}}},
			want:    `ca_file`,
		},
		{
			name:    "known value at another key refused",
			params:  []ParamSpec{{Key: `key_file`}},
			managed: map[string]any{`key_file`: `\\srv\share\key`},
			known:   []map[string]any{{`ca_file`: `\\srv\share\key`}},
			want:    `key_file`,
		},
		{
			name: "first path in sorted order",
			params: []ParamSpec{
				{Key: `key_file`},
				{Key: `ca_file`},
			},
			managed: map[string]any{
				`key_file`: `\\srv\share\key`,
				`ca_file`:  `\\srv\share\ca`,
			},
			want: `ca_file`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NetworkPath(tt.params, tt.managed, tt.known...); got != tt.want {
				t.Fatalf("NetworkPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSealedNetworkPath(t *testing.T) {
	params := []ParamSpec{
		{Key: `ca_file`},
		{Key: `key_file`, Secret: true},
		{Key: `password`, Secret: true},
		{Key: `block`, Fields: []ParamSpec{{Key: `key_file`}}},
	}
	tests := []struct {
		name  string
		path  string
		value string
		want  bool
	}{
		{"CA file", `ca_file`, `\\srv\share\ca`, true},
		{"key file URI", `key_file`, `file://srv/share/key`, true},
		{"nested key file", `block.key_file`, `//srv/share/key`, true},
		{"password is not a file", `password`, `\\srv\share\x`, false},
		{"local file", `ca_file`, `C:\a`, false},
		{"unknown parameter", `missing`, `\\srv\share\x`, false},
		{"non-network value", `key_file`, `https://srv/x`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SealedNetworkPath(params, tt.path, tt.value); got != tt.want {
				t.Fatalf("SealedNetworkPath(%q, %q) = %v, want %v", tt.path, tt.value, got, tt.want)
			}
		})
	}
}
