package extensionhost

import (
	"context"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/extension"
)

var _ extension.ProbeTester = (*host)(nil)

func (h *host) TestProbe(ctx context.Context, t extension.ProbeTest) extension.ProbeTestResult {
	release := configuration.MaskTransient(t.Secrets...)
	defer release()

	if !h.Authorized(t.Type) {
		return refusedProbeTest(extension.ProbeTestNotLicensed)
	}

	params := make(map[string]interface{}, len(t.Params)+1)
	if t.Adopts != "" {
		configured := h.deps.Config.GetConfiguration().Probes
		var adopted *configuration.ProbeConfig
		for i := range configured {
			if configured[i].Name == t.Adopts {
				adopted = &configured[i]
				break
			}
		}
		if adopted == nil {
			return refusedProbeTest(extension.ProbeTestAdoptMissing)
		}
		if adopted.Type != t.Type {
			return refusedProbeTest(extension.ProbeTestAdoptMismatch)
		}
		if !adopted.IsEnabled() {
			return refusedProbeTest(extension.ProbeTestAdoptDisabled)
		}
		for key, value := range adopted.Params {
			params[key] = value
		}
	}
	for key, value := range t.Params {
		params[key] = value
	}
	if t.Interval != 0 {
		params["interval"] = t.Interval
	}

	res := probes.RunOnce(ctx, probes.RunOnceRequest{
		Name:     t.Name,
		Type:     t.Type,
		Params:   params,
		Deadline: t.Deadline,
	}, h.deps.Logger)

	result := extension.ProbeTestResult{
		Status:   res.Status,
		Reason:   res.Reason,
		Error:    res.Error,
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
			attributes[tag.Key] = tag.Value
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
	return result
}

func refusedProbeTest(reason string) extension.ProbeTestResult {
	return extension.ProbeTestResult{
		Status: probes.RunOnceRefused,
		Reason: reason,
	}
}
