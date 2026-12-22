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

// OutputAdoptionRefusal reports why a managed output may not replace the local output.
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

	if refusal := spec.CheckSecretValues(out.Params, o.Params); refusal != "" {
		return refusal
	}

	for _, key := range adoptionSortedKeys(o.Params) {
		param, found := spec.ParamNamed(out.Params, key)
		if !found || !param.Secret || param.SecretValues {
			continue
		}
		if _, sealed := spec.FleetSecretName(o.Params[key]); !sealed {
			return AdoptRefusedSecretLiteral
		}
	}

	var localParams map[string]any
	values := map[string]any(o.Params)
	var kept []string
	if local != nil {
		localParams = make(map[string]any, len(local.Params))
		for key, value := range local.Params {
			localParams[key] = value
		}
		merged, retained := mergeAdoptedParams(out.Params, localParams, o.Params)
		values = merged
		kept = retained
	}

	var changed [][]string
	for _, key := range adoptionSortedKeys(o.Params) {
		diffOutputPaths([]string{key}, localParams[key], values[key], &changed)
	}

	if o.Enabled && (local != nil || !o.Detached) {
		for _, path := range changed {
			class := classifyOutputPath(out.Params, path)
			if class.fileOnly || class.inbound {
				return AdoptRefusedFileOnly
			}
		}
	} else {
		// Disabled outputs are not instantiated; detached ones were compared with their set-aside files.
		retainedPaths := changed[:0]
		for _, path := range changed {
			class := classifyOutputPath(out.Params, path)
			if !class.fileOnly && !class.inbound {
				retainedPaths = append(retainedPaths, path)
			}
		}
		changed = retainedPaths
	}

	if local != nil {
		_, bearing, readable := reportedOutputs(configPath)
		list, listed := bearing[local.Name]
		if !readable || !listed {
			kept = append(kept, local.Name)
		} else {
			for _, name := range list {
				if _, supplied := o.Params[name]; supplied {
					continue
				}
				covered := false
				for _, path := range kept {
					if path == name || strings.HasPrefix(path, name+".") {
						covered = true
						break
					}
				}
				if !covered {
					kept = append(kept, name)
				}
			}
		}
	}

	if len(kept) != 0 {
		for _, path := range changed {
			class := classifyOutputPath(out.Params, path)
			dotted := strings.Join(path, ".")
			retained := false
			for _, keptPath := range kept {
				if dotted == keptPath {
					retained = true
					break
				}
			}
			if !class.overridable || retained {
				return AdoptRefusedRetargetSecret + ":" + kept[0]
			}
		}
	}

	return ""
}

// sealedAt reports whether the managed parameters hold a sealed fleet
// reference at path or at one of its ancestors: the subtree is then
// replaced by a secret the overlay supplies.
func sealedAt(params map[string]any, path []string) bool {
	var current any = params
	for _, segment := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return false
		}
		value, ok := m[segment]
		if !ok {
			return false
		}
		if text, isString := value.(string); isString && fleetSecretRefPattern.MatchString(text) {
			return true
		}
		current = value
	}
	return false
}
