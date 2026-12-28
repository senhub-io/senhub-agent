package http

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/data_store/strategies/http/prometheus"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func sentinelCache(t *testing.T, description string) (*MetricCache, *transformers.TransformerRegistry) {
	t.Helper()
	reg := transformers.NewTransformerRegistry(createTestLogger())
	c := NewMetricCache(5*time.Minute, newTestLogger())
	dp := datapoint.DataPoint{
		Name:      "senhub.snmp.sentinel",
		Timestamp: time.Now(),
		Value:     42,
		Tags: []tags.Tag{
			{Key: "probe_name", Value: "snmp_poll"},
			{Key: "probe_type", Value: "snmp_poll"},
			{Key: "otel_type", Value: "gauge"},
			{Key: "instance", Value: "dev1"},
		},
		Description: description,
	}
	c.AddDataPointsWithTransformer([]datapoint.DataPoint{dp}, reg)
	return c, reg
}

func TestDescriptionSentinel_HTTPOutputs(t *testing.T) {
	cWith, regWith := sentinelCache(t, "SNMP sentinel\n  description")
	cNo, regNo := sentinelCache(t, "")

	wantHelp := "SNMP sentinel description"

	// 2) PRTG: description must not leak into channels.
	convWith := NewFormatConverter(regWith, newTestLogger(), cWith)
	convNo := NewFormatConverter(regNo, newTestLogger(), cNo)

	chWith := convWith.GetMetricsForProbe("snmp_poll")
	chNo := convNo.GetMetricsForProbe("snmp_poll")

	jsonWith, err := json.Marshal(chWith)
	if err != nil {
		t.Fatalf("marshal PRTG channels (with description): %v", err)
	}
	jsonNo, err := json.Marshal(chNo)
	if err != nil {
		t.Fatalf("marshal PRTG channels (without description): %v", err)
	}
	if string(jsonWith) != string(jsonNo) {
		t.Errorf("PRTG channels differ when a description is present:\nwith:    %s\nwithout: %s", jsonWith, jsonNo)
	}

	// 3) Nagios: description must not leak into results.
	if len(chWith) == 0 {
		t.Fatalf("expected at least one PRTG channel for probe snmp_poll, got none")
	}
	nd := NagiosMetric{Channel: chWith[0].Channel}

	procWith := NewMetricsProcessor(cWith, convWith, nil, newTestLogger())
	procNo := NewMetricsProcessor(cNo, convNo, nil, newTestLogger())

	resWith := procWith.ProcessNagiosMetric(nd, cWith.GetProbeMetrics("snmp_poll"), NagiosOverrides{})
	resNo := procNo.ProcessNagiosMetric(nd, cNo.GetProbeMetrics("snmp_poll"), NagiosOverrides{})

	if resWith.Status != resNo.Status {
		t.Errorf("Nagios Status differs with description: got %d, want %d", resWith.Status, resNo.Status)
	}
	if resWith.Message != resNo.Message {
		t.Errorf("Nagios Message differs with description:\nwith:    %q\nwithout: %q", resWith.Message, resNo.Message)
	}
	if resWith.PerfData != resNo.PerfData {
		t.Errorf("Nagios PerfData differs with description:\nwith:    %q\nwithout: %q", resWith.PerfData, resNo.PerfData)
	}

	// 4) Prometheus: description must only affect the HELP line.
	writeExposition := func(c *MetricCache, reg *transformers.TransformerRegistry) string {
		t.Helper()
		reader := &cacheAdapter{cache: c, registry: reg}
		defs := &registryAdapter{registry: reg}
		var buf bytes.Buffer
		if _, err := prometheus.WriteExposition(reader, defs, nil, otelmapper.ResolveOptions{IncludeProbeTags: true}, &buf, nil, nil); err != nil {
			t.Fatalf("WriteExposition failed: %v", err)
		}
		return buf.String()
	}

	outWith := writeExposition(cWith, regWith)
	outNo := writeExposition(cNo, regNo)

	if !strings.Contains(outWith, "# HELP senhub_snmp_sentinel "+wantHelp) {
		t.Errorf("exposition with description missing HELP line %q; got:\n%s", "# HELP senhub_snmp_sentinel "+wantHelp, outWith)
	}
	if !strings.Contains(outNo, "# HELP senhub_snmp_sentinel pass-through metric (no transformer definition)") {
		t.Errorf("exposition without description missing fallback HELP line; got:\n%s", outNo)
	}

	stripHelp := func(s string) string {
		var kept []string
		for _, line := range strings.Split(s, "\n") {
			if strings.HasPrefix(line, "# HELP senhub_snmp_sentinel") {
				continue
			}
			kept = append(kept, line)
		}
		return strings.Join(kept, "\n")
	}

	if stripHelp(outWith) != stripHelp(outNo) {
		t.Errorf("exposition differs outside the HELP line when a description is present:\nwith:    %s\nwithout: %s", stripHelp(outWith), stripHelp(outNo))
	}
}
