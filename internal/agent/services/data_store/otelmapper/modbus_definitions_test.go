package otelmapper

import (
	"testing"

	"senhub-agent.go/internal/agent/services/data_store/transformers"
)

// The address a Modbus device was reached at is a contact point:
// server.address, never an invented modbus.host attribute (telemetry
// contract, sections 4.1 and 5; conformance case NEG-006).
func TestModbusUpCarriesTheDeviceAddressAsServerAddress(t *testing.T) {
	defs, err := transformers.Definitions()
	if err != nil {
		t.Fatal(err)
	}
	def := defs["modbus"]
	recs, err := Resolve(&def, CacheMetric{
		ProbeName: "modbus", ProbeType: "modbus", MetricName: "modbus.up", Value: 1,
		Tags: map[string]string{"host": "192.0.2.50", "modbus.unit_id": "1"},
	}, DefaultResolveOptions())
	if err != nil || len(recs) != 1 {
		t.Fatalf("records = %+v, err %v", recs, err)
	}
	attrs := recs[0].Attributes
	if attrs["server.address"] != "192.0.2.50" {
		t.Errorf("server.address = %q, want 192.0.2.50", attrs["server.address"])
	}
	for _, k := range []string{"modbus.host", "host"} {
		if v, ok := attrs[k]; ok {
			t.Errorf("%s = %q present; the contract forbids it", k, v)
		}
	}
}
