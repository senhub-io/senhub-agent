package spec

import (
	"strings"
	"testing"
)

func boundsProblemText(problems []SpecProblem) string {
	var out strings.Builder
	for i, problem := range problems {
		if i > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(problem.String())
	}
	return out.String()
}

func TestCheckParamsIntBounds(t *testing.T) {
	min, max := 1.0, 10.0
	probe := Probe{Params: []ParamSpec{{
		Key: "value", Kind: KindInt, Min: &min, Max: &max,
	}}}
	tests := []struct {
		name  string
		value int
		want  string
	}{
		{name: "below", value: 0, want: "must be at least 1"},
		{name: "above", value: 11, want: "must be at most 10"},
		{name: "inside", value: 5},
		{name: "minimum boundary", value: 1},
		{name: "maximum boundary", value: 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := boundsProblemText(probe.CheckParams(map[string]interface{}{"value": tt.value}))
			if tt.want == "" && got != "" {
				t.Fatalf("unexpected problems: %s", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("problems %q do not contain %q", got, tt.want)
			}
		})
	}
}

func TestCheckParamsFloatMax(t *testing.T) {
	max := 2.5
	probe := Probe{Params: []ParamSpec{{Key: "value", Kind: KindFloat, Max: &max}}}
	got := boundsProblemText(probe.CheckParams(map[string]interface{}{"value": 3.0}))
	if !strings.Contains(got, "must be at most 2.5") {
		t.Fatalf("problems %q do not contain the float bound", got)
	}
}

func TestCheckParamsDurationBounds(t *testing.T) {
	max := 60.0
	probe := Probe{Params: []ParamSpec{{Key: "value", Kind: KindDuration, Max: &max}}}
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "above", value: "90s", want: "must be at most 60"},
		{name: "inside", value: "30s"},
		{name: "unparsed duration is left to parser", value: "bogus"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := boundsProblemText(probe.CheckParams(map[string]interface{}{"value": tt.value}))
			if tt.want == "" && got != "" {
				t.Fatalf("unexpected problems: %s", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("problems %q do not contain %q", got, tt.want)
			}
		})
	}
}

func TestCheckParamsPattern(t *testing.T) {
	tests := []struct {
		name    string
		kind    ParamKind
		pattern string
		value   interface{}
		want    string
	}{
		{name: "string match", kind: KindString, pattern: "[a-z]+", value: "abc"},
		{name: "empty string is left unset", kind: KindString, pattern: "[a-z]+", value: ""},
		{name: "string mismatch", kind: KindString, pattern: "[a-z]+", value: "abc1", want: "must match"},
		{name: "single string list value", kind: KindStringList, pattern: "[a-z]+", value: "abc"},
		{name: "list item mismatch", kind: KindStringList, pattern: "[a-z]+", value: []interface{}{"abc", "ABC"}, want: "must match"},
		{name: "invalid schema pattern", kind: KindString, pattern: "[", value: "abc", want: "does not compile"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probe := Probe{Params: []ParamSpec{{
				Key: "value", Kind: tt.kind, Pattern: tt.pattern,
			}}}
			got := boundsProblemText(probe.CheckParams(map[string]interface{}{"value": tt.value}))
			if tt.want == "" && got != "" {
				t.Fatalf("unexpected problems: %s", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("problems %q do not contain %q", got, tt.want)
			}
		})
	}
}

func TestCheckParamsRequiredShowWhen(t *testing.T) {
	newProbe := func() Probe {
		return Probe{Params: []ParamSpec{
			{Key: "version", Kind: KindString, Default: "v2"},
			{Key: "token", Kind: KindString, Required: true, ShowWhen: []Condition{
				{Key: "version", Values: []string{"v3"}},
			}},
		}}
	}
	tests := []struct {
		name   string
		params map[string]interface{}
		want   string
	}{
		{name: "hidden at v2", params: map[string]interface{}{"version": "v2"}},
		{name: "hidden by sibling default", params: map[string]interface{}{}},
		{name: "shown at v3", params: map[string]interface{}{"version": "v3"}, want: "token: required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := boundsProblemText(newProbe().CheckParams(tt.params))
			if tt.want == "" && got != "" {
				t.Fatalf("unexpected problems: %s", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("problems %q do not contain %q", got, tt.want)
			}
		})
	}
}

func TestCheckParamsShowWhenBoolSibling(t *testing.T) {
	probe := Probe{Params: []ParamSpec{
		{Key: "enabled", Kind: KindBool},
		{Key: "token", Kind: KindString, Required: true, ShowWhen: []Condition{
			{Key: "enabled", Values: []string{"true"}},
		}},
	}}
	tests := []struct {
		name    string
		enabled bool
		want    string
	}{
		{name: "condition holds", enabled: true, want: "token: required"},
		{name: "condition fails", enabled: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := boundsProblemText(probe.CheckParams(map[string]interface{}{"enabled": tt.enabled}))
			if tt.want == "" && got != "" {
				t.Fatalf("unexpected problems: %s", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("problems %q do not contain %q", got, tt.want)
			}
		})
	}
}
