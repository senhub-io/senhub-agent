package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/kardianos/service"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/diagsource"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
)

// installDiagnosticSources lets an extension read the doctor and status
// reports the CLI prints, computed in the agent's own process.
func installDiagnosticSources(s service.Service, args *cliArgs.ParsedArgs, log *agentLogger.Logger) {
	diagsource.Install(
		func() ([]byte, error) {
			resolved, origin, err := resolveCLIConfigPath(args.ConfigPath)
			if err != nil {
				return nil, fmt.Errorf("resolving the config path: %w", err)
			}
			d := newDoctorDeps(resolved)
			if origin == originDefault {
				if _, statErr := os.Stat(resolved); errors.Is(statErr, os.ErrNotExist) {
					d.defaultMissing = true
				}
			}
			var buf bytes.Buffer
			// The exit code is in the report's header already.
			executeDoctor(d, origin, true, &buf)
			return buf.Bytes(), nil
		},
		func() ([]byte, error) {
			var buf bytes.Buffer
			runStatusWith(s, args, log, true, &buf)
			return buf.Bytes(), nil
		},
	)
}
