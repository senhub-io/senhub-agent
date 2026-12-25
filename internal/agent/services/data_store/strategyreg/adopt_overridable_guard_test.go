package strategyreg

import (
	"slices"
	"sort"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

func adoptOverridableViolations(params []spec.ParamSpec) []string {
	var violations []string

	var walk func([]spec.ParamSpec, string)
	walk = func(params []spec.ParamSpec, prefix string) {
		for _, param := range params {
			path := param.Key
			if prefix != "" {
				path = prefix + "." + param.Key
			}

			if param.AdoptOverridable && (param.Destination || param.Secret || param.Inbound || param.FileOnly) {
				violations = append(violations, path)
			}

			walk(param.Fields, path)
		}
	}

	walk(params, "")
	sort.Strings(violations)
	return violations
}

// TestNoProtectedOutputLeafIsAdoptOverridable locks the adopt_retarget_with_local_secret
// adoption guard so a future output schema cannot make an address or secret mutable by an
// overlay. A field mutable through adoption must never also be an address, secret, inbound
// listener setting, or local file path.
func TestNoProtectedOutputLeafIsAdoptOverridable(t *testing.T) {
	outputs := outputspec.Registered()
	if len(outputs) == 0 {
		t.Fatal("no registered outputs")
	}

	for _, output := range outputs {
		violations := adoptOverridableViolations(output.Params)
		if len(violations) != 0 {
			t.Errorf("output %s has protected adopt-overridable parameters: %s", output.Type, strings.Join(violations, ", "))
		}
	}
}

func TestAdoptOverridableInvariantCatchesProtectedLeaves(t *testing.T) {
	tests := []struct {
		name   string
		params []spec.ParamSpec
		want   []string
	}{
		{
			name: "destination adopt overridable",
			params: []spec.ParamSpec{
				{Key: "endpoint", Destination: true, AdoptOverridable: true},
			},
			want: []string{"endpoint"},
		},
		{
			name: "secret adopt overridable",
			params: []spec.ParamSpec{
				{Key: "token", Secret: true, AdoptOverridable: true},
			},
			want: []string{"token"},
		},
		{
			name: "inbound adopt overridable",
			params: []spec.ParamSpec{
				{Key: "source", Inbound: true, AdoptOverridable: true},
			},
			want: []string{"source"},
		},
		{
			name: "file only adopt overridable",
			params: []spec.ParamSpec{
				{Key: "path", FileOnly: true, AdoptOverridable: true},
			},
			want: []string{"path"},
		},
		{
			name: "destination without adopt overridable",
			params: []spec.ParamSpec{
				{Key: "endpoint", Destination: true},
			},
			want: nil,
		},
		{
			name: "adopt overridable without protection",
			params: []spec.ParamSpec{
				{Key: "interval", AdoptOverridable: true},
			},
			want: nil,
		},
		{
			name: "protected leaf inside adopt overridable block",
			params: []spec.ParamSpec{
				{
					Key:              "block",
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						{Key: "leaf", Destination: true, AdoptOverridable: true},
					},
				},
			},
			want: []string{"block.leaf"},
		},
		// The guard reads each node's own markings, not an ancestor's; an address leaf
		// under an adopt-overridable block remains safe because the block does not cascade.
		{
			name: "destination leaf without adopt overridable inside overridable block",
			params: []spec.ParamSpec{
				{
					Key:              "signals",
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						{Key: "endpoint", Destination: true},
					},
				},
			},
			want: nil,
		},
		{
			name: "intermediate node both protected and adopt overridable",
			params: []spec.ParamSpec{
				{
					Key:              "tls",
					Destination:      true,
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						{Key: "ca_file"},
					},
				},
			},
			want: []string{"tls"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := adoptOverridableViolations(test.params)
			if !slices.Equal(got, test.want) {
				t.Fatalf("violation paths = %v, want %v", got, test.want)
			}
		})
	}
}
