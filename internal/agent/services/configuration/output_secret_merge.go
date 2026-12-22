package configuration

import (
	"sort"
	"strings"

	"senhub-agent.go/internal/agent/probes/spec"
)

// mergeAdoptedParams preserves local secrets that a managed adoption omits.
func mergeAdoptedParams(params []spec.ParamSpec, local, managed map[string]any) (merged map[string]any, kept []string) {
	merged = make(map[string]any, len(local)+len(managed))
	for key, value := range local {
		merged[key] = value
	}

	for _, key := range adoptionSortedKeys(local) {
		if _, supplied := managed[key]; supplied {
			continue
		}
		p, _ := spec.ParamNamed(params, key)
		_, _ = keptSecrets(p, key, key, local[key], &kept)
	}

	for _, key := range adoptionSortedKeys(managed) {
		p, _ := spec.ParamNamed(params, key)
		merged[key] = mergeAdoptedValue(p, key, key, local[key], managed[key], &kept)
	}

	sort.Strings(kept)
	return merged, kept
}

// mergeAdoptedValue reports local secrets that cannot be matched to managed values.
func mergeAdoptedValue(p spec.ParamSpec, path, key string, local, managed any, kept *[]string) any {
	localMap, localIsMap := local.(map[string]any)
	managedMap, managedIsMap := managed.(map[string]any)

	if p.SecretValues && localIsMap && managedIsMap {
		return mergeAdoptedSecretValues(p, path, localMap, managedMap, kept)
	}
	if localIsMap && managedIsMap {
		return mergeAdoptedMaps(p, path, localMap, managedMap, kept)
	}
	if managed == nil {
		value, ok := keptSecrets(p, path, key, local, kept)
		if ok {
			return value
		}
		return nil
	}

	if secretMergeContainer(local) &&
		(specHasSecret(p, local) || valueHasSecret(key, local)) &&
		!sameParamValue(local, managed) {
		*kept = append(*kept, path)
	}
	return managed
}

func mergeAdoptedSecretValues(p spec.ParamSpec, path string, local, managed map[string]any, kept *[]string) map[string]any {
	merged := make(map[string]any, len(local)+len(managed))
	for _, name := range adoptionSortedKeys(managed) {
		merged[secretMergeLocalSpelling(local, name)] = managed[name]
	}
	for _, name := range adoptionSortedKeys(local) {
		if secretMergeHasName(managed, name) {
			continue
		}
		merged[name] = local[name]
		if local[name] != nil && !p.ReadableKey(name) {
			*kept = append(*kept, secretMergeChildPath(path, name))
		}
	}
	return merged
}

func mergeAdoptedMaps(p spec.ParamSpec, path string, local, managed map[string]any, kept *[]string) map[string]any {
	merged := make(map[string]any, len(local)+len(managed))
	for _, key := range adoptionSortedKeys(managed) {
		field, _ := spec.ParamNamed(p.Fields, key)
		merged[key] = mergeAdoptedValue(
			field,
			secretMergeChildPath(path, key),
			key,
			local[key],
			managed[key],
			kept,
		)
	}
	for _, key := range adoptionSortedKeys(local) {
		if _, supplied := managed[key]; supplied {
			continue
		}
		field, _ := spec.ParamNamed(p.Fields, key)
		value, ok := keptSecrets(field, secretMergeChildPath(path, key), key, local[key], kept)
		if ok {
			merged[key] = value
		}
	}
	return merged
}

// keptSecrets prunes local values to material that must survive adoption.
func keptSecrets(p spec.ParamSpec, path, key string, v any, kept *[]string) (any, bool) {
	if v == nil {
		return nil, false
	}

	if values, ok := v.(map[string]any); ok && p.SecretValues {
		copied := make(map[string]any, len(values))
		for _, name := range adoptionSortedKeys(values) {
			copied[name] = values[name]
			if values[name] != nil && !p.ReadableKey(name) {
				*kept = append(*kept, secretMergeChildPath(path, name))
			}
		}
		return copied, len(copied) != 0
	}

	if p.Secret || reportSecretKey(key) {
		*kept = append(*kept, path)
		return v, true
	}

	switch value := v.(type) {
	case map[string]any:
		merged := make(map[string]any)
		for _, childKey := range adoptionSortedKeys(value) {
			field, _ := spec.ParamNamed(p.Fields, childKey)
			child, ok := keptSecrets(
				field,
				secretMergeChildPath(path, childKey),
				childKey,
				value[childKey],
				kept,
			)
			if ok {
				merged[childKey] = child
			}
		}
		return merged, len(merged) != 0

	case []any:
		if specHasSecret(p, value) || valueHasSecret(key, value) {
			*kept = append(*kept, path)
			return v, true
		}
		return nil, false

	default:
		if valueHasSecret(key, value) {
			*kept = append(*kept, path)
			return v, true
		}
		return nil, false
	}
}

// localSecretPaths lists the secret inputs a replacement definition must supply.
func localSecretPaths(params []spec.ParamSpec, raw map[string]any) []string {
	unique := make(map[string]struct{})
	for _, name := range secretBearingParams(params, raw) {
		p, _ := spec.ParamNamed(params, name)
		value := raw[name]
		if !spec.HoldsSecretValues(p) {
			unique[name] = struct{}{}
			continue
		}

		for _, path := range spec.SecretValuePaths(params, map[string]any{name: value}) {
			unique[path] = struct{}{}
		}
		without := withoutSecretValues(p, value)
		if without != nil && (specHasSecret(p, without) || valueHasSecret(name, without)) {
			unique[name] = struct{}{}
		}
	}

	paths := make([]string, 0, len(unique))
	for path := range unique {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// withoutSecretValues excludes secret-value mappings from the residual secret check.
func withoutSecretValues(p spec.ParamSpec, v any) any {
	if p.SecretValues {
		return nil
	}
	values, ok := v.(map[string]any)
	if !ok {
		return v
	}

	copied := make(map[string]any, len(values))
	for _, key := range adoptionSortedKeys(values) {
		field, _ := spec.ParamNamed(p.Fields, key)
		if field.SecretValues {
			continue
		}
		copied[key] = withoutSecretValues(field, values[key])
	}
	return copied
}

func secretMergeLocalSpelling(local map[string]any, managedName string) string {
	if _, ok := local[managedName]; ok {
		return managedName
	}
	for _, localName := range adoptionSortedKeys(local) {
		if strings.EqualFold(localName, managedName) {
			return localName
		}
	}
	return managedName
}

func secretMergeHasName(values map[string]any, name string) bool {
	for candidate := range values {
		if strings.EqualFold(candidate, name) {
			return true
		}
	}
	return false
}

func secretMergeChildPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func secretMergeContainer(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	default:
		return false
	}
}
