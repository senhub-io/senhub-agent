package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/diagsource"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
)

func TestTheDiagnosticSourcesReturnTheCLISchemas(t *testing.T) {
	args := &cliArgs.ParsedArgs{ConfigPath: filepath.Join(t.TempDir(), "agent.yaml")}
	installDiagnosticSources(runningService{}, args, agentLogger.NewLogger(&cliArgs.ParsedArgs{}))

	for name, source := range map[string]func() ([]byte, error){"doctor": diagsource.Doctor, "status": diagsource.Status} {
		data, err := source()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var head struct {
			Schema string `json:"schema"`
		}
		if err := json.Unmarshal(data, &head); err != nil {
			t.Fatalf("%s: not JSON: %v", name, err)
		}
		if want := "senhub.cli." + name + "/v1"; head.Schema != want {
			t.Errorf("%s schema = %q, want %q", name, head.Schema, want)
		}
	}
}
