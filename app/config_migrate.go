// `agent config migrate` — convert a legacy monolithic configuration
// file into the 0.2.x+ multi-file layout (agent.yaml + probes.d/ +
// strategies.d/). Idempotent: a config already in the multi-file
// shape produces a "nothing to do" exit. The original file is
// preserved as a timestamped backup before any change.
//
// The conversion engine lives in package configuration
// (MigrateToMultiFile) so the boot-time seal can harmonise installs
// onto the same layout before sealing secrets. This file is just the
// CLI surface around it.
package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/configuration"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/cliexit"
)

// migrateConfig is the CLI wrapper around runMigrateConfig: it prints
// to the process streams and exits non-zero on any error.
func migrateConfig(configPath string) {
	if code := runMigrateConfig(configPath, os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// runMigrateConfig drives configuration.MigrateToMultiFile, prints
// human-readable progress to stdout and diagnostics to stderr, and
// returns the exit code (0 on success, cliexit.Failure otherwise).
func runMigrateConfig(configPath string, stdout, stderr io.Writer) int {
	if configPath == "" {
		fmt.Fprintln(stderr, "config migrate: no config path provided")
		return cliexit.Failure
	}

	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}
	fmt.Fprintf(stdout, "Migrating configuration: %s\n", configPath)

	result, err := configuration.MigrateToMultiFile(configPath, newCheckLogger("configuration.migrate"))
	if err != nil {
		fmt.Fprintf(stderr, "config migrate: %v\n", err)
		return cliexit.Failure
	}

	if result.AlreadyMultiFile {
		fmt.Fprintln(stdout, "  [OK] file already in multi-file layout — nothing to do")
		return 0
	}

	fmt.Fprintf(stdout, "  [OK] backup written: %s\n", result.BackupPath)
	fmt.Fprintln(stdout, "  [OK] agent.yaml written (globals only)")
	if result.WroteProbes {
		fmt.Fprintf(stdout, "  [OK] %d probe file(s) written under probes.d/\n", result.ProbeCount)
	}
	if result.StrategyCount > 0 {
		fmt.Fprintf(stdout, "  [OK] %d strategy file(s) written under strategies.d/\n", result.StrategyCount)
	}

	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Migration complete. The agent will read the same configuration as before.")
	fmt.Fprintf(stdout, "Backup of the monolithic source: %s\n", result.BackupPath)
	fmt.Fprintln(stdout, "Comments from the source file were NOT carried into the fragments —")
	fmt.Fprintln(stdout, "edit them back into the new files if you want them inline.")
	return 0
}

// newCheckLogger builds the WARN-level module logger used by the
// migrate command to surface loader diagnostics (legacy detection,
// duplicate strategies) and any backup-restore warning.
func newCheckLogger(module string) *agentLogger.ModuleLogger {
	zlog := zerolog.New(os.Stderr).Level(zerolog.WarnLevel)
	base := (*agentLogger.Logger)(&zlog)
	return agentLogger.NewModuleLogger(base, module)
}
