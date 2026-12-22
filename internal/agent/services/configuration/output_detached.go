package configuration

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

func protectedOutputChanges(outputType string, reference, managed map[string]any) [][]string {
	output, known := outputspec.For(outputType)
	if !known {
		output.Params = nil
	}

	reference, _ = mergeOutputParams(output.Params, nil, reference)
	managed, _ = mergeOutputParams(output.Params, nil, managed)

	keySet := make(map[string]struct{}, len(reference)+len(managed))
	for key := range reference {
		keySet[key] = struct{}{}
	}
	for key := range managed {
		keySet[key] = struct{}{}
	}

	keys := make([]string, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var changed [][]string
	for _, key := range keys {
		var paths [][]string
		diffOutputPaths([]string{key}, reference[key], managed[key], &paths)
		for _, path := range paths {
			class := classifyOutputPath(output.Params, path)
			if class.fileOnly || class.inbound {
				changed = append(changed, path)
			}
		}
	}
	return changed
}

func readOutputElement(configPath, file, outputType string) (params map[string]any, exists bool, err error) {
	element := strings.TrimSuffix(file, detachedSuffix)
	detached := element != file

	dir, base, err := splitElementFile(element)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", file, err)
	}
	if dir != "strategies.d" {
		return nil, false, fmt.Errorf("%s: not an output element", file)
	}

	root, multiFile := multiFileDir(configPath)
	if !multiFile {
		return nil, false, fmt.Errorf("%s: not a multi-file configuration", file)
	}

	name := filepath.Join(root, dir, base)
	if detached {
		name += detachedSuffix
	}
	// #nosec G304 - path is under the configuration directory
	contents, err := os.ReadFile(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, fmt.Errorf("%s: %w", file, err)
	}

	var elements map[string]StorageConfigParams
	if err := yaml.Unmarshal(contents, &elements); err != nil {
		return nil, true, fmt.Errorf("%s: %w", file, err)
	}

	p, ok := elements[outputType]
	if len(elements) != 1 || !ok {
		return nil, true, fmt.Errorf("%s: expected exactly one %q output", file, outputType)
	}

	params, _ = convertMapTypes(map[string]interface{}(p)).(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	return params, true, nil
}

// DetachedOutputRefusal returns the first protected setting that prevents o
// from being accepted or started. A value nobody checked never becomes the
// reference that later lets the output start.
//
// previous is the same output in the definition last applied, already
// running from its set-aside file, or nil when the output is new or was not
// detached. The caller does not call it for an identical definition.
//
// It returns the dotted name of the first protected setting refused, "file"
// when the output would start and no readable set-aside file vouches for it,
// or "" when accepted.
func DetachedOutputRefusal(configPath, file string, o extension.ManagedOutput, previous *extension.ManagedOutput) string {
	reference, exists, err := readOutputElement(configPath, file, o.Type)
	readable := err == nil && exists
	if !readable {
		reference = nil
	}

	carried := protectedOutputChanges(o.Type, nil, o.Params)

	out, known := outputspec.For(o.Type)
	var params []spec.ParamSpec
	if known {
		params = out.Params
	}

	if previous != nil && previous.Type == o.Type {
		changes := protectedOutputChanges(o.Type, previous.Params, o.Params)
		if len(changes) > 0 {
			return strings.Join(changes[0], ".")
		}
	} else {
		changes := protectedOutputChanges(o.Type, reference, o.Params)
		for _, path := range changes {
			if !outputPathIn(carried, path) {
				continue
			}
			class := classifyOutputPath(params, path)
			if readable && class.secret && sealedAt(o.Params, path) {
				continue
			}
			return strings.Join(path, ".")
		}
	}

	if !o.Enabled {
		return ""
	}
	if !readable {
		return "file"
	}

	for _, path := range carried {
		class := classifyOutputPath(params, path)
		if !o.Detached || class.secret || markedFileOnly(params, path) {
			return strings.Join(path, ".")
		}
	}

	changes := protectedOutputChanges(o.Type, reference, o.Params)
	if len(changes) > 0 {
		return strings.Join(changes[0], ".")
	}
	return ""
}

// DetachedOutputSecretParams names each header of a secret mapping by its path.
func DetachedOutputSecretParams(configPath, file, outputType string) ([]string, error) {
	raw, exists, err := readOutputElement(configPath, file, outputType)
	if err != nil || !exists {
		return nil, fmt.Errorf("%s: no readable output of type %s", file, outputType)
	}
	outputSpec, _ := outputspec.For(outputType)
	return localSecretPaths(outputSpec.Params, raw), nil
}

// verifiedOutputParams returns params with each top-level key holding a changed protected setting put back to its reference value, or removed when the reference has none. It is what a disabled output is recorded with, so that nothing reads a path or an address the server chose.
func verifiedOutputParams(outputType string, reference, params map[string]any) map[string]any {
	verified := maps.Clone(params)
	if verified == nil {
		verified = map[string]any{}
	}

	for _, path := range protectedOutputChanges(outputType, reference, params) {
		key := path[0]
		if value, ok := reference[key]; ok {
			verified[key] = value
		} else {
			delete(verified, key)
		}
	}
	return verified
}

func detachedOutputParams(configPath, outputType string) map[string]any {
	for _, file := range ListDetachedFiles(configPath) {
		if file.Kind != "output" || file.Unreadable || file.Type != outputType {
			continue
		}
		params, exists, err := readOutputElement(configPath, file.File, outputType)
		if err == nil && exists {
			return params
		}
	}
	return nil
}

func markedFileOnly(params []spec.ParamSpec, path []string) bool {
	current := params
	for _, segment := range path {
		param, ok := outputParamNamed(current, segment)
		if !ok {
			return false
		}
		if param.FileOnly {
			return true
		}
		current = param.Fields
	}
	return false
}

func outputPathIn(paths [][]string, path []string) bool {
	for _, candidate := range paths {
		if slices.Equal(candidate, path) {
			return true
		}
	}
	return false
}

// AdoptedOutputRefusal checks a managed output against the merged local files.
func AdoptedOutputRefusal(configPath string, o extension.ManagedOutput) string {
	data, err := loadMerged(configPath, nil)
	if err == nil {
		for i := range data.Storage {
			found := data.Storage[i]
			if found.Name == o.Name {
				return OutputAdoptionRefusal(&found, o, configPath)
			}
		}
	}
	return AdoptRefusedRetargetSecret + ":" + o.Name
}
