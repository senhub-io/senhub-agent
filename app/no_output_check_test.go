package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
)

func registerAppNoOutputExtension(t *testing.T) {
	t.Helper()
	t.Cleanup(extension.ResetForTest)
	extension.Register(extension.Extension{
		Name:        "remote",
		ConfigBlock: "remote",
		New: func(extension.Host) (extension.Service, error) {
			return nil, nil
		},
		RunsWithoutOutput: func(block map[string]any, present bool) bool {
			return block["enabled"] == true
		},
	})
}

func writeAppNoOutputConfig(t *testing.T, enabled bool) string {
	t.Helper()
	yaml := parityConfig("", parityProbes) + "\nremote:\n  enabled: "
	if enabled {
		yaml += "true\n"
	} else {
		yaml += "false\n"
	}
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigCheckNoOutputKeptReachable(t *testing.T) {
	registerAppNoOutputExtension(t)
	path := writeAppNoOutputConfig(t, true)
	var out checkOutcome
	stdout := captureStdout(t, func() {
		out = checkConfig(path)
	})
	if !strings.Contains(stdout, "[WARN] no output is configured") {
		t.Fatalf("config check output missing warning:\n%s", stdout)
	}
	if strings.Contains(stdout, "at least one storage strategy") {
		t.Fatalf("config check output contains the output error:\n%s", stdout)
	}
	if out.errors != 0 {
		t.Fatalf("config check errors = %d, want 0", out.errors)
	}
}

func TestConfigCheckNoOutputExtensionDisabled(t *testing.T) {
	registerAppNoOutputExtension(t)
	path := writeAppNoOutputConfig(t, false)
	var out checkOutcome
	stdout := captureStdout(t, func() {
		out = checkConfig(path)
	})
	if !strings.Contains(stdout, "at least one storage strategy is required") {
		t.Fatalf("config check output missing the present error:\n%s", stdout)
	}
	if out.errors == 0 {
		t.Fatal("config check errors = 0, want an error")
	}
}

func TestDoctorNoOutputKeptReachableWarns(t *testing.T) {
	registerAppNoOutputExtension(t)
	d := healthyDoctorDeps()
	d.loadConfig = func(string) (configuration.LocalConfigurationData, error) {
		return configuration.LocalConfigurationData{
			Extensions: map[string]interface{}{
				"remote": map[string]interface{}{"enabled": true},
			},
		}, nil
	}
	expectLevel(t, runDoctorChecks(d), "outputs.test", levelWarn)
}
