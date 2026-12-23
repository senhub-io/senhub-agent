//go:build windows

package auto_update

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// msiAgentFile is the File Id of the agent in packaging/windows/senhub-agent.wxs, which is also its name inside the cabinet.
const msiAgentFile = "SenHubAgentExe"

// extractMsiAgent writes the agent an MSI installs into dir and returns its path, without running the installer.
func extractMsiAgent(msiPath, dir string) (string, error) {
	cabinet, err := msiFirstString(msiPath, "SELECT `Cabinet` FROM `Media`")
	if err != nil {
		return "", fmt.Errorf("read MSI cabinet: %w", err)
	}
	if !strings.HasPrefix(cabinet, "#") {
		return "", fmt.Errorf("MSI cabinet %q is not embedded", cabinet)
	}

	cab := filepath.Join(dir, "payload.cab")
	if err := msiSaveStream(msiPath, strings.TrimPrefix(cabinet, "#"), cab); err != nil {
		return "", fmt.Errorf("save MSI cabinet %q: %w", cabinet, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// The cabinet is LZX compressed, which the standard library does not read.
	cmd := exec.CommandContext(ctx, filepath.Join(system32Path(), "expand.exe"), cab, "-F:"+msiAgentFile, dir) // #nosec G204 - fixed program from System32, paths this process created
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("expand MSI cabinet: %w: %s", err, strings.TrimSpace(string(output)))
	}

	exe := filepath.Join(dir, msiAgentFile)
	if _, err := os.Stat(exe); err != nil {
		return "", fmt.Errorf("stat extracted agent: %w", err)
	}
	return exe, nil
}

// checkMsiEdition refuses a verified MSI that installs another edition.
func (a *autoUpdate) checkMsiEdition(msiPath, stageDir string) (err error) {
	dir, err := os.MkdirTemp(stageDir, "edition-*")
	if err != nil {
		return fmt.Errorf("create MSI edition staging directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			a.logger.Warn().Err(removeErr).Str("dir", dir).Msg("Failed to remove MSI edition staging directory")
		}
	}()

	extract := extractMsiAgent
	if a.extractMsi != nil {
		extract = a.extractMsi
	}

	exe, err := extract(msiPath, dir)
	if err != nil {
		agentstate.IncrementUpdateRejected("edition_unreadable")
		a.logger.Error().Err(err).Str("expected", a.archiveBase).Msg("Update refused: the agent inside the MSI cannot be read")
		return fmt.Errorf("update REJECTED — reading the agent inside the MSI: %w", err)
	}
	return a.checkEdition(exe)
}
