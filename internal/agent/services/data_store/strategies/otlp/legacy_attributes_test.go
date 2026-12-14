package otlp

import (
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
)

func TestParseConfig_LegacyAttributes(t *testing.T) {
	cfg, err := ParseConfig(configuration.StorageConfigParams{"endpoint": "collector:4317"})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.LegacyAttributes {
		t.Error("legacy_attributes must default to true during the dual-write window")
	}
	cfg, err = ParseConfig(configuration.StorageConfigParams{"endpoint": "collector:4317", "legacy_attributes": false})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LegacyAttributes {
		t.Error("legacy_attributes: false was not honoured")
	}
}
