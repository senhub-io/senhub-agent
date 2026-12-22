package configuration

import (
	"sort"

	"github.com/rs/zerolog/log"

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
		raw := map[string]any(s.Params)
		masked[s.Name] = maskReported(raw)
		secretBearing[s.Name] = secretBearingParams(raw)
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
			if extension.IsTargetParam(key) {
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

func (t *overlayTarget) AddOutput(o extension.ManagedOutput) bool {
	if o.Name == "" || o.Type == "" || t.typeConfigured(o.Type) {
		return false
	}

	params, err := resolveManagedParams(o.Params)
	if err != nil {
		log.Warn().Str("output", o.Name).Err(err).Msg("Managed output not added")
		return false
	}

	sc := StorageConfig{Name: o.Type, Params: StorageConfigParams(params)}
	if o.Name != o.Type {
		sc.Label = o.Name
	}

	if !o.Enabled {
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

func (t *overlayTarget) AdoptOutput(o extension.ManagedOutput) bool {
	i := t.storageIndex(o.Name)
	if i < 0 {
		return false
	}

	local := t.cfg.Storage[i]
	if local.Name != o.Type {
		return false
	}

	retargets := false
	for k, v := range o.Params {
		if !extension.IsTargetParam(k) {
			continue
		}
		localValue, exists := local.Params[k]
		if !exists || !sameParamValue(v, localValue) {
			retargets = true
			break
		}
	}
	if retargets {
		_, secretBearing, ok := reportedOutputs(t.configPath)
		list, listed := secretBearing[o.Name]
		if !ok || !listed {
			return false
		}
		for _, name := range list {
			if _, exists := o.Params[name]; !exists {
				return false
			}
		}
	}

	resolved, err := resolveManagedParams(o.Params)
	if err != nil {
		log.Warn().Str("output", o.Name).Err(err).Msg("Adoption not applied")
		return false
	}

	merged := make(StorageConfigParams, len(local.Params)+len(resolved))
	for k, v := range local.Params {
		merged[k] = v
	}
	for k, v := range resolved {
		merged[k] = v
	}

	adopted := StorageConfig{Name: local.Name, Params: merged}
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
		t.cfg.DisabledOutputs = append(append([]StorageConfig(nil), prevDisabled...), adopted)
		return true
	}

	storage := append([]StorageConfig(nil), prevStorage...)
	storage[i] = adopted
	t.cfg.Storage = storage
	return true
}
