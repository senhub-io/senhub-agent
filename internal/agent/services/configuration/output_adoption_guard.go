package configuration

import (
	"sort"
	"strings"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

const (
	// AdoptRefusedFileOnly: the overlay sets or changes a parameter only the local file may hold.
	AdoptRefusedFileOnly = "param_file_only"
	// AdoptRefusedSecretLiteral: a secret parameter carries a value instead of a sealed fleet secret.
	AdoptRefusedSecretLiteral = "secret_not_sealed" // #nosec G101 - a refusal code, not a credential
	// AdoptRefusedUnknownOutput: no specification describes the output type.
	AdoptRefusedUnknownOutput = "param_invalid"
)

// paramClass is what a parameter path resolves to in the output specification.
type paramClass struct {
	known       bool
	secret      bool
	fileOnly    bool
	inbound     bool
	overridable bool
}

func outputParamNamed(params []spec.ParamSpec, key string) (spec.ParamSpec, bool) {
	for _, param := range params {
		if param.Key == key {
			return param, true
		}
	}
	return spec.ParamSpec{}, false
}

func classifyOutputPath(params []spec.ParamSpec, path []string) paramClass {
	var class paramClass

	// Host paths remain protected even below an undeclared map key.
	for _, segment := range path {
		if spec.IsFilePathParam(segment) {
			class.fileOnly = true
		}
	}

	current := params
	for _, segment := range path {
		param, found := outputParamNamed(current, segment)
		if !found {
			break
		}

		class.known = true
		class.secret = param.Secret
		class.overridable = param.AdoptOverridable && !param.Destination
		class.fileOnly = class.fileOnly || param.FileOnly
		class.inbound = class.inbound || param.Inbound
		current = param.Fields
	}

	if !class.known {
		return paramClass{fileOnly: class.fileOnly}
	}
	return class
}

// specAt resolves only the exact path; inherited classifications are insufficient
// when deciding where a sealed secret value must appear.
func specAt(params []spec.ParamSpec, path []string) (spec.ParamSpec, bool) {
	current := params
	for index, segment := range path {
		param, found := outputParamNamed(current, segment)
		if !found {
			return spec.ParamSpec{}, false
		}
		if index == len(path)-1 {
			return param, true
		}
		current = param.Fields
	}
	return spec.ParamSpec{}, false
}

func adoptionPathWith(prefix []string, key string) []string {
	path := make([]string, len(prefix)+1)
	copy(path, prefix)
	path[len(prefix)] = key
	return path
}

func adoptionSortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func diffOutputPaths(prefix []string, local, managed any, out *[][]string) {
	localMap, localIsMap := local.(map[string]any)
	if !localIsMap {
		if raw, ok := local.(map[interface{}]interface{}); ok {
			localMap = make(map[string]any, len(raw))
			for rawKey, value := range raw {
				key, ok := rawKey.(string)
				if !ok {
					continue
				}
				localMap[key] = value
			}
			localIsMap = true
		}
	}

	managedMap, managedIsMap := managed.(map[string]any)
	if local == nil && managedIsMap {
		localMap, localIsMap = map[string]any{}, true
	}
	if managed == nil && localIsMap {
		managedMap, managedIsMap = map[string]any{}, true
	}
	if localIsMap && managedIsMap {
		keySet := make(map[string]struct{}, len(localMap)+len(managedMap))
		for key := range localMap {
			keySet[key] = struct{}{}
		}
		for key := range managedMap {
			keySet[key] = struct{}{}
		}

		keys := make([]string, 0, len(keySet))
		for key := range keySet {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		for _, key := range keys {
			diffOutputPaths(adoptionPathWith(prefix, key), localMap[key], managedMap[key], out)
		}
		return
	}

	if !sameParamValue(local, managed) {
		*out = append(*out, append([]string(nil), prefix...))
		if localIsMap {
			for _, key := range adoptionSortedKeys(localMap) {
				diffOutputPaths(adoptionPathWith(prefix, key), localMap[key], nil, out)
			}
		}
		if managedIsMap {
			for _, key := range adoptionSortedKeys(managedMap) {
				diffOutputPaths(adoptionPathWith(prefix, key), nil, managedMap[key], out)
			}
		}
	}
}

// OutputAdoptionRefusal says why the managed definition o may not replace the local output local (nil when o adds an output no file defines), or "" when it may. Fail closed: a parameter no specification marks AdoptOverridable is protected.
func OutputAdoptionRefusal(local *StorageConfig, o extension.ManagedOutput, configPath string) string {
	if local != nil && local.Name != o.Type {
		return AdoptRefusedTypeMismatch
	}

	out, ok := outputspec.For(o.Type)
	if !ok {
		if len(o.Params) == 0 {
			return ""
		}
		return AdoptRefusedUnknownOutput
	}

	var checkSecret func(path []string, value any) string
	checkSecret = func(path []string, value any) string {
		class := classifyOutputPath(out.Params, path)
		if class.known && class.secret {
			if _, exact := specAt(out.Params, path); exact {
				text, isString := value.(string)
				if !isString || strings.TrimSpace(text) != text || fleetSecretRefPattern == nil || !fleetSecretRefPattern.MatchString(text) {
					return AdoptRefusedSecretLiteral
				}
				return ""
			}
		}

		switch typed := value.(type) {
		case map[string]any:
			for _, key := range adoptionSortedKeys(typed) {
				if refusal := checkSecret(adoptionPathWith(path, key), typed[key]); refusal != "" {
					return refusal
				}
			}
		case []any:
			// Secret specifications describe named parameters, not array elements.
			return ""
		}
		return ""
	}

	for _, key := range adoptionSortedKeys(o.Params) {
		if refusal := checkSecret([]string{key}, o.Params[key]); refusal != "" {
			return refusal
		}
	}

	localParams := map[string]any{}
	if local != nil {
		for key, value := range local.Params {
			localParams[key] = value
		}
	}

	var changed [][]string
	for _, key := range adoptionSortedKeys(o.Params) {
		diffOutputPaths([]string{key}, localParams[key], o.Params[key], &changed)
	}

	for _, path := range changed {
		class := classifyOutputPath(out.Params, path)
		if class.fileOnly || class.inbound {
			return AdoptRefusedFileOnly
		}
	}

	retained := false
	if local != nil {
		_, bearing, readable := reportedOutputs(configPath)
		list, listed := bearing[local.Name]
		if !readable || !listed {
			// An unreadable report must not make local secrets look disposable.
			retained = true
		} else {
			for _, name := range list {
				if _, supplied := o.Params[name]; !supplied {
					retained = true
					break
				}
			}
		}

		for _, param := range out.Params {
			if !param.Secret {
				continue
			}
			value, present := local.Params[param.Key]
			if !present || value == nil {
				continue
			}
			if _, supplied := o.Params[param.Key]; !supplied {
				retained = true
				break
			}
		}
	}

	if retained {
		for _, path := range changed {
			class := classifyOutputPath(out.Params, path)
			if class.secret {
				continue
			}
			if !class.overridable {
				return AdoptRefusedRetargetSecret
			}
		}
	}

	return ""
}
