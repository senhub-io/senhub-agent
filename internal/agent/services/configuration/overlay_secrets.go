package configuration

import (
	"fmt"
	"regexp"
	"strings"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration/secret"
)

var fleetSecretRefPattern = regexp.MustCompile(`^\$\{secret:fleet\.([a-z0-9][a-z0-9._-]{0,63})\}$`)

// resolveSecretFunc is secret.Resolve; a variable so tests can stub the backend.
var resolveSecretFunc = secret.Resolve

// resolveManagedParams resolves only exact "${secret:fleet.<name>}" references in
// the top‑level string values of the given map. Any other string containing "${"
// (including inside lists or maps) is rejected.
func resolveManagedParams(in map[string]any) (ProbeConfigParams, error) {
	out := make(ProbeConfigParams, len(in))
	for k, v := range in {
		switch val := v.(type) {
		case string:
			if matches := fleetSecretRefPattern.FindStringSubmatch(val); matches != nil {
				name := matches[1]
				resolved, err := resolveSecretFunc("fleet."+name, "", false)
				if err != nil {
					return nil, fmt.Errorf("managed parameter %q: unresolved fleet secret: %w", k, err)
				}
				// Masked in every log line from now on, as for a file reference.
				RecordSubstituted(resolved)
				out[k] = resolved
			} else if strings.Contains(val, "${") {
				return nil, fmt.Errorf("managed parameter %q: only ${secret:fleet.<name>} references are allowed", k)
			} else {
				out[k] = val
			}
		default:
			if containsSecretRef(v) {
				return nil, fmt.Errorf("managed parameter %q: only ${secret:fleet.<name>} references are allowed", k)
			}
			out[k] = v
		}
	}
	return out, nil
}

// containsSecretRef recursively checks whether a value contains a string with "${".
func containsSecretRef(v any) bool {
	switch val := v.(type) {
	case string:
		return strings.Contains(val, "${")
	case []any:
		for _, elem := range val {
			if containsSecretRef(elem) {
				return true
			}
		}
	case map[string]any:
		for key, elem := range val {
			if strings.Contains(key, "${") || containsSecretRef(elem) {
				return true
			}
		}
	case []string:
		for _, s := range val {
			if strings.Contains(s, "${") {
				return true
			}
		}
	}
	return false
}

// resolveManagedOutputParams resolves managed values according to the output specification.
func resolveManagedOutputParams(params []spec.ParamSpec, in map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(in))
	plain := make(map[string]any)

	childPath := func(path, key string) string {
		if path == "" {
			return key
		}
		return path + "." + key
	}

	var copyValue func(string, spec.ParamSpec, any) (any, error)
	copyValue = func(path string, param spec.ParamSpec, value any) (any, error) {
		if param.SecretValues {
			mapping, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("managed parameter %q: secret values must be a map", path)
			}
			return resolveSecretMapping(path, mapping)
		}

		if mapping, ok := value.(map[string]any); ok {
			copied := make(map[string]any, len(mapping))
			for _, key := range adoptionSortedKeys(mapping) {
				path := childPath(path, key)
				field, found := spec.ParamNamed(param.Fields, key)
				if found {
					resolved, err := copyValue(path, field, mapping[key])
					if err != nil {
						return nil, err
					}
					copied[key] = resolved
					continue
				}
				if containsSecretRef(mapping[key]) {
					return nil, fmt.Errorf("managed parameter %q: only ${secret:fleet.<name>} references are allowed", path)
				}
				copied[key] = mapping[key]
			}
			return copied, nil
		}

		if containsSecretRef(value) {
			return nil, fmt.Errorf("managed parameter %q: only ${secret:fleet.<name>} references are allowed", path)
		}
		return value, nil
	}

	for _, key := range adoptionSortedKeys(in) {
		param, found := spec.ParamNamed(params, key)
		if found && spec.HoldsSecretValues(param) {
			resolved, err := copyValue(key, param, in[key])
			if err != nil {
				return nil, err
			}
			out[key] = resolved
			continue
		}
		plain[key] = in[key]
	}

	resolved, err := resolveManagedParams(plain)
	if err != nil {
		return nil, err
	}
	for key, value := range resolved {
		out[key] = value
	}
	return out, nil
}

// resolveSecretMapping resolves and validates each entry of a secret mapping.
func resolveSecretMapping(path string, in map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for _, key := range adoptionSortedKeys(in) {
		entryPath := key
		if path != "" {
			entryPath = path + "." + key
		}
		value := in[key]

		if name, sealed := spec.FleetSecretName(value); sealed {
			resolved, err := resolveSecretFunc("fleet."+name, "", false)
			if err != nil {
				return nil, fmt.Errorf("managed parameter %q: unresolved fleet secret: %w", entryPath, err)
			}
			RecordSubstituted(resolved)
			if !spec.ValidSecretValue(resolved) {
				return nil, fmt.Errorf("managed parameter %q: invalid resolved secret value", entryPath)
			}
			out[key] = resolved
			continue
		}

		if containsSecretRef(value) {
			return nil, fmt.Errorf("managed parameter %q: only ${secret:fleet.<name>} references are allowed", entryPath)
		}
		text, ok := value.(string)
		if !ok || !spec.ValidSecretValue(text) {
			return nil, fmt.Errorf("managed parameter %q: secret value must be a valid string", entryPath)
		}
		out[key] = text
	}
	return out, nil
}
