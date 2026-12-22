package http

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/logger"
)

func TestValidateProbeSchemaMasksDeclaredSecretsInLog(t *testing.T) {
	spec.Register(spec.Probe{
		Type:        "maskprobe",
		DisplayName: "Mask probe",
		Summary:     "Mask test probe",
		Params: []spec.ParamSpec{
			{Key: "handle", Kind: spec.KindString, Secret: true},
			{Key: "site", Kind: spec.KindString},
		},
	})

	previous := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.DebugLevel)
	t.Cleanup(func() {
		zerolog.SetGlobalLevel(previous)
	})

	var buf bytes.Buffer
	zl := zerolog.New(&buf).Level(zerolog.DebugLevel)
	base := (*logger.Logger)(&zl)
	moduleLogger := logger.NewModuleLogger(base, "test")
	cm := NewConfigurationManager(nil, map[string]interface{}{}, moduleLogger)

	cm.validateProbeSchema("maskprobe", map[string]interface{}{
		"handle": "plain-handle-value",
		"site":   "paris",
	})

	output := buf.String()
	if !strings.Contains(output, "Validating probe schema") {
		t.Errorf("expected validation log message, got %q", output)
	}
	if strings.Contains(output, "plain-handle-value") {
		t.Errorf("expected secret parameter to be masked, got %q", output)
	}
	if !strings.Contains(output, "paris") {
		t.Errorf("expected non-secret parameter in log, got %q", output)
	}
}
