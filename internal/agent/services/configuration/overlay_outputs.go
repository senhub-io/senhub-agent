package configuration

import (
	"sort"

	"github.com/rs/zerolog/log"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

func reportedOutputs(configPath string) (masked map[string]map[string]any, secretBearing map[string][]string, ok bool) {
	if configPath == "" {
		return nil, nil, false
	}
	data, err := loadMerged(configPath, nil)
	if err != nil {
		return nil, nil, false
	}
	masked = make(map[string]map[string]any, len(data.Storage))
	secretBearing = make(map[string][]string, len(data.Storage))
	for _, s := range data.Storage {
		outputSpec, _ := outputspec.For(s.Name)
		raw := map[string]any(s.Params)
		masked[s.Name] = maskReported(outputSpec.Params, raw)
		secretBearing[s.Name] = secretBearingParams(outputSpec.Params, raw)
	}
	return masked, secretBearing, true
}

func (t *overlayTarget) withReportedParams(outputs []extension.OverlayOutput) []extension.OverlayOutput {
	masked, secretBearing, _ := reportedOutputs(t.configPath)
	for i := range outputs {
		name := outputs[i].Name
		outputs[i].Params = masked[name]
		outputs[i].SecretParams = secretBearing[name]

		var targetParams []string
		for key := range masked[name] {
			if outputTargetParam(outputs[i].Type, key) {
				targetParams = append(targetParams, key)
			}
		}
		sort.Strings(targetParams)
		outputs[i].TargetParams = targetParams
	}
	return outputs
}

func (t *overlayTarget) storageIndex(name string) int {
	for i := range t.cfg.Storage {
		if t.cfg.Storage[i].Name == name {
			return i
		}
	}
	return -1
}

func (t *overlayTarget) typeConfigured(outputType string) bool {
	for _, s := range t.cfg.Storage {
		if s.Name == outputType {
			return true
		}
	}
	for _, s := range t.cfg.DisabledOutputs {
		if s.Name == outputType {
			return true
		}
	}
	return false
}

// AddOutput adds an enabled or disabled managed output.
func (t *overlayTarget) AddOutput(o extension.ManagedOutput) bool {
	if o.Name == "" || o.Type == "" || t.typeConfigured(o.Type) {
		return false
	}
	if refusal := OutputAdoptionRefusal(nil, o, t.configPath); refusal != "" {
		if t.newRefusal("output", o.Name, refusal) {
			log.Warn().Str("output", o.Name).Str("reason", refusal).Msg("Managed output not added")
		}
		return false
	}

	out, _ := outputspec.For(o.Type)
	params, err := resolveManagedOutputParams(out.Params, o.Params)
	if err != nil {
		if t.newRefusal("output", o.Name, err.Error()) {
			log.Warn().Str("output", o.Name).Err(err).Msg("Managed output not added")
		}
		return false
	}
	if t.refusesNetworkPath("output", o.Name, out.Params, params, nil) {
		return false
	}

	sc := StorageConfig{Name: o.Type, Params: StorageConfigParams(params)}
	if o.Name != o.Type {
		sc.Label = o.Name
	}

	if !o.Enabled {
		var reference map[string]any
		if o.Detached {
			reference = map[string]any(detachedOutputParams(t.configPath, o.Type))
		}
		sc.Params = StorageConfigParams(verifiedOutputParams(o.Type, reference, params))
		previousLen := len(t.cfg.DisabledOutputs)
		t.cfg.DisabledOutputs = append(t.cfg.DisabledOutputs, sc)
		t.undo = append(t.undo, func() {
			t.cfg.DisabledOutputs = t.cfg.DisabledOutputs[:previousLen]
		})
		return true
	}

	previousLen := len(t.cfg.Storage)
	t.cfg.Storage = append(t.cfg.Storage, sc)
	t.undo = append(t.undo, func() {
		t.cfg.Storage = t.cfg.Storage[:previousLen]
	})
	return true
}

// AdoptOutput applies a managed definition to an existing output.
func (t *overlayTarget) AdoptOutput(o extension.ManagedOutput) bool {
	i := t.storageIndex(o.Name)
	if i < 0 {
		return false
	}

	local := t.cfg.Storage[i]
	if refusal := OutputAdoptionRefusal(&local, o, t.configPath); refusal != "" {
		if t.newRefusal("output", o.Name, refusal) {
			log.Warn().Str("output", o.Name).Str("reason", refusal).Msg("Adoption not applied")
		}
		return false
	}

	out, _ := outputspec.For(o.Type)
	resolved, err := resolveManagedOutputParams(out.Params, o.Params)
	if err != nil {
		if t.newRefusal("output", o.Name, err.Error()) {
			log.Warn().Str("output", o.Name).Err(err).Msg("Adoption not applied")
		}
		return false
	}
	if t.refusesNetworkPath("output", o.Name, out.Params, resolved, map[string]any(local.Params)) {
		if o.Enabled {
			return false
		}
		// A refused pause still holds: disable the local element with its own
		// parameters, ignoring managed values and any interval.
		resolved = nil
	}

	merged, _ := mergeOutputParams(out.Params, map[string]any(local.Params), resolved)
	adopted := StorageConfig{Name: local.Name, Params: StorageConfigParams(merged)}
	prevStorage := t.cfg.Storage
	prevDisabled := t.cfg.DisabledOutputs
	t.undo = append(t.undo, func() {
		t.cfg.Storage = prevStorage
		t.cfg.DisabledOutputs = prevDisabled
	})

	if !o.Enabled {
		storage := make([]StorageConfig, 0, len(prevStorage)-1)
		storage = append(storage, prevStorage[:i]...)
		storage = append(storage, prevStorage[i+1:]...)
		t.cfg.Storage = storage
		adopted.Params = StorageConfigParams(verifiedOutputParams(local.Name, map[string]any(local.Params), merged))
		t.cfg.DisabledOutputs = append(append([]StorageConfig(nil), prevDisabled...), adopted)
		return true
	}

	storage := append([]StorageConfig(nil), prevStorage...)
	storage[i] = adopted
	t.cfg.Storage = storage
	return true
}

// outputTargetParam reports whether a top-level parameter of the output type
// says where data goes or where the output listens, as its specification
// declares; a declared alternative name counts. Without a specification the
// key name decides.
func outputTargetParam(outputType, key string) bool {
	out, ok := outputspec.For(outputType)
	if !ok {
		return extension.IsTargetParam(key)
	}
	p, ok := spec.ParamNamed(out.Params, key)
	if !ok {
		return false
	}
	return p.Destination || p.Inbound
}
