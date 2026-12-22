package spec

import (
	"regexp"
	"sort"
	"strings"
)

var fleetSecretPattern = regexp.MustCompile(`^\$\{secret:fleet\.([a-z0-9][a-z0-9._-]{0,63})\}$`)
var httpTokenPattern = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// Matching the whole string prevents partially sealed values from looking trustworthy.
func FleetSecretName(v any) (string, bool) {
	s, ok := v.(string)
	if !ok {
		return "", false
	}
	match := fleetSecretPattern.FindStringSubmatch(s)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func (p ParamSpec) ReadableKey(name string) bool {
	for _, readable := range p.ReadableKeys {
		if strings.EqualFold(readable, name) {
			return true
		}
	}
	return false
}

// Canonical keys take precedence when a key and an alias could both match.
func ParamNamed(params []ParamSpec, key string) (ParamSpec, bool) {
	for _, p := range params {
		if p.Key == key {
			return p, true
		}
	}
	for _, p := range params {
		for _, alias := range p.AlsoAccepts {
			if alias == key {
				return p, true
			}
		}
	}
	return ParamSpec{}, false
}

func ValidSecretValue(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func CheckSecretValues(params []ParamSpec, values map[string]any) string {
	for _, key := range sortedValueKeys(values) {
		path := key
		p, ok := ParamNamed(params, key)
		if !ok {
			if code := checkPlainValue(values[key], path, true); code != "" {
				return code
			}
			continue
		}
		if code := checkParamValue(p, values[key], path, true); code != "" {
			return code
		}
	}
	return ""
}

func checkParamValue(p ParamSpec, value any, path string, first bool) string {
	switch {
	case p.SecretValues:
		return checkSecretMapping(p, value, path)
	case p.Secret:
		return checkNestedSecret(value, path, first)
	case p.Kind == KindBlock:
		return checkSecretBlock(p, value, path)
	case p.Kind == KindBlockList:
		return checkBlockList(p, value, path)
	case p.Kind == KindMap:
		return checkMapValue(value, path)
	default:
		return checkPlainValue(value, path, first)
	}
}

func checkSecretMapping(p ParamSpec, value any, path string) string {
	mapping, ok := value.(map[string]any)
	if !ok || mapping == nil {
		return "param_invalid:" + path
	}

	// Case-only duplicates would make credential lookup ambiguous.
	seen := make(map[string]struct{}, len(mapping))
	for _, name := range sortedValueKeys(mapping) {
		entryPath := path + "." + name
		if !httpTokenPattern.MatchString(name) {
			return "param_invalid:" + path
		}
		folded := strings.ToLower(name)
		if _, exists := seen[folded]; exists {
			return "param_invalid:" + entryPath
		}
		seen[folded] = struct{}{}

		entry := mapping[name]
		if _, sealed := FleetSecretName(entry); sealed {
			continue
		}
		if p.ReadableKey(name) {
			s, ok := entry.(string)
			if !ok || !ValidSecretValue(s) || strings.Contains(s, "${") {
				return "param_invalid:" + entryPath
			}
			continue
		}
		return "secret_not_sealed:" + entryPath
	}
	return ""
}

func checkNestedSecret(value any, path string, first bool) string {
	if first || value == nil {
		return ""
	}
	if containsFleetSecret(value) {
		return "param_invalid:" + path
	}
	return "secret_not_sealed:" + path
}

func checkSecretBlock(p ParamSpec, value any, path string) string {
	if value == nil {
		return "param_invalid:" + path
	}
	mapping, ok := value.(map[string]any)
	if !ok {
		if p.ScalarMeans != "" && !containsFleetSecret(value) {
			return ""
		}
		return "param_invalid:" + path
	}
	if mapping == nil {
		return "param_invalid:" + path
	}
	return checkBlockFields(p.Fields, mapping, path)
}

func checkBlockList(p ParamSpec, value any, path string) string {
	items, ok := value.([]any)
	if !ok || items == nil {
		return "param_invalid:" + path
	}
	for _, item := range items {
		mapping, ok := item.(map[string]any)
		if !ok || mapping == nil {
			return "param_invalid:" + path
		}
		// Indexes are deliberately absent from parameter paths.
		if code := checkBlockFields(p.Fields, mapping, path); code != "" {
			return code
		}
	}
	return ""
}

func checkBlockFields(fields []ParamSpec, values map[string]any, path string) string {
	for _, key := range sortedValueKeys(values) {
		entryPath := path + "." + key
		p, ok := ParamNamed(fields, key)
		if !ok {
			if code := checkPlainValue(values[key], entryPath, false); code != "" {
				return code
			}
			continue
		}
		if code := checkParamValue(p, values[key], entryPath, false); code != "" {
			return code
		}
	}
	return ""
}

func checkMapValue(value any, path string) string {
	mapping, ok := value.(map[string]any)
	if !ok || mapping == nil {
		return "param_invalid:" + path
	}
	for _, key := range sortedValueKeys(mapping) {
		if containsFleetSecret(mapping[key]) {
			return "param_invalid:" + path + "." + key
		}
	}
	return ""
}

func checkPlainValue(value any, path string, first bool) string {
	if first {
		if _, sealed := FleetSecretName(value); sealed {
			return ""
		}
	}
	if containsFleetSecret(value) {
		return "param_invalid:" + path
	}
	return ""
}

func containsFleetSecret(value any) bool {
	switch typed := value.(type) {
	case string:
		_, ok := FleetSecretName(typed)
		return ok
	case map[string]any:
		for _, entry := range typed {
			if containsFleetSecret(entry) {
				return true
			}
		}
	case []any:
		for _, entry := range typed {
			if containsFleetSecret(entry) {
				return true
			}
		}
	}
	return false
}

type SecretRef struct {
	Path string
	Name string
}

type secretWalkResult struct {
	refs  []SecretRef
	paths []string
}

func SecretRefs(params []ParamSpec, values map[string]any) []SecretRef {
	result := walkSecretValues(params, values)
	sort.SliceStable(result.refs, func(i, j int) bool {
		if result.refs[i].Path == result.refs[j].Path {
			return result.refs[i].Name < result.refs[j].Name
		}
		return result.refs[i].Path < result.refs[j].Path
	})
	return result.refs
}

func SecretValuePaths(params []ParamSpec, values map[string]any) []string {
	result := walkSecretValues(params, values)
	sort.Strings(result.paths)
	return result.paths
}

// One traversal keeps reference reporting and secret-path reporting consistent.
func walkSecretValues(params []ParamSpec, values map[string]any) secretWalkResult {
	var result secretWalkResult
	for _, key := range sortedValueKeys(values) {
		value := values[key]
		if name, ok := FleetSecretName(value); ok {
			result.refs = append(result.refs, SecretRef{Path: key, Name: name})
		}
		p, ok := ParamNamed(params, key)
		if ok {
			walkSecretParam(p, value, key, &result)
		}
	}
	return result
}

func walkSecretParam(p ParamSpec, value any, path string, result *secretWalkResult) {
	if p.SecretValues {
		walkSecretMapping(p, value, path, result)
		return
	}
	if p.Secret {
		return
	}

	switch p.Kind {
	case KindBlock:
		mapping, ok := value.(map[string]any)
		if ok {
			walkSecretFields(p.Fields, mapping, path, result)
		}
	case KindBlockList:
		items, ok := value.([]any)
		if !ok {
			return
		}
		for _, item := range items {
			mapping, ok := item.(map[string]any)
			if ok {
				walkSecretFields(p.Fields, mapping, path, result)
			}
		}
	}
}

func walkSecretFields(fields []ParamSpec, values map[string]any, path string, result *secretWalkResult) {
	for _, key := range sortedValueKeys(values) {
		p, ok := ParamNamed(fields, key)
		if ok {
			walkSecretParam(p, values[key], path+"."+key, result)
		}
	}
}

func walkSecretMapping(p ParamSpec, value any, path string, result *secretWalkResult) {
	mapping, ok := value.(map[string]any)
	if !ok {
		return
	}
	for _, name := range sortedValueKeys(mapping) {
		entry := mapping[name]
		entryPath := path + "." + name
		if secretName, sealed := FleetSecretName(entry); sealed {
			result.refs = append(result.refs, SecretRef{Path: entryPath, Name: secretName})
		}
		if entry != nil && !p.ReadableKey(name) {
			result.paths = append(result.paths, entryPath)
		}
	}
}

func HoldsSecretValues(p ParamSpec) bool {
	if p.SecretValues {
		return true
	}
	for _, field := range p.Fields {
		if HoldsSecretValues(field) {
			return true
		}
	}
	return false
}

func sortedValueKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
