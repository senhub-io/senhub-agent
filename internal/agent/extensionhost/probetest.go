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

const probeTestAmbientCredentials = "ambient_credentials"
const probeTestBounds = "bounds"

// probeTestAmbientCredentialTypes identifies probes that can implicitly use
// host credentials, so retargeting them could disclose those credentials.
var probeTestAmbientCredentialTypes = map[string]bool{
	"kubelet_stats": true,
	"kubernetes":    true,
	"docker":        true,
	"swarm":         true,
}

// probeTestAmbientCredentialKeys identifies parameters that select host
// credential material or sockets and therefore need protection for every type.
var probeTestAmbientCredentialKeys = map[string]bool{
	"kubeconfig":    true,
	"tls_cert_file": true,
	"tls_key_file":  true,
	"socket_path":   true,
}

var _ extension.ProbeTester = (*host)(nil)

func (h *host) TestProbe(ctx context.Context, t extension.ProbeTest) extension.ProbeTestResult {
	configuration.InstallLogMasking()

	if !h.Authorized(t.Type) {
		return refusedProbeTest(extension.ProbeTestNotLicensed)
	}

	secretKeys := make([]string, 0)
	secretKeySet := make(map[string]bool)
	if probeSpec, ok := spec.For(t.Type); ok {
		for _, param := range probeSpec.Params {
			if param.Secret {
				secretKeys = append(secretKeys, param.Key)
				secretKeySet[param.Key] = true
			}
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
	} else if _, ok := t.Params["interval"]; ok {
		return refusedProbeTest(probeTestBounds)
	}

	if probeTestChangesAmbientCredentials(t, local) {
		return refusedProbeTest(probeTestAmbientCredentials)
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

func probeTestChangesAmbientCredentials(t extension.ProbeTest, local *configuration.ProbeConfig) bool {
	for key, value := range t.Params {
		credentialKey := probeTestAmbientCredentialKeys[key]
		if !extension.IsTargetParam(key) && !credentialKey {
			continue
		}
		if !probeTestAmbientCredentialTypes[t.Type] && !credentialKey {
			continue
		}
		if local == nil {
			return true
		}
		if !probeTestSameJSONValue(local.Params[key], value) {
			return true
		}
	}
	return false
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
