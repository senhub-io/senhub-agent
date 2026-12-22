package spec

import (
	"encoding/json"
	"strings"
	"testing"
)

type uncTestString string

func TestTestParamsAllowed(t *testing.T) {
	probe := Probe{Params: []ParamSpec{
		{Key: "host", Kind: KindString, Destination: true},
		{Key: "ca_file", Kind: KindString},
		{Key: "tls", Kind: KindBlock, Fields: []ParamSpec{
			{Key: "enabled", Kind: KindBool},
			{Key: "skip_verify", Kind: KindBool, AlsoAccepts: []string{"insecure_skip_verify"}},
			{Key: "bundle", Kind: KindString, AlsoAccepts: []string{"ca_cert"}},
			{Key: "store", Kind: KindString, HostFile: true},
			{Key: "client", Kind: KindBlock, Fields: []ParamSpec{
				{Key: "key_file", Kind: KindString},
			}},
		}},
		{Key: "targets", Kind: KindBlockList, Fields: []ParamSpec{
			{Key: "name", Kind: KindString},
			{Key: "tls", Kind: KindBlock, Fields: []ParamSpec{
				{Key: "key_file", Kind: KindString},
				{Key: "server_name", Kind: KindString},
			}},
		}},
		{Key: "names", Kind: KindStringList},
		{Key: "labels", Kind: KindMap},
		{Key: "retries", Kind: KindInt},
		{Key: "wait", Kind: KindDuration},
		{Key: "license", Kind: KindBlock, ScalarMeans: "url", Fields: []ParamSpec{
			{Key: "url", Kind: KindString},
		}},
		{Key: "storage", Kind: KindBlock, ScalarMeans: "path", Fields: []ParamSpec{
			{Key: "path", Kind: KindString},
		}},
		{Key: "program", Kind: KindString, Executable: true},
		{Key: "odd", Kind: ParamKind("future")},
	}}

	tests := []struct {
		name   string
		params map[string]any
		want   bool
	}{
		{name: "nil params", params: nil, want: true},
		{name: "host only", params: map[string]any{"host": "192.0.2.1"}, want: true},
		{name: "empty ca file", params: map[string]any{"ca_file": ""}, want: true},
		{name: "nil ca file", params: map[string]any{"ca_file": nil}, want: true},
		{name: "tls boolean", params: map[string]any{"tls": true}, want: true},
		{name: "tls alternative spelling", params: map[string]any{
			"tls": map[string]any{"enabled": true, "insecure_skip_verify": true},
		}, want: true},
		{name: "nested target tls", params: map[string]any{
			"targets": []any{map[string]any{
				"name": "a",
				"tls":  map[string]any{"server_name": "b"},
			}},
		}, want: true},
		{name: "tls interface keyed map", params: map[string]any{
			"tls": map[any]any{"enabled": true},
		}, want: true},
		{name: "tls typed map", params: map[string]any{
			"tls": map[string]bool{"enabled": true},
		}, want: true},
		{name: "typed target list", params: map[string]any{
			"targets": []map[string]any{{"name": "a"}},
		}, want: true},
		{name: "scalar string list", params: map[string]any{"names": "a"}, want: true},
		{name: "typed string list", params: map[string]any{"names": []string{"a"}}, want: true},
		{name: "interface string list", params: map[string]any{"names": []any{"a"}}, want: true},
		{name: "labels", params: map[string]any{
			"labels": map[string]any{"site": "x"},
		}, want: true},
		{name: "typed labels", params: map[string]any{
			"labels": map[string]string{"site": "x"},
		}, want: true},
		{name: "license scalar meaning", params: map[string]any{
			"license": "http://192.0.2.1",
		}, want: true},
		{name: "numeric retries", params: map[string]any{"retries": float64(3)}, want: true},
		{name: "duration", params: map[string]any{"wait": "5s"}, want: true},
		{name: "nil block", params: map[string]any{"tls": nil}, want: true},
		{name: "empty map host file entry", params: map[string]any{
			"labels": map[string]any{"key_file": ""},
		}, want: true},

		{name: "undeclared top key", params: map[string]any{"other": 1}, want: false},
		{name: "ca file path", params: map[string]any{"ca_file": "/x"}, want: false},
		{name: "ca file list", params: map[string]any{"ca_file": []any{"/x"}}, want: false},
		{name: "ca file map", params: map[string]any{
			"ca_file": map[string]any{"path": "/x"},
		}, want: false},
		{name: "tls ca cert alternative", params: map[string]any{
			"tls": map[string]any{"ca_cert": "/x"},
		}, want: false},
		{name: "tls bundle path", params: map[string]any{
			"tls": map[string]any{"bundle": "/x"},
		}, want: false},
		{name: "tls declared host file", params: map[string]any{
			"tls": map[string]any{"store": "/x"},
		}, want: false},
		{name: "tls undeclared nested key", params: map[string]any{
			"tls": map[string]any{"other": 1},
		}, want: false},
		{name: "tls client key file", params: map[string]any{
			"tls": map[string]any{"client": map[string]any{"key_file": "/x"}},
		}, want: false},
		{name: "target tls key file", params: map[string]any{
			"targets": []any{map[string]any{
				"tls": map[string]any{"key_file": "/x"},
			}},
		}, want: false},
		{name: "target undeclared key", params: map[string]any{
			"targets": []any{map[string]any{"other": 1}},
		}, want: false},
		{name: "typed target nested key file", params: map[string]any{
			"targets": []map[string]any{{
				"tls": map[string]string{"key_file": "/x"},
			}},
		}, want: false},
		{name: "target scalar item", params: map[string]any{"targets": []any{1}}, want: false},
		{name: "target map instead of list", params: map[string]any{
			"targets": map[string]any{"name": "a"},
		}, want: false},
		{name: "tls interface map alternative host file", params: map[string]any{
			"tls": map[any]any{"ca_cert": "/x"},
		}, want: false},
		{name: "tls interface map nonstring key", params: map[string]any{
			"tls": map[any]any{1: "/x"},
		}, want: false},
		{name: "tls integer keyed map", params: map[string]any{
			"tls": map[int]string{1: "/x"},
		}, want: false},
		{name: "tls list instead of block", params: map[string]any{
			"tls": []any{map[string]any{"key_file": "/x"}},
		}, want: false},
		{name: "tls unsupported scalar", params: map[string]any{"tls": "yes"}, want: false},
		{name: "storage host path scalar meaning", params: map[string]any{"storage": "/x"}, want: false},
		{name: "labels host file path", params: map[string]any{
			"labels": map[string]any{"key_file": "/x"},
		}, want: false},
		{name: "labels nonstring key", params: map[string]any{
			"labels": map[any]any{1: "x"},
		}, want: false},
		{name: "labels nested value", params: map[string]any{
			"labels": map[string]any{"a": map[string]any{"b": "c"}},
		}, want: false},
		{name: "host map", params: map[string]any{
			"host": map[string]any{"key_file": "/x"},
		}, want: false},
		{name: "host list", params: map[string]any{
			"host": []any{map[string]any{"key_file": "/x"}},
		}, want: false},
		{name: "string list nested map", params: map[string]any{
			"names": []any{map[string]any{"key_file": "/x"}},
		}, want: false},
		{name: "executable path", params: map[string]any{"program": "/x"}, want: false},
		{name: "unknown kind", params: map[string]any{"odd": "x"}, want: false},
		{name: "byte slice retries", params: map[string]any{"retries": []byte("1")}, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := probe.TestParamsAllowed(tt.params); got != tt.want {
				t.Errorf("TestParamsAllowed() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTestOverrideAllowed(t *testing.T) {
	p := ParamSpec{
		Key:             "select",
		Kind:            KindBlock,
		TestOverridable: true,
		Fields: []ParamSpec{
			{Key: "include", Kind: KindStringList},
			{Key: "ca_file", Kind: KindString},
			{Key: "server", Kind: KindString, Destination: true},
			{Key: "url", Kind: KindString},
			{Key: "sub", Kind: KindBlock, Fields: []ParamSpec{
				{Key: "key_file", Kind: KindString},
				{Key: "depth", Kind: KindInt},
			}},
		},
	}

	tests := []struct {
		name  string
		value map[string]any
		local any
		want  bool
	}{
		{
			name:  "new include",
			value: map[string]any{"include": []any{"a"}},
			local: nil,
			want:  true,
		},
		{
			name: "unchanged host file beside changed include",
			value: map[string]any{
				"include": []any{"a"},
				"ca_file": "/same",
			},
			local: map[string]any{
				"include": []any{"b"},
				"ca_file": "/same",
			},
			want: true,
		},
		{
			name:  "changed nested depth",
			value: map[string]any{"sub": map[string]any{"depth": 2}},
			local: map[string]any{"sub": map[string]any{"depth": 1}},
			want:  true,
		},
		{
			name: "changed depth beside unchanged host file",
			value: map[string]any{"sub": map[string]any{
				"depth":    2,
				"key_file": "/same",
			}},
			local: map[string]any{"sub": map[string]any{
				"depth":    1,
				"key_file": "/same",
			}},
			want: true,
		},
		{
			name: "equal whole value",
			value: map[string]any{
				"include": []string{"a"},
				"ca_file": "/same",
			},
			local: map[string]any{
				"include": []string{"a"},
				"ca_file": "/same",
			},
			want: true,
		},
		{
			name:  "changed host file",
			value: map[string]any{"ca_file": "/new"},
			local: map[string]any{"ca_file": "/old"},
			want:  false,
		},
		{
			name:  "cleared host file",
			value: map[string]any{"ca_file": ""},
			local: map[string]any{"ca_file": "/old"},
			want:  false,
		},
		{
			name:  "new host file",
			value: map[string]any{"ca_file": "/new"},
			local: nil,
			want:  false,
		},
		{
			name:  "new nested host file",
			value: map[string]any{"sub": map[string]any{"key_file": "/new"}},
			local: nil,
			want:  false,
		},
		{
			name:  "destination",
			value: map[string]any{"server": "a"},
			local: nil,
			want:  false,
		},
		{
			name:  "target parameter",
			value: map[string]any{"url": "a"},
			local: nil,
			want:  false,
		},
		{
			name:  "undeclared field",
			value: map[string]any{"other": 1},
			local: nil,
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.TestOverrideAllowed(tt.value, tt.local); got != tt.want {
				t.Errorf("TestOverrideAllowed() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUnknownKindIsRefused(t *testing.T) {
	kinds := []struct {
		name string
		kind ParamKind
	}{
		{name: "zero", kind: ParamKind("")},
		{name: "future", kind: ParamKind("future")},
	}
	values := []struct {
		name  string
		value any
	}{
		{name: "string", value: "x"},
		{name: "map", value: map[string]any{"k": "v"}},
	}

	for _, kind := range kinds {
		for _, value := range values {
			t.Run(kind.name+"_"+value.name, func(t *testing.T) {
				probe := Probe{Params: []ParamSpec{{Key: "odd", Kind: kind.kind}}}
				params := map[string]any{"odd": value.value}
				if probe.TestParamsAllowed(params) {
					t.Errorf("TestParamsAllowed() accepted kind %q with %T", kind.kind, value.value)
				}
			})
		}
	}
}

func TestHasUNCPathForms(t *testing.T) {
	forms := []struct {
		name  string
		value string
	}{
		{name: "double_backslash", value: `\\server\share`},
		{name: "forward_slashes", value: `//server/share`},
		{name: "backslash_slash", value: `\/server/share`},
		{name: "slash_backslash", value: `/\server\share`},
		{name: "device_unc", value: `\??\UNC\server\share`},
		{name: "slash_device_unc", value: `/??/UNC/server/share`},
		{name: "mixed_device_unc", value: `\??/unc/server/share`},
		{name: "smb_prefix", value: `SMB:\\server\share`},
		{name: "file_prefix", value: `File:/x`},
		{name: "leading_space", value: strings.Repeat(" ", 1) + `\/server/share`},
		{name: "bom", value: strings.Repeat("\uFEFF", 1) + `\??\UNC\server\share`},
	}

	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			text := form.value
			checks := []struct {
				name  string
				value any
			}{
				{name: "alone", value: text},
				{name: "nested_map", value: map[string]any{"b": map[string]any{"p": text}}},
				{name: "interface_list", value: []any{text}},
				{name: "list_of_maps", value: []any{map[string]any{"p": text}}},
				{name: "string_list", value: []string{text}},
				{name: "string_map", value: map[string]string{"p": text}},
				{name: "interface_map", value: map[any]any{1: text}},
				{name: "typed_map_list", value: []map[string]string{{"p": text}}},
				{name: "map_of_lists", value: map[string][]string{"p": {text}}},
				{name: "named_string", value: uncTestString(text)},
				{name: "string_pointer", value: &text},
				{name: "bytes", value: []byte(text)},
			}

			for _, check := range checks {
				t.Run(check.name, func(t *testing.T) {
					if !HasUNCPath(check.value) {
						t.Errorf("HasUNCPath(%#v) = false, want true", check.value)
					}
				})
			}
		})
	}

	falseValues := []struct {
		name  string
		value any
	}{
		{name: "absolute_path", value: "/etc/x"},
		{name: "url", value: "http://192.0.2.1/x"},
		{name: "windows_path", value: "C:\\data"},
		{name: "domain_user", value: "DOMAIN\\user"},
		{name: "internal_double_slash", value: "a//b"},
		{name: "empty", value: ""},
		{name: "nil", value: nil},
		{name: "number", value: 3},
		{name: "unrelated_map", value: map[string]string{"a": "b"}},
	}

	for _, tt := range falseValues {
		t.Run(tt.name, func(t *testing.T) {
			if HasUNCPath(tt.value) {
				t.Errorf("HasUNCPath(%#v) = true, want false", tt.value)
			}
		})
	}
}

// Host-file declaration metadata does not alter the published probe entry.
func TestHostFileMarkerIsNotPublished(t *testing.T) {
	marked := Probe{
		Type: "x",
		Params: []ParamSpec{{
			Key:      "root",
			Kind:     KindString,
			HostFile: true,
		}},
	}
	unmarked := Probe{
		Type: "x",
		Params: []ParamSpec{{
			Key:  "root",
			Kind: KindString,
		}},
	}

	markedJSON, err := json.Marshal(ProbeEntryV2(marked, true))
	if err != nil {
		t.Fatalf("json.Marshal(marked) error: %v", err)
	}
	unmarkedJSON, err := json.Marshal(ProbeEntryV2(unmarked, true))
	if err != nil {
		t.Fatalf("json.Marshal(unmarked) error: %v", err)
	}
	if string(markedJSON) != string(unmarkedJSON) {
		t.Errorf("published entries differ:\nmarked:   %s\nunmarked: %s", markedJSON, unmarkedJSON)
	}
}
