package snmpmib

import (
	"testing"

	"github.com/sleepinggenius2/gosmi/types"
)

func TestMapOTelType(t *testing.T) {
	tests := []struct {
		name string
		base types.BaseType
		want string
	}{
		{"Counter32", 0, "counter"},
		{"Counter64", 0, "counter"},
		{"ZeroBasedCounter32", 0, "counter"},
		{"ZeroBasedCounter64", 0, "counter"},
		{"Gauge32", 0, "gauge"},
		{"TimeTicks", 0, "gauge"},
		{"Integer32", 0, "gauge"},
		{"CounterBasedGauge64", 0, "gauge"},
		{"", types.BaseTypeEnum, "gauge"},
		{"", types.BaseTypeUnsigned64, "gauge"},
		{"DisplayString", types.BaseTypeOctetString, ""},
	}

	for _, tt := range tests {
		if got := mapOTelType(tt.name, tt.base); got != tt.want {
			t.Errorf("mapOTelType(%q, %v) = %q, want %q", tt.name, tt.base, got, tt.want)
		}
	}
}
