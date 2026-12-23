package spec

import (
	"reflect"
	"testing"
)

func aliasTestParams() []ParamSpec {
	return []ParamSpec{
		{Key: "per_database", Kind: KindBool, AlsoAccepts: []string{"expose_per_database"}},
		{Key: "per_table", Kind: KindBool, AlsoAccepts: []string{"table_metrics"}},
		{
			Key:          "top_n_tables",
			Kind:         KindInt,
			AlsoAccepts:  []string{"expose_top_tables"},
			AliasTurnsOn: map[string]string{"expose_top_tables": "per_table"},
		},
		{Key: "host", Kind: KindString},
	}
}

func TestWithoutOtherNames(t *testing.T) {
	params := aliasTestParams()
	tests := []struct {
		name    string
		local   map[string]any
		managed map[string]any
		want    map[string]any
	}{
		{
			name:    "managed alias removes local key",
			local:   map[string]any{"per_database": true},
			managed: map[string]any{"expose_per_database": true},
			want:    map[string]any{},
		},
		{
			name:    "managed key removes local alias",
			local:   map[string]any{"expose_per_database": true},
			managed: map[string]any{"per_database": true},
			want:    map[string]any{},
		},
		{
			name:    "same key on both sides stays",
			local:   map[string]any{"per_database": true},
			managed: map[string]any{"per_database": false},
			want:    map[string]any{"per_database": true},
		},
		{
			name:    "same alias on both sides stays",
			local:   map[string]any{"expose_per_database": true},
			managed: map[string]any{"expose_per_database": false},
			want:    map[string]any{"expose_per_database": true},
		},
		{
			name:    "unmanaged parameter alias stays",
			local:   map[string]any{"expose_per_database": true},
			managed: map[string]any{"host": "db"},
			want:    map[string]any{"expose_per_database": true},
		},
		{
			name:    "positive local alias turns on sibling",
			local:   map[string]any{"expose_top_tables": 9},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{"per_table": true},
		},
		{
			name: "local sibling prevents turn on",
			local: map[string]any{
				"expose_top_tables": 9,
				"per_table":         false,
			},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{"per_table": false},
		},
		{
			name:    "managed sibling prevents turn on",
			local:   map[string]any{"expose_top_tables": 9},
			managed: map[string]any{"top_n_tables": 5, "per_table": false},
			want:    map[string]any{},
		},
		{
			name:    "managed sibling alias prevents turn on",
			local:   map[string]any{"expose_top_tables": 9},
			managed: map[string]any{"top_n_tables": 5, "table_metrics": true},
			want:    map[string]any{},
		},
		{
			name:    "zero local alias does not turn on sibling",
			local:   map[string]any{"expose_top_tables": 0},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{},
		},
		{
			name: "positive managed alias removes local key and sibling",
			local: map[string]any{
				"top_n_tables": 5,
				"per_table":    true,
			},
			managed: map[string]any{"expose_top_tables": 9},
			want:    map[string]any{},
		},
		{
			name: "managed sibling preserves local sibling",
			local: map[string]any{
				"top_n_tables": 5,
				"per_table":    true,
			},
			managed: map[string]any{"expose_top_tables": 9, "per_table": false},
			want:    map[string]any{"per_table": true},
		},
		{
			name: "zero managed alias preserves sibling",
			local: map[string]any{
				"top_n_tables": 5,
				"per_table":    true,
			},
			managed: map[string]any{"expose_top_tables": 0},
			want:    map[string]any{"per_table": true},
		},
		{
			name:    "positive managed alias removes sibling alias",
			local:   map[string]any{"table_metrics": true},
			managed: map[string]any{"expose_top_tables": 9},
			want:    map[string]any{},
		},
		{
			name:    "whole JSON float turns on sibling",
			local:   map[string]any{"expose_top_tables": float64(9)},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{"per_table": true},
		},
		{
			name:    "positive text local alias turns on sibling",
			local:   map[string]any{"expose_top_tables": "9"},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{"per_table": true},
		},
		{
			name:    "zero text local alias does not turn on sibling",
			local:   map[string]any{"expose_top_tables": "0"},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{},
		},
		{
			name:    "invalid text local alias does not turn on sibling",
			local:   map[string]any{"expose_top_tables": "many"},
			managed: map[string]any{"top_n_tables": 5},
			want:    map[string]any{},
		},
		{
			name:    "undeclared local key stays",
			local:   map[string]any{"undeclared": 7},
			managed: map[string]any{"top_n_tables": 3},
			want:    map[string]any{"undeclared": 7},
		},
		{
			name:    "nil local returns non-nil empty map",
			local:   nil,
			managed: map[string]any{"top_n_tables": 1},
			want:    map[string]any{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := WithoutOtherNames(params, tt.local, tt.managed)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("WithoutOtherNames() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestWithoutOtherNamesInputsNotModified(t *testing.T) {
	params := aliasTestParams()
	originalParams := aliasTestParams()
	local := map[string]any{
		"expose_top_tables": 9,
		"per_database":      true,
		"host":              "db",
	}
	managed := map[string]any{
		"top_n_tables":        5,
		"expose_per_database": false,
	}
	originalLocal := map[string]any{
		"expose_top_tables": 9,
		"per_database":      true,
		"host":              "db",
	}
	originalManaged := map[string]any{
		"top_n_tables":        5,
		"expose_per_database": false,
	}

	got := WithoutOtherNames(params, local, managed)
	if !reflect.DeepEqual(local, originalLocal) {
		t.Errorf("local modified: got %#v, want %#v", local, originalLocal)
	}
	if !reflect.DeepEqual(managed, originalManaged) {
		t.Errorf("managed modified: got %#v, want %#v", managed, originalManaged)
	}
	if !reflect.DeepEqual(params, originalParams) {
		t.Errorf("params modified: got %#v, want %#v", params, originalParams)
	}
	if got == nil {
		t.Fatal("WithoutOtherNames() returned nil")
	}
	got["injected"] = true
	if _, ok := local["injected"]; ok {
		t.Error("result aliases local map")
	}
}
