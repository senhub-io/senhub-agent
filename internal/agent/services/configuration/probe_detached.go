package configuration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/probes/spec"
)

// DetachedProbeSecretParams names the parameters of the probe name that carry or may carry a secret in the probes.d file, never their values.
func DetachedProbeSecretParams(configPath, file, name, probeType string) ([]string, error) {
	element := strings.TrimSuffix(file, detachedSuffix)
	detached := element != file

	dir, base, err := splitElementFile(element)
	if err != nil {
		return nil, err
	}
	if dir != "probes.d" {
		return nil, fmt.Errorf("%s: not a readable probe file", file)
	}

	root, multiFile := multiFileDir(configPath)
	if !multiFile {
		return nil, fmt.Errorf("%s: not a readable probe file", file)
	}

	path := filepath.Join(root, dir, base)
	if detached {
		path += detachedSuffix
	}

	// #nosec G304 - path is under the configuration directory
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}

	var probes []ProbeConfig
	if err := yaml.Unmarshal(contents, &probes); err != nil {
		return nil, fmt.Errorf("%s: not a readable probe file", file)
	}
	if len(probes) != 1 || probes[0].Name != name || probes[0].Type != probeType {
		return nil, fmt.Errorf("%s: not a readable probe file", file)
	}

	params, _ := convertMapTypes(probes[0].Params).(map[string]any)
	if params == nil {
		params = map[string]any{}
	}

	probeSpec, _ := spec.For(probeType)
	return secretBearingParams(probeSpec.Params, params), nil
}
