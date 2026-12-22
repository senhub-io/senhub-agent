package spec

import (
	"strings"
	"testing"
)

func schemaTestFloat(v float64) *float64 {
	return &v
}

func TestSchemaProblems(t *testing.T) {
	tests := []struct {
		name     string
		params   []ParamSpec
		want     int
		wantPath string
	}{
		{
			name: "clean",
			params: []ParamSpec{
				{Key: "mode", Kind: KindString, Pattern: "[a-z]+"},
				{
					Key: "port", Kind: KindInt,
					Min: schemaTestFloat(1), Max: schemaTestFloat(65535),
					ShowWhen: []Condition{{Key: "mode", Values: []string{"advanced"}}},
				},
				{
					Key: "tls", Kind: KindBlock,
					Fields: []ParamSpec{{Key: "ca", Kind: KindString, Pattern: "[a-z]+"}},
				},
			},
		},
		{
			name:     "unknown top level group",
			params:   []ParamSpec{{Key: "interval", Kind: KindDuration, Group: "schema-problems-test-missing-group"}},
			want:     1,
			wantPath: "interval",
		},
		{
			name:     "min on string",
			params:   []ParamSpec{{Key: "name", Kind: KindString, Min: schemaTestFloat(1)}},
			want:     1,
			wantPath: "name",
		},
		{
			name:     "max on bool",
			params:   []ParamSpec{{Key: "enabled", Kind: KindBool, Max: schemaTestFloat(1)}},
			want:     1,
			wantPath: "enabled",
		},
		{
			name: "min greater than max",
			params: []ParamSpec{{
				Key: "port", Kind: KindInt,
				Min: schemaTestFloat(10), Max: schemaTestFloat(5),
			}},
			want:     1,
			wantPath: "port",
		},
		{
			name:     "pattern on int",
			params:   []ParamSpec{{Key: "port", Kind: KindInt, Pattern: "[0-9]+"}},
			want:     1,
			wantPath: "port",
		},
		{
			name:     "invalid pattern",
			params:   []ParamSpec{{Key: "name", Kind: KindString, Pattern: "["}},
			want:     1,
			wantPath: "name",
		},
		{
			name: "show when key is not a sibling",
			params: []ParamSpec{{
				Key: "interval", Kind: KindDuration,
				ShowWhen: []Condition{{Key: "missing", Values: []string{"advanced"}}},
			}},
			want:     1,
			wantPath: "interval",
		},
		{
			name: "show when has no values",
			params: []ParamSpec{
				{Key: "mode", Kind: KindString},
				{
					Key: "interval", Kind: KindDuration,
					ShowWhen: []Condition{{Key: "mode"}},
				},
			},
			want:     1,
			wantPath: "interval",
		},
		{
			name: "nested invalid pattern",
			params: []ParamSpec{{
				Key: "tls", Kind: KindBlock,
				Fields: []ParamSpec{{Key: "ca", Kind: KindString, Pattern: "["}},
			}},
			want:     1,
			wantPath: "tls.ca",
		},
		{
			name: "nested group is ignored",
			params: []ParamSpec{{
				Key: "tls", Kind: KindBlock,
				Fields: []ParamSpec{{
					Key: "ca", Kind: KindString, Group: "schema-problems-test-missing-group",
				}},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := SchemaProblems(tt.params)
			if len(problems) != tt.want {
				t.Fatalf("SchemaProblems() returned %d problems %q, want %d", len(problems), problems, tt.want)
			}
			if tt.want == 0 {
				if problems != nil {
					t.Fatalf("SchemaProblems() = %q, want nil", problems)
				}
				return
			}
			if !strings.Contains(problems[0], tt.wantPath) {
				t.Errorf("SchemaProblems() problem %q does not contain path %q", problems[0], tt.wantPath)
			}
		})
	}
}

func TestSchemaProblemsSecretValues(t *testing.T) {
	tests := []struct {
		name       string
		params     []ParamSpec
		wantCount  int
		wantPrefix string
	}{
		{
			name: "marked secret map",
			params: []ParamSpec{
				{Key: "headers", Kind: KindMap, Secret: true, SecretValues: true},
			},
		},
		{
			name: "secret values without secret",
			params: []ParamSpec{
				{Key: "headers", Kind: KindMap, SecretValues: true},
			},
			wantCount:  1,
			wantPrefix: "headers:",
		},
		{
			name: "secret values on secret string",
			params: []ParamSpec{
				{Key: "headers", Kind: KindString, Secret: true, SecretValues: true},
			},
			wantCount:  1,
			wantPrefix: "headers:",
		},
		{
			name: "marked secret map in block fields",
			params: []ParamSpec{
				{
					Key:  "signals",
					Kind: KindBlock,
					Fields: []ParamSpec{
						{Key: "headers", Kind: KindMap, Secret: true, SecretValues: true},
					},
				},
			},
		},
		{
			name: "marked secret map in block list fields",
			params: []ParamSpec{
				{
					Key:  "peers",
					Kind: KindBlockList,
					Fields: []ParamSpec{
						{Key: "headers", Kind: KindMap, Secret: true, SecretValues: true},
					},
				},
			},
			wantCount:  1,
			wantPrefix: "peers.headers:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SchemaProblems(tt.params)
			if len(got) != tt.wantCount {
				t.Fatalf("SchemaProblems() returned %d problems %q, want %d", len(got), got, tt.wantCount)
			}
			if tt.wantCount > 0 && !strings.HasPrefix(got[0], tt.wantPrefix) {
				t.Errorf("SchemaProblems()[0] = %q, want prefix %q", got[0], tt.wantPrefix)
			}
		})
	}
}
