package spec

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type confCase struct {
	Name            string                 `json:"name"`
	Description     string                 `json:"description"`
	Schema          json.RawMessage        `json:"schema"`
	Values          map[string]interface{} `json:"values"`
	ExpectedFields  []string               `json:"expected_fields"`
	ExpectedErrors  []confExpectedError    `json:"expected_errors"`
	ExpectedPayload map[string]interface{} `json:"expected_payload"`
}

type confExpectedError struct {
	Key  string `json:"key"`
	Rule string `json:"rule"`
}

var confTopLevelKeys = []string{
	"name",
	"description",
	"schema",
	"values",
	"expected_fields",
	"expected_errors",
	"expected_payload",
}

var confBracketIndex = regexp.MustCompile(`\[[0-9]+\]`)

func TestConformanceCasesAreWellFormed(t *testing.T) {
	paths, err := filepath.Glob("testdata/conformance/*.json")
	if err != nil {
		t.Fatalf("glob conformance cases: %v", err)
	}
	if len(paths) < 6 {
		t.Fatalf("found %d conformance cases, want at least 6", len(paths))
	}

	seenNames := make(map[string]string)
	for _, path := range paths {
		path := path
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path) // #nosec G304 - the repository's own test data
			if err != nil {
				t.Fatalf("read case: %v", err)
			}

			var tc confCase
			confDecodeStrict(t, data, &tc)

			var raw map[string]json.RawMessage
			if err := json.Unmarshal(data, &raw); err != nil {
				t.Fatalf("decode raw case: %v", err)
			}
			for _, key := range confTopLevelKeys {
				if _, ok := raw[key]; !ok {
					t.Errorf("missing top-level key %q", key)
				}
			}

			if tc.Name == "" {
				t.Errorf("case name is empty")
			} else if previous, ok := seenNames[tc.Name]; ok {
				t.Errorf("case name %q is also used by %s", tc.Name, previous)
			} else {
				seenNames[tc.Name] = filepath.Base(path)
			}

			params := confSchemaParams(t, tc.Schema)
			if len(params) == 0 {
				t.Fatalf("schema params are empty")
			}
			confCheckKinds(t, params, "")
			if problems := SchemaProblems(params); len(problems) != 0 {
				t.Errorf("schema problems: %v", problems)
			}

			for _, path := range tc.ExpectedFields {
				if !confResolves(params, path) {
					t.Errorf("expected field %q does not resolve to a parameter", path)
				}
			}

			expectedSet := make(map[string]struct{})
			for _, expected := range tc.ExpectedErrors {
				path := confBracketIndex.ReplaceAllString(expected.Key, "")
				if !confResolves(params, path) {
					t.Errorf("expected error key %q does not resolve to a parameter", expected.Key)
				}
				if !confRuleAllowed(expected.Rule) {
					t.Errorf("expected error %q has unknown rule %q", expected.Key, expected.Rule)
				}
				expectedSet[expected.Key] = struct{}{}
			}

			for key := range tc.ExpectedPayload {
				if !confResolves(params, key) {
					t.Errorf("payload key %q does not resolve to a parameter", key)
				}
			}

			probe := Probe{Type: "conformance", Params: params}
			problems := probe.CheckParams(confSecretValues(tc.Values))

			actualSet := make(map[string]struct{})
			actualByKey := make(map[string][]SpecProblem)
			for _, problem := range problems {
				actualSet[problem.Key] = struct{}{}
				actualByKey[problem.Key] = append(actualByKey[problem.Key], problem)
			}

			actualKeys := confSortedKeys(actualSet)
			expectedKeys := confSortedKeys(expectedSet)
			if !reflect.DeepEqual(actualKeys, expectedKeys) {
				t.Errorf("problem keys = %v, expected error keys = %v", actualKeys, expectedKeys)
			}

			for _, expected := range tc.ExpectedErrors {
				if !confRuleAllowed(expected.Rule) {
					continue
				}
				matched := false
				var messages []string
				for _, problem := range actualByKey[expected.Key] {
					messages = append(messages, problem.Message)
					if confRuleMatchesProblem(problem, expected.Rule) {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("expected error %q with rule %q does not match problem message %q", expected.Key, expected.Rule, strings.Join(messages, "; "))
				}
			}
		})
	}
}

func confDecodeStrict(t *testing.T, data []byte, dst interface{}) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		t.Fatalf("strict decode: %v", err)
	}
	var extra interface{}
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			t.Fatalf("strict decode: multiple JSON values")
		}
		t.Fatalf("strict decode trailing data: %v", err)
	}
}

func confSchemaParams(t *testing.T, raw json.RawMessage) []ParamSpec {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("decode schema object: %v", err)
	}
	if _, ok := object["mode"]; ok {
		var schema CatalogOutputV2
		confDecodeStrict(t, raw, &schema)
		return schema.Params
	}
	var schema CatalogProbeV2
	confDecodeStrict(t, raw, &schema)
	return schema.Params
}

func confCheckKinds(t *testing.T, params []ParamSpec, prefix string) {
	t.Helper()
	for _, param := range params {
		path := param.Key
		if prefix != "" {
			path = prefix + "." + param.Key
		}
		switch param.Kind {
		case KindString, KindInt, KindFloat, KindBool, KindDuration, KindStringList, KindBlock, KindMap, KindBlockList:
		default:
			t.Errorf("parameter %q has unknown kind %q", path, param.Kind)
		}
		confCheckKinds(t, param.Fields, path)
	}
}

func confResolves(params []ParamSpec, path string) bool {
	if path == "" {
		return false
	}
	segments := strings.Split(path, ".")
	for i, segment := range segments {
		if segment == "" {
			return false
		}
		found := false
		for _, param := range params {
			if param.Key != segment {
				continue
			}
			found = true
			if i == len(segments)-1 {
				return true
			}
			params = param.Fields
			break
		}
		if !found {
			return false
		}
	}
	return false
}

func confRuleAllowed(rule string) bool {
	switch rule {
	case "required", "enum", "min", "max", "pattern", "kind":
		return true
	default:
		return false
	}
}

func confRuleMatchesProblem(problem SpecProblem, rule string) bool {
	if rule == "required" {
		return problem.Kind == ProblemMissing
	}
	if problem.Kind != ProblemShape {
		return false
	}
	switch rule {
	case "min":
		return strings.Contains(problem.Message, "must be at least")
	case "max":
		return strings.Contains(problem.Message, "must be at most")
	case "pattern":
		return strings.Contains(problem.Message, "must match")
	case "enum":
		return strings.Contains(problem.Message, "one of")
	case "kind":
		return !strings.Contains(problem.Message, "must be at least") &&
			!strings.Contains(problem.Message, "must be at most") &&
			!strings.Contains(problem.Message, "must match") &&
			!strings.Contains(problem.Message, "one of")
	default:
		return false
	}
}

func confSecretValues(values map[string]interface{}) map[string]interface{} {
	copied := confCopyValue(values)
	return copied.(map[string]interface{})
}

func confCopyValue(value interface{}) interface{} {
	switch value := value.(type) {
	case map[string]interface{}:
		if len(value) == 1 {
			if name, ok := value["secret"].(string); ok {
				return "${secret:fleet." + name + "}"
			}
		}
		copied := make(map[string]interface{}, len(value))
		for key, item := range value {
			copied[key] = confCopyValue(item)
		}
		return copied
	case []interface{}:
		copied := make([]interface{}, len(value))
		for i, item := range value {
			copied[i] = confCopyValue(item)
		}
		return copied
	default:
		return value
	}
}

func confSortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
