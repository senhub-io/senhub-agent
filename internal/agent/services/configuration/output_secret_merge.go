package configuration

import (
	"sort"
	"strings"

	"senhub-agent.go/internal/agent/probes/spec"
)

// mergeOutputParams preserves local-only configuration while allowing managed output to take precedence.
func mergeOutputParams(params []spec.ParamSpec, local, managed map[string]any) (merged map[string]any, invalid string) {
	localCopy := copiedOutputMap(local)
	managedCopy := copiedOutputMap(managed)
	invalid = ""
	merged = mergeOutputMap(spec.ParamSpec{Fields: params}, localCopy, managedCopy, "", &invalid)
	return merged, invalid
}

// copiedOutputMap keeps recursive merges from mutating or aliasing caller-owned configuration.
func copiedOutputMap(values map[string]any) map[string]any {
	if values == nil {
		return map[string]any{}
	}
	copied, _ := convertMapTypes(values).(map[string]any)
	if copied == nil {
		return map[string]any{}
	}
	return copied
}

// mergeOutputMap retains omitted local settings while applying managed precedence.
func mergeOutputMap(p spec.ParamSpec, local, managed map[string]any, prefix string, invalid *string) map[string]any {
	result := copiedOutputMap(local)
	written := make(map[string]any)
	for _, key := range adoptionSortedKeys(managed) {
		field, declared := spec.ParamNamed(p.Fields, key)
		localValue, exists := result[key]
		if !exists {
			if p.SecretValues {
				_, localValue, exists = foldedOutputValue(result, key)
			} else if declared {
				for _, name := range append([]string{field.Key}, field.AlsoAccepts...) {
					if name == key {
						continue
					}
					if other, sent := managed[name]; sent && !sameParamValue(other, map[string]any{}) {
						continue
					}
					if localValue, exists = result[name]; exists {
						break
					}
				}
			}
		}
		path := joinOutputPath(prefix, key)
		managedValue := managed[key]

		if managedValue == nil {
			noteOutputInvalid(invalid, path)
			continue
		}
		if object, ok := managedValue.(map[string]any); ok {
			merged, write := mergeManagedObject(path, field, localValue, exists, object, invalid)
			if write {
				written[key] = merged
			}
			continue
		}
		if exists {
			if _, ok := localValue.(map[string]any); ok {
				noteOutputInvalid(invalid, path)
				continue
			}
		}
		if _, ok := managedValue.([]any); ok {
			scanListNulls(managedValue, path, invalid)
		}
		written[key] = managedValue
	}
	result = spec.WithoutOtherNames(p.Fields, result, written)
	for _, key := range adoptionSortedKeys(written) {
		setManagedOutputValue(result, key, written[key], p.SecretValues)
	}
	return result
}

func mergeManagedObject(
	path string, field spec.ParamSpec, localValue any, exists bool,
	managed map[string]any, invalid *string,
) (map[string]any, bool) {
	if len(managed) == 0 {
		return nil, false
	}
	var localObject map[string]any
	if exists {
		localObject, _ = localValue.(map[string]any)
	}
	merged := mergeOutputMap(field, localObject, managed, path, invalid)
	return merged, !exists || len(merged) > 0
}

// setManagedOutputValue gives case-insensitive secret names a single managed spelling.
func setManagedOutputValue(result map[string]any, key string, value any, fold bool) {
	if fold {
		for _, candidate := range adoptionSortedKeys(result) {
			if strings.EqualFold(candidate, key) {
				delete(result, candidate)
			}
		}
	}
	result[key] = value
}

// foldedOutputValue keeps secret-name matching case-insensitive without changing ordinary key semantics.
func foldedOutputValue(values map[string]any, key string) (string, any, bool) {
	if value, ok := values[key]; ok {
		return key, value, true
	}
	for _, candidate := range adoptionSortedKeys(values) {
		if strings.EqualFold(candidate, key) {
			return candidate, values[candidate], true
		}
	}
	return "", nil, false
}

// noteOutputInvalid preserves the first failure for deterministic diagnostics.
func noteOutputInvalid(invalid *string, path string) {
	if *invalid == "" {
		*invalid = path
	}
}

// scanListNulls keeps nulls in replacement lists from passing unnoticed.
func scanListNulls(value any, path string, invalid *string) {
	if *invalid != "" {
		return
	}
	switch typed := value.(type) {
	case nil:
		noteOutputInvalid(invalid, path)
	case []any:
		for _, item := range typed {
			scanListNulls(item, path, invalid)
		}
	case map[string]any:
		for _, key := range adoptionSortedKeys(typed) {
			scanListNulls(typed[key], joinOutputPath(path, key), invalid)
		}
	}
}

// joinOutputPath keeps nested diagnostics unambiguous.
func joinOutputPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// outputSecretLeaves identifies the exact local values a managed replacement must preserve.
func outputSecretLeaves(params []spec.ParamSpec, values map[string]any) [][]string {
	unique := make(map[string][]string)
	root := spec.ParamSpec{Fields: params}
	walkOutputSecretObject(root, copiedOutputMap(values), nil, false, unique)

	paths := make([][]string, 0, len(unique))
	for _, path := range unique {
		paths = append(paths, path)
	}
	sort.Slice(paths, func(i, j int) bool {
		return strings.Join(paths[i], ".") < strings.Join(paths[j], ".")
	})
	return paths
}

