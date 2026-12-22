package extensionhost

import (
	"context"
	"encoding/json"
	"strings"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/extension"
)

const (
	probeTestAmbientCredentials  = "ambient_credentials" // #nosec G101 - a refusal code, not a credential
	probeTestParamNotOverridable = "param_not_overridable"
	probeTestBounds              = "bounds"
)

var _ extension.ProbeTester = (*host)(nil)

// TestProbe runs a server-supplied probe definition only after its spec has
// declared it testable and the definition cannot select host credential
// material. Element-mode probes that can fall back to ambient credentials are
// refused regardless of the parameters supplied by the server.
func (h *host) TestProbe(ctx context.Context, t extension.ProbeTest) extension.ProbeTestResult {
	configuration.InstallLogMasking()

	if !h.Authorized(t.Type) {
		return refusedProbeTest(extension.ProbeTestNotLicensed)
	}

	sp, ok := spec.For(t.Type)
	if !ok {
		return refusedProbeTest("not_testable")
	}
	if spec.HasUNCPath(t.Params) {
		return refusedProbeTest(probeTestParamNotOverridable)
	}

	secretKeys := make([]string, 0)
	secretKeySet := make(map[string]bool)
	for _, param := range sp.Params {
		if param.Secret {
			secretKeys = append(secretKeys, param.Key)
			secretKeySet[param.Key] = true
		}
	}

	var local *configuration.ProbeConfig
	if t.Adopts != "" {
		configured := h.deps.Config.GetConfiguration().Probes
		for i := range configured {
			if configured[i].Name == t.Adopts {
				local = &configured[i]
				break
			}
		}
		if local == nil {
			return refusedProbeTest(extension.ProbeTestAdoptMissing)
		}
		code := configuration.ProbeTestAdoptionRefusal(*local, extension.ManagedProbe{
			Name:     t.Adopts,
			Type:     t.Type,
			Enabled:  true,
			Interval: t.Interval,
			Params:   t.Params,
		}, h.deps.Config.GetConfigPath(), secretKeys)
		if code != "" {
			return refusedProbeTest(code)
		}
		for key, value := range t.Params {
			if !probeTestAdoptParamAllowed(sp, local, key, value) {
				return refusedProbeTest(probeTestParamNotOverridable)
			}
		}
	} else {
		if _, ok := t.Params["interval"]; ok {
			return refusedProbeTest(probeTestBounds)
		}
		if sp.UsesAmbientCredentials() {
			return refusedProbeTest(probeTestAmbientCredentials)
		}
		for key, value := range t.Params {
			if spec.IsFilePathParam(key) && probeTestNonEmptyParamValue(value) {
				return refusedProbeTest(probeTestParamNotOverridable)
			}
		}
	}

	params := make(map[string]interface{}, len(t.Params)+1)
	if local != nil {
		for key, value := range local.Params {
			params[key] = value
		}
	}
	for key, value := range t.Params {
		params[key] = value
	}
	if t.Interval != 0 {
		params["interval"] = t.Interval
	}

	maskValues := append([]string(nil), t.Secrets...)
	for key, value := range params {
		if !secretKeySet[key] {
			continue
		}
		if stringValue, ok := value.(string); ok {
			maskValues = append(maskValues, stringValue)
		}
	}
	release := configuration.MaskTransient(maskValues...)

	res := probes.RunOnce(ctx, probes.RunOnceRequest{
		Name:     t.Name,
		Type:     t.Type,
		Params:   params,
		Deadline: t.Deadline,
	}, h.deps.Logger)

	mask := func(s string) string {
		for _, value := range maskValues {
			if len(value) >= 4 {
				s = strings.ReplaceAll(s, value, "***")
			}
		}
		return configuration.RedactSecretsInString(configuration.MaskSubstituted(s))
	}

	result := extension.ProbeTestResult{
		Status:   res.Status,
		Reason:   res.Reason,
		Error:    mask(res.Error),
		Duration: res.Duration,
		Points:   len(res.Points),
	}

	units := map[string]string{}
	found := false
	if err := transformers.RangeDefinitions(func(def transformers.ProbeDefinition) {
		if found || def.ProbeName != t.Type {
			return
		}
		found = true
		for _, metric := range def.Metrics {
			units[metric.Name] = metric.Unit
		}
	}); err != nil {
		units = map[string]string{}
	}

	sampleLen := len(res.Points)
	if sampleLen > extension.ProbeTestMaxSample {
		sampleLen = extension.ProbeTestMaxSample
	}
	if res.Status == probes.RunOnceOK || sampleLen > 0 {
		result.Sample = make([]extension.ProbeTestPoint, 0, sampleLen)
	}
	for i := 0; i < sampleLen; i++ {
		point := res.Points[i]
		attributes := make(map[string]string, len(point.Tags))
		for _, tag := range point.Tags {
			attributes[tag.Key] = mask(tag.Value)
		}
		result.Sample = append(result.Sample, extension.ProbeTestPoint{
			Metric:     point.Name,
			Attributes: attributes,
			Value:      point.Value,
			Unit:       units[point.Name],
			Timestamp:  point.Timestamp,
		})
	}

	if h.log != nil {
		h.log.Debug().Str("probe_type", t.Type).Str("status", result.Status).Msg("Probe test finished")
	}
	go func() { <-res.Done; release() }()
	return result
}

// probeTestAdoptParamAllowed reports whether an adopted probe may replace a
// local value. Specs are allow-lists: anything not declared harmless is refused
// so that it keeps its local value. File paths are never replaceable, even when
// a spec marks the parameter as test-overridable.
func probeTestAdoptParamAllowed(sp spec.Probe, local *configuration.ProbeConfig, key string, value interface{}) bool {
	localValue, exists := local.Params[key]
	if exists && probeTestSameJSONValue(localValue, value) {
		return true
	}
	if spec.IsFilePathParam(key) {
		return false
	}
	if sp.IsTarget(key) {
		return false
	}
	param, declared := sp.Param(key)
	return declared && (param.Secret || param.TestOverridable)
}

func probeTestNonEmptyParamValue(value interface{}) bool {
	if value == nil {
		return false
	}
	if stringValue, ok := value.(string); ok {
		return stringValue != ""
	}
	return true
}

func probeTestSameJSONValue(a, b interface{}) bool {
	aJSON, aErr := json.Marshal(a)
	bJSON, bErr := json.Marshal(b)
	return aErr == nil && bErr == nil && string(aJSON) == string(bJSON)
}

func refusedProbeTest(reason string) extension.ProbeTestResult {
	return extension.ProbeTestResult{
		Status: probes.RunOnceRefused,
		Reason: reason,
	}
}
