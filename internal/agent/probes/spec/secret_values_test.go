package spec

import (
	"reflect"
	"testing"
)

func ref(name string) string { return "${secret:fleet." + name + "}" }

func notSealed(path string) string { return "secret_not_sealed:" + path }

func TestCheckSecretValues(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]any
		want   string
	}{
		{name: "valid headers", values: map[string]any{"headers": map[string]any{
			"Authorization": ref("a"), "X-Scope-OrgID": "tenant-a",
		}}},
		{name: "readable key lower case", values: map[string]any{"headers": map[string]any{
			"x-scope-orgid": "tenant-a",
		}}},
		{name: "readable key sealed", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": ref("a"),
		}}},
		{name: "empty headers", values: map[string]any{"headers": map[string]any{}}},
		{name: "headers single ref", values: map[string]any{"headers": ref("a")}, want: "param_invalid:headers"},
		{name: "headers nil", values: map[string]any{"headers": nil}, want: "param_invalid:headers"},
		{name: "headers list", values: map[string]any{"headers": []any{}}, want: "param_invalid:headers"},
		{name: "headers string", values: map[string]any{"headers": "clear"}, want: "param_invalid:headers"},
		{name: "clear tenant", values: map[string]any{"headers": map[string]any{
			"X-Tenant": "clear",
		}}, want: notSealed("headers.X-Tenant")},
		{name: "clear authorization", values: map[string]any{"headers": map[string]any{
			"Authorization": "clear",
		}}, want: notSealed("headers.Authorization")},
		{name: "numeric authorization", values: map[string]any{"headers": map[string]any{
			"Authorization": 42,
		}}, want: notSealed("headers.Authorization")},
		{name: "ref with suffix", values: map[string]any{"headers": map[string]any{
			"Authorization": ref("a") + " ",
		}}, want: notSealed("headers.Authorization")},
		{name: "empty org", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": "",
		}}, want: "param_invalid:headers.X-Scope-OrgID"},
		{name: "blank org", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": "  ",
		}}, want: "param_invalid:headers.X-Scope-OrgID"},
		{name: "multiline org", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": "a\nb",
		}}, want: "param_invalid:headers.X-Scope-OrgID"},
		{name: "numeric org", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": 42,
		}}, want: "param_invalid:headers.X-Scope-OrgID"},
		{name: "environment org", values: map[string]any{"headers": map[string]any{
			"X-Scope-OrgID": "${env:X}",
		}}, want: "param_invalid:headers.X-Scope-OrgID"},
		{name: "case duplicate", values: map[string]any{"headers": map[string]any{
			"Authorization": ref("a"), "authorization": ref("b"),
		}}, want: "param_invalid:headers.authorization"},
		{name: "name with space", values: map[string]any{"headers": map[string]any{
			"bad name": ref("a"),
		}}, want: "param_invalid:headers"},
		{name: "empty name", values: map[string]any{"headers": map[string]any{
			"": ref("a"),
		}}, want: "param_invalid:headers"},
		{name: "nested clear tenant", values: map[string]any{"signals": map[string]any{
			"logs": map[string]any{"headers": map[string]any{"X-Tenant": "clear"}},
		}}, want: notSealed("signals.logs.headers.X-Tenant")},
		{name: "nested headers single ref", values: map[string]any{"signals": map[string]any{
			"logs": map[string]any{"headers": ref("a")},
		}}, want: "param_invalid:signals.logs.headers"},
		{name: "nested valid ref", values: map[string]any{"signals": map[string]any{
			"logs": map[string]any{"headers": map[string]any{"Authorization": ref("a")}},
		}}},
		{name: "signals text", values: map[string]any{"signals": "text"}, want: "param_invalid:signals"},
		{name: "logs nil", values: map[string]any{"signals": map[string]any{
			"logs": nil,
		}}, want: "param_invalid:signals.logs"},
		{name: "peers map", values: map[string]any{"peers": map[string]any{}}, want: "param_invalid:peers"},
		{name: "peers text element", values: map[string]any{"peers": []any{"text"}}, want: "param_invalid:peers"},
		{name: "auth code ref", values: map[string]any{"auth": map[string]any{
			"code": ref("a"),
		}}, want: "param_invalid:auth.code"},
		{name: "auth code clear", values: map[string]any{"auth": map[string]any{
			"code": "clear",
		}}, want: notSealed("auth.code")},
		{name: "peer code ref", values: map[string]any{"peers": []any{
			map[string]any{"code": ref("a")},
		}}, want: "param_invalid:peers.code"},
		{name: "resource ref", values: map[string]any{"resource": map[string]any{
			"team": ref("a"),
		}}, want: "param_invalid:resource.team"},
		{name: "resource text", values: map[string]any{"resource": "text"}, want: "param_invalid:resource"},
		{name: "tags ref", values: map[string]any{"tags": []any{ref("a")}}, want: "param_invalid:tags"},
		{name: "endpoint", values: map[string]any{"endpoint": "x"}},
		{name: "main code", values: map[string]any{"main_code": ref("a")}},
		{name: "license scalar", values: map[string]any{"license": "http://x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckSecretValues(specTestParams(), tc.values); got != tc.want {
				t.Fatalf("CheckSecretValues() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSecretRefs(t *testing.T) {
	values := map[string]any{
		"main_code": ref("a"),
		"headers": map[string]any{
			"Authorization": ref("b"),
			"X-Scope-OrgID": "t",
		},
		"signals": map[string]any{"logs": map[string]any{"headers": map[string]any{
			"X-Vendor": ref("c"),
		}}},
		"resource": map[string]any{"team": ref("d")},
	}
	want := []SecretRef{
		{Path: "headers.Authorization", Name: "b"},
		{Path: "main_code", Name: "a"},
		{Path: "signals.logs.headers.X-Vendor", Name: "c"},
	}
	if got := SecretRefs(specTestParams(), values); !reflect.DeepEqual(got, want) {
		t.Fatalf("SecretRefs() = %#v, want %#v", got, want)
	}
}

func TestSecretValuePaths(t *testing.T) {
	values := map[string]any{
		"headers": map[string]any{
			"Authorization": "***",
			"x-scope-orgid": "t",
			"X-Nil":         nil,
		},
		"signals": map[string]any{"metrics": map[string]any{"headers": map[string]any{
			"X-Vendor": "***",
		}}},
	}
	want := []string{"headers.Authorization", "signals.metrics.headers.X-Vendor"}
	if got := SecretValuePaths(specTestParams(), values); !reflect.DeepEqual(got, want) {
		t.Fatalf("SecretValuePaths() = %#v, want %#v", got, want)
	}
}

func TestFleetSecretName(t *testing.T) {
	tests := []struct {
		name     string
		value    any
		wantName string
		wantOK   bool
	}{
		{name: "dots and dashes", value: ref("team-a.prod-east"), wantName: "team-a.prod-east", wantOK: true},
		{name: "prefix", value: "x" + ref("a")},
		{name: "suffix", value: ref("a") + "x"},
		{name: "upper case", value: ref("Team")},
		{name: "leading underscore", value: ref("_team")},
		{name: "non-string", value: 42},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, ok := FleetSecretName(tc.value)
			if ok != tc.wantOK || ok && name != tc.wantName {
				t.Fatalf("FleetSecretName() = %q, %v; want %q, %v", name, ok, tc.wantName, tc.wantOK)
			}
		})
	}
}

