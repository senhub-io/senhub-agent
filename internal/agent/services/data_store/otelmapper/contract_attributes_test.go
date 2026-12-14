package otelmapper

import (
	"testing"

	"senhub-agent.go/internal/agent/services/data_store/transformers"
)

// With ContractAttributes, the agent's own host, os and platform tags
// stay off the point: the resource carries the host's identity (telemetry
// contract, section 5). Without it they pass through, as before.
func TestResolve_ContractAttributes(t *testing.T) {
	defs, err := transformers.Definitions()
	if err != nil {
		t.Fatal(err)
	}
	def := defs["modbus"]
	m := CacheMetric{
		ProbeName: "plc", ProbeType: "modbus", MetricName: "modbus.register.value", Value: 1,
		Tags: map[string]string{"register.name": "r1", "os": "linux", "platform": "debian", "site": "a"},
	}
	for _, drop := range []bool{true, false} {
		recs, err := Resolve(&def, m, ResolveOptions{IncludeProbeTags: true, ContractAttributes: drop})
		if err != nil || len(recs) != 1 {
			t.Fatalf("drop=%v: records %+v, err %v", drop, recs, err)
		}
		a := recs[0].Attributes
		for _, k := range []string{"os", "platform"} {
			if _, ok := a[k]; ok == drop {
				t.Errorf("drop=%v: attribute %s present=%v", drop, k, ok)
			}
		}
		if a["site"] != "a" {
			t.Errorf("drop=%v: an unrelated tag was dropped", drop)
		}
	}
}

func TestResolve_TypedPassthroughDropsHostIdentityTags(t *testing.T) {
	recs, err := Resolve(nil, CacheMetric{
		ProbeName: "p", ProbeType: "custom", MetricName: "x.y", Value: 1,
		Tags: map[string]string{"otel_type": "gauge", "host": "web-01", "os": "linux", "k": "v"},
	}, ResolveOptions{IncludeProbeTags: true, ContractAttributes: true})
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v, err %v", recs, err)
	}
	for _, k := range []string{"host", "os"} {
		if v, ok := recs[0].Attributes[k]; ok {
			t.Errorf("%s = %q present", k, v)
		}
	}
	if recs[0].Attributes["k"] != "v" {
		t.Error("an unrelated tag was dropped")
	}
}

// Under the contract the probe instance is senhub.probe.name and the
// legacy probe_name / probe_type are gone; the legacy form is the reverse.
// Never both: each label is a new series (one announced switch).
func TestResolve_ProbeAttributesSwitchTogether(t *testing.T) {
	defs, err := transformers.Definitions()
	if err != nil {
		t.Fatal(err)
	}
	def := defs["modbus"]
	m := CacheMetric{
		ProbeName: "plc-1", ProbeType: "modbus", MetricName: "modbus.register.value", Value: 1,
		Tags: map[string]string{"register.name": "r1"},
	}
	recs, err := Resolve(&def, m, ResolveOptions{IncludeProbeTags: true, ContractAttributes: true})
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v, err %v", recs, err)
	}
	a := recs[0].Attributes
	if recs[0].ProbeType != "modbus" {
		t.Errorf("record ProbeType = %q; the scope needs it once probe_type leaves the point", recs[0].ProbeType)
	}
	if a["senhub.probe.name"] != "plc-1" {
		t.Errorf("senhub.probe.name = %q, want plc-1", a["senhub.probe.name"])
	}
	for _, k := range []string{"probe_name", "probe_type"} {
		if _, ok := a[k]; ok {
			t.Errorf("contract mode still emits %s", k)
		}
	}
	recs, err = Resolve(&def, m, ResolveOptions{IncludeProbeTags: true})
	if err != nil || len(recs) != 1 {
		t.Fatalf("legacy: records %+v, err %v", recs, err)
	}
	a = recs[0].Attributes
	if a["probe_name"] != "plc-1" || a["probe_type"] != "modbus" {
		t.Errorf("legacy mode lost probe_name/probe_type: %v", a)
	}
	if _, ok := a["senhub.probe.name"]; ok {
		t.Error("legacy mode emits senhub.probe.name, a new label before the switch")
	}
}
