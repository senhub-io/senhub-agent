package spec

import (
	"fmt"
	"regexp"
)

// SchemaProblems checks the form metadata of a parameter list at every
// depth and returns one line per problem, prefixed with the dotted path.
// Groups are checked at the top level only, where forms use them.
func SchemaProblems(params []ParamSpec) []string {
	labels := GroupLabels()
	var problems []string

	var walk func(prefix string, ps []ParamSpec, top bool, inList bool)
	walk = func(prefix string, ps []ParamSpec, top bool, inList bool) {
		siblings := make(map[string]struct{}, len(ps))
		for _, p := range ps {
			siblings[p.Key] = struct{}{}
		}

		for _, p := range ps {
			path := p.Key
			if prefix != "" {
				path = prefix + "." + p.Key
			}

			if top && p.Group != "" {
				if _, ok := labels[p.Group]; !ok {
					problems = append(problems, fmt.Sprintf("%s: group %q has no label", path, p.Group))
				}
			}

			if p.SecretValues && !p.Secret {
				problems = append(problems, fmt.Sprintf("%s: secret_values requires secret", path))
			}
			if p.SecretValues && p.Kind != KindMap {
				problems = append(problems, fmt.Sprintf("%s: secret_values is only valid for map, got %q", path, p.Kind))
			}
			if p.SecretValues && inList {
				problems = append(problems, fmt.Sprintf("%s: secret_values is not valid below a block list", path))
			}

			if p.Min != nil || p.Max != nil {
				switch p.Kind {
				case KindInt, KindFloat, KindDuration:
				default:
					problems = append(problems, fmt.Sprintf("%s: min/max are only valid for int, float or duration, got %q", path, p.Kind))
				}
			}
			if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
				problems = append(problems, fmt.Sprintf("%s: min %g is greater than max %g", path, *p.Min, *p.Max))
			}

			if p.Pattern != "" {
				if p.Kind != KindString && p.Kind != KindStringList {
					problems = append(problems, fmt.Sprintf("%s: pattern is only valid for string or string_list, got %q", path, p.Kind))
				}
				if _, err := regexp.Compile("^(?:" + p.Pattern + ")$"); err != nil {
					problems = append(problems, fmt.Sprintf("%s: pattern %q does not compile: %v", path, p.Pattern, err))
				}
			}

			for _, condition := range p.ShowWhen {
				if _, ok := siblings[condition.Key]; !ok {
					problems = append(problems, fmt.Sprintf("%s: show_when key %q is not a sibling parameter", path, condition.Key))
				}
				if len(condition.Values) == 0 {
					problems = append(problems, fmt.Sprintf("%s: show_when key %q has no values", path, condition.Key))
				}
			}

			walk(path, p.Fields, false, inList || p.Kind == KindBlockList)
		}
	}

	walk("", params, true, false)
	return problems
}