// walkOutputSecretObject walks declared and undeclared fields with inherited secret state.
func walkOutputSecretObject(p spec.ParamSpec, values map[string]any, prefix []string, inherited bool, unique map[string][]string) {
	for _, key := range adoptionSortedKeys(values) {
		field, declared := spec.ParamNamed(p.Fields, key)
		path := adoptionPathWith(prefix, key)
		walkOutputSecretValue(key, field, declared, values[key], path, inherited, unique)
	}
}

// walkOutputSecretValue marks secret leaves and propagates secret state through objects.
func walkOutputSecretValue(key string, p spec.ParamSpec, declared bool, value any, path []string, inherited bool, unique map[string][]string) {
	if value == nil {
		return
	}
	ownSecret := !p.SecretValues && (p.Secret || reportSecretKey(key))
	marked := inherited || ownSecret
	if object, ok := value.(map[string]any); ok {
		if ownSecret {
			addOutputSecretPath(unique, path)
		}
		if p.SecretValues && !marked {
			addOutputSecretValueNames(p, object, path, unique)
			return
		}
		walkOutputSecretObject(p, object, path, marked, unique)
		return
	}
	if marked || (declared && specHasSecret(p, value)) || valueHasSecret(key, value) {
		addOutputSecretPath(unique, path)
	}
}

// addOutputSecretValueNames excludes readable entries from secret retention.
func addOutputSecretValueNames(p spec.ParamSpec, values map[string]any, prefix []string, unique map[string][]string) {
	for _, name := range adoptionSortedKeys(values) {
		if values[name] != nil && !p.ReadableKey(name) {
			addOutputSecretPath(unique, adoptionPathWith(prefix, name))
		}
	}
}

// addOutputSecretPath prevents overlapping rules from reporting duplicate retained values.
func addOutputSecretPath(unique map[string][]string, path []string) {
	key := strings.Join(path, ".")
	if _, exists := unique[key]; exists {
		return
	}
	unique[key] = append([]string(nil), path...)
}

// retainedSecrets avoids treating unchanged local secrets as configuration drift.
func retainedSecrets(params []spec.ParamSpec, source, local, merged map[string]any) []string {
	localCopy := copiedOutputMap(local)
	mergedCopy := copiedOutputMap(merged)
	leaves := outputSecretLeaves(params, source)
	retained := make([]string, 0, len(leaves))

	for _, path := range leaves {
		localValue, localOK := outputValueAtPath(localCopy, path)
		mergedValue, mergedOK := mergedOutputValueAtPath(params, mergedCopy, path)
		if localOK != mergedOK {
			continue
		}
		if !localOK || sameParamValue(localValue, mergedValue) {
			retained = append(retained, strings.Join(path, "."))
		}
	}
	sort.Strings(retained)
	return retained
}

// outputValueAtPath avoids splitting keys that themselves contain dots.
func outputValueAtPath(values map[string]any, path []string) (any, bool) {
	var current any = values
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[key]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// mergedOutputValueAtPath follows renamed parameters so their local secrets remain visible.
func mergedOutputValueAtPath(params []spec.ParamSpec, values map[string]any, path []string) (any, bool) {
	fields := params
	var current any = values
	for _, key := range path {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		value, exists := object[key]
		field, declared := spec.ParamNamed(fields, key)
		if !exists && declared {
			for _, name := range append([]string{field.Key}, field.AlsoAccepts...) {
				if name == key {
					continue
				}
				if value, exists = object[name]; exists {
					break
				}
			}
		}
		if !exists {
			return nil, false
		}
		current = value
		if declared {
			fields = field.Fields
		} else {
			fields = nil
		}
	}
	return current, true
}

// respellLocal prevents a value that only changes name from appearing as a change.
func respellLocal(params []spec.ParamSpec, local, merged map[string]any) map[string]any {
	root := spec.ParamSpec{Fields: params}
	return respellOutputMap(root, copiedOutputMap(local), copiedOutputMap(merged))
}

// respellOutputMap keeps nested declared secret maps consistent with managed output.
func respellOutputMap(p spec.ParamSpec, local, merged map[string]any) map[string]any {
	result := make(map[string]any, len(local))
localKeys:
	for _, key := range adoptionSortedKeys(local) {
		value := local[key]
		field, declared := spec.ParamNamed(p.Fields, key)
		outputKey := key
		mergedValue, mergedOK := merged[key]
		if p.SecretValues {
			spelling, foldedValue, ok := foldedOutputValue(merged, key)
			mergedValue, mergedOK = foldedValue, ok
			if ok {
				outputKey = spelling
			}
		}
		if !mergedOK && declared {
			for _, name := range append([]string{field.Key}, field.AlsoAccepts...) {
				if name == key {
					continue
				}
				aliasValue, ok := merged[name]
				if !ok {
					continue
				}
				mergedValue, mergedOK = aliasValue, true
				otherLocalValue, localHasOther := local[name]
				resultValue, resultHasOther := result[name]
				if localHasOther || resultHasOther {
					if localHasOther && sameParamValue(value, otherLocalValue) {
						continue localKeys
					}
					if resultHasOther && sameParamValue(value, resultValue) {
						continue localKeys
					}
					break
				}
				outputKey = name
				break
			}
		}

		localObject, isObject := value.(map[string]any)
		if declared && isObject {
			if !mergedOK {
				mergedValue = nil
			}
			mergedObject, _ := mergedValue.(map[string]any)
			value = respellOutputMap(field, localObject, mergedObject)
		}
		result[outputKey] = value
	}
	return result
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
