package snmpmib

import (
	"reflect"
	"strings"
	"testing"
)

// TestResolveRich verifies that ResolveRich returns correct metadata
// (name, OpenTelemetry type, unit, description, enum) for the typed
// objects of the fixture MIB.
func TestResolveRich(t *testing.T) {
	r := testResolver

	tests := []struct {
		oid        string
		name       string
		otelType   string
		unit       string
		descSubstr string
		enum       map[int64]string
	}{
		{
			oid:        "1.3.6.1.4.1.99991.10.0",
			name:       "testInPackets.0",
			otelType:   "counter",
			unit:       "packets",
			descSubstr: "received since agent start",
		},
		{
			oid:        "1.3.6.1.4.1.99991.11.0",
			name:       "testLoad.0",
			otelType:   "gauge",
			unit:       "percent",
			descSubstr: "as a percentage",
		},
		{
			oid:        "1.3.6.1.4.1.99991.12.0",
			name:       "testStatus.0",
			otelType:   "gauge", // enumerated INTEGER maps to a numeric type
			unit:       "",
			descSubstr: "operational status",
			enum:       map[int64]string{1: "up", 2: "down", 3: "testing"},
		},
		{
			oid:        "1.3.6.1.4.1.99991.13.0",
			name:       "testLabel.0",
			otelType:   "", // OCTET STRING is not numeric: no OTel type
			unit:       "",
			descSubstr: "Free-form fictional label",
		},
	}

	for _, tc := range tests {
		t.Run(tc.oid, func(t *testing.T) {
			info, ok := r.ResolveRich(tc.oid)
			if !ok {
				t.Fatalf("ResolveRich(%q) returned ok=false, want true", tc.oid)
			}

			if info.Name != tc.name {
				t.Errorf("Name = %q, want %q", info.Name, tc.name)
			}
			if info.OTelType != tc.otelType {
				t.Errorf("OTelType = %q, want %q", info.OTelType, tc.otelType)
			}
			if info.Unit != tc.unit {
				t.Errorf("Unit = %q, want %q", info.Unit, tc.unit)
			}
			if !strings.Contains(info.Description, tc.descSubstr) {
				t.Errorf("Description = %q, want it to contain %q", info.Description, tc.descSubstr)
			}

			if tc.enum == nil {
				if len(info.Enum) != 0 {
					t.Errorf("Enum = %v, want nil/empty", info.Enum)
				}
			} else if !reflect.DeepEqual(info.Enum, tc.enum) {
				t.Errorf("Enum = %v, want %v", info.Enum, tc.enum)
			}
		})
	}
}

// TestResolveRich_MissAndDisabled verifies that ResolveRich behaves
// correctly for unknown OIDs, a disabled resolver (no paths loaded),
// and a nil resolver (must not panic).
func TestResolveRich_MissAndDisabled(t *testing.T) {
	// Unknown OID on a loaded resolver: must not resolve.
	if _, ok := testResolver.ResolveRich("1.3.6.1.4.1.88888.1.0"); ok {
		t.Errorf("ResolveRich on unknown OID 1.3.6.1.4.1.88888.1.0 returned ok=true, want false")
	}

	// Disabled resolver (no MIB paths loaded): must not resolve anything.
	disabled := Load(nil, testLogger())
	if _, ok := disabled.ResolveRich("1.3.6.1.4.1.99991.10.0"); ok {
		t.Errorf("ResolveRich on disabled resolver returned ok=true, want false")
	}

	// Nil resolver: must return ok=false without panicking.
	var nilR *Resolver
	if _, ok := nilR.ResolveRich("1.3.6.1.4.1.99991.10.0"); ok {
		t.Errorf("ResolveRich on nil resolver returned ok=true, want false")
	}
}
