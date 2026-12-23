package spec

import (
	"reflect"
	"testing"
)

func TestWithoutOtherNamesNullGivesNoValue(t *testing.T) {
	tests := []struct {
		name    string
		local   map[string]any
		managed map[string]any
		want    map[string]any
	}{
		{
			name:    "canonical_null_keeps_other_name",
			local:   map[string]any{"expose_top_tables": 5},
			managed: map[string]any{"top_n_tables": nil},
			want:    map[string]any{"expose_top_tables": 5},
		},
		{
			name:    "other_name_null_keeps_canonical",
			local:   map[string]any{"top_n_tables": 5},
			managed: map[string]any{"expose_top_tables": nil},
			want:    map[string]any{"top_n_tables": 5},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := WithoutOtherNames(aliasTestParams(), test.local, test.managed)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("WithoutOtherNames() = %#v, want %#v", got, test.want)
			}
		})
	}
}