func specTestParams() []ParamSpec {
	headers := func(name string) ParamSpec {
		return ParamSpec{
			Key: name, Kind: KindMap, Secret: true, SecretValues: true,
			ReadableKeys: []string{"X-Scope-OrgID"},
		}
	}
	signal := func(name string) ParamSpec {
		return ParamSpec{Key: name, Kind: KindBlock, Fields: []ParamSpec{
			{Key: "interval", Kind: KindDuration},
			headers("headers"),
		}}
	}
	return []ParamSpec{
		{Key: "endpoint", Kind: KindString},
		{Key: "main_code", Kind: KindString, Secret: true},
		headers("headers"),
		{Key: "resource", Kind: KindMap},
		{Key: "tags", Kind: KindStringList},
		{Key: "signals", Kind: KindBlock, Fields: []ParamSpec{signal("logs"), signal("metrics")}},
		{Key: "peers", Kind: KindBlockList, Fields: []ParamSpec{
			{Key: "name", Kind: KindString},
			{Key: "code", Kind: KindString, Secret: true},
		}},
		{Key: "license", Kind: KindBlock, ScalarMeans: "url", Fields: []ParamSpec{
			{Key: "url", Kind: KindString},
		}},
		{Key: "auth", Kind: KindBlock, Fields: []ParamSpec{
			{Key: "code", Kind: KindString, Secret: true},
		}},
	}
}
