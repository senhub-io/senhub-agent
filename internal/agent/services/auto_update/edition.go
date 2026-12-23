package auto_update

import (
	"debug/buildinfo"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// msiAgentFile is the File Id of the agent in packaging/windows/senhub-agent.wxs, which is also its name inside the cabinet.
const msiAgentFile = "SenHubAgentExe"

// Editions an updater can be built for; the values are those of extensionhost.Edition.
const (
	EditionOSS  = "oss"
	EditionFull = "enterprise"
)

// The names the release files of each edition start with.
const (
	archiveOSS  = "senhub-agent-oss"
	archiveFull = "senhub-agent"
)

// The main package the Go toolchain writes in the build information of each edition; every published release has it.
const (
	mainPackageOSS  = "senhub-agent.go/cmd/agent"
	mainPackageFull = "github.com/senhub-io/senhub-agent-enterprise/cmd/agent"
)

func archiveBaseForEdition(edition string) string {
	switch edition {
	case EditionOSS:
		return archiveOSS
	case EditionFull:
		return archiveFull
	default:
		return ""
	}
}

var errEditionUnknown = errors.New("the edition of this build cannot be told, so no update is installed; install the new version by hand from the release page")

func archiveBaseOfBinary(path string) (string, error) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading the build information: %w", err)
	}

	switch info.Path {
	case mainPackageOSS:
		return archiveOSS, nil
	case mainPackageFull:
		return archiveFull, nil
	default:
		return "", fmt.Errorf("unknown main package %q", info.Path)
	}
}

// readArchiveBase is a variable so tests can use files that are not Go
// executables.
var readArchiveBase = archiveBaseOfBinary

// checkEdition refuses a downloaded agent of another edition; the signature
// proves who published a file, not which edition it holds.
func (a *autoUpdate) checkEdition(binary string) error {
	if a.archiveBase == "" {
		return errEditionUnknown
	}

	got, err := readArchiveBase(binary)
	if err != nil {
		agentstate.IncrementUpdateRejected("edition_unreadable")
		a.logger.Error().Err(err).Str("expected", a.archiveBase).Msg("Update refused: the edition of the downloaded agent cannot be read")
		return fmt.Errorf("update REJECTED — reading the edition of the downloaded agent: %w", err)
	}

	if got != a.archiveBase {
		agentstate.IncrementUpdateRejected("edition_mismatch")
		a.logger.Error().Str("expected", a.archiveBase).Str("downloaded", got).Msg("Update refused: the downloaded agent is another edition")
		return fmt.Errorf("update REJECTED — the downloaded agent is %s, this agent updates from %s", got, a.archiveBase)
	}

	return nil
}

// onlyExtractedAgent returns the agent extracted into dir: the file named msiAgentFile,
// or the only file there whatever its name, since expand.exe names a single file differently.
// The edition check on the result stays the proof.
func onlyExtractedAgent(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("read extraction directory: %w", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if entry.Name() == msiAgentFile {
			return filepath.Join(dir, msiAgentFile), nil
		}
		files = append(files, entry.Name())
	}

	if len(files) == 1 {
		return filepath.Join(dir, files[0]), nil
	}
	return "", fmt.Errorf("extracted agent: found %d regular files; %s is missing", len(files), msiAgentFile)
}
