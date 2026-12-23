//go:build windows

package auto_update

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
)

// msiRegistryKey is the marker the MSI writes (see packaging/windows/
// senhub-agent.wxs). Its presence means the install is MSI-managed.
const msiRegistryKey = `SOFTWARE\Sensor Factory\SenHub Agent`

// Windows process-creation flags to launch msiexec so it survives this service
// being stopped mid-upgrade.
const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// MSI transport sanity bounds, mirroring the ZIP path (doUpdate): an MSI weighs
// tens of MB, so a body under 1 MB is a landing/error page, and 200 MB caps a
// runaway or truncated transfer.
const (
	maxMSISize = 200 * 1024 * 1024
	minMSISize = 1 * 1024 * 1024
)

// stagedUpdateMaxAge bounds how long an abandoned staging directory may linger
// before the next run sweeps it. A day-old staged MSI is dead weight: msiexec
// caches the running install, so nothing reads it back.
const stagedUpdateMaxAge = 24 * time.Hour

// isMsiManaged reports whether this install was created by the Windows MSI,
// detected via the registry marker. Only then does the agent update by applying
// a new MSI instead of self-replacing its binary, so Windows Installer tracking
// (repair, upgrade, ARP version) stays coherent.
func isMsiManaged() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, msiRegistryKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("Version")
	return err == nil && v != ""
}

// updateStagingBaseDir returns %ProgramData%\SenHub\update — the application-
// owned base under which MSI updates are staged, matching where config
// (%ProgramData%\SenHub) and logs (%ProgramData%\SenHub\logs) already live.
func updateStagingBaseDir() string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	return filepath.Join(programData, "SenHub", "update")
}

// system32Path resolves the System32 directory rather than the process PATH:
// under LocalSystem the PATH is machine-controlled, but resolving an absolute
// path removes any dependency on a writable directory wrongly present in it
// (m5).
func system32Path() string {
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32")
}

func msiexecPath() string {
	return filepath.Join(system32Path(), "msiexec.exe")
}

// applyMsiUpdate downloads the MSI and its detached minisign signature, verifies
// the signature (same key and check as the ZIP archive), stages the MSI in a
// private per-run directory, records the pending update for the boot guard and
// launches msiexec detached to run the MajorUpgrade. msiexec — through the
// Windows Installer service — stops the running service, installs the new
// version and restarts it; so this returns right after launching and the
// caller must not self-exit. Config under %ProgramData%\SenHub is preserved by
// the MSI (config init is idempotent, and the config lives outside the MSI's
// component set).
func (a *autoUpdate) applyMsiUpdate(msiURL, version string) error {
	if a.dryRun {
		a.logger.Info().Str("msi_url", msiURL).Msg("Dry run: skipping MSI update")
		return nil
	}

	msiPath, logPath, stageDir, err := a.stageVerifiedMsi(msiURL, version)
	if err != nil {
		return err
	}
	// Purge the staging dir on every failure after staging; only a successful
	// launch keeps it (msiexec reads it back detached).
	launched := false
	defer func() {
		if !launched {
			if rmErr := os.RemoveAll(stageDir); rmErr != nil {
				a.logger.Warn().Err(rmErr).Str("dir", stageDir).Msg("Failed to clean up staging dir")
			}
		}
	}()

	// The boot guard needs the marker before msiexec can stop the service:
	// written after the signature is verified and the MSI staged, before the
	// launch. Without it a version that installs but crashes at every start
	// would stay installed forever.
	if err := a.rollbackEnvFor("").recordSwap(cliArgs.Version, version); err != nil {
		return fmt.Errorf("recording the pending update: %w", err)
	}

	// Detached so the installer survives this service stopping mid-upgrade.
	// /qn silent; the MSI's MajorUpgrade + ServiceControl restart the service.
	err = a.settingChanged()
	if err == nil {
		err = a.launchMsiInstaller(msiPath, logPath)
	}
	if err != nil {
		a.rollbackEnvFor("").removePath(filepath.Join(a.rollbackEnvFor("").stateDir, pendingFileName))
		return fmt.Errorf("launching msiexec: %w", err)
	}
	launched = true

	a.msiUpgradeLaunched.Store(true)
	a.lastMsiAttempt.Store(&msiAttempt{version: version, logPath: logPath, at: a.nowFn()})
	a.logger.Info().
		Str("msi", msiPath).
		Str("log", logPath).
		Str("version", version).
		Msg("Launched msiexec for MSI-managed upgrade; the installer restarts the service")
	return nil
}

// stageVerifiedMsi downloads the MSI, verifies its signature and stages it in
// a private per-run directory. On error the staging directory is purged; on
// success the caller owns it (msiexec reads it back detached).
func (a *autoUpdate) stageVerifiedMsi(msiURL, version string) (msiPath, logPath, stageDir string, err error) {
	// Defense-in-depth parity with the ZIP path: signature verification below is
	// the real gate, but never even fetch an installer over plaintext HTTP from
	// a config-settable registry URL (m1).
	if !strings.HasPrefix(msiURL, "https://") {
		return "", "", "", fmt.Errorf("unsafe URL scheme - only HTTPS URLs are allowed: %s", msiURL)
	}

	// The version names the staged file, whose path ends up on a command line.
	if _, _, err := parseSemver(version); err != nil {
		return "", "", "", fmt.Errorf("staging the MSI: %w", err)
	}
	// Sweep abandoned stagings from prior runs before we add a new one, so a
	// persistently failing install cannot grow the disk unboundedly (M2).
	sweepStagedUpdates(updateStagingBaseDir(), stagedUpdateMaxAge, a.logger)

	resp, err := a.registryClient().Get(msiURL) // #nosec G107 - URL is validated for HTTPS scheme above
	if err != nil {
		return "", "", "", fmt.Errorf("downloading MSI: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("downloading MSI: HTTP %d %s from %s", resp.StatusCode, resp.Status, msiURL)
	}

	// Reject an error/landing page early: the release server answers unknown
	// paths (e.g. a beta MSI that was never built) with a 200 HTML body, which
	// would otherwise surface later as a misleading signature failure (m2).
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "application/json") {
		return "", "", "", fmt.Errorf("invalid content type for MSI download: %s (expected msi/octet-stream, from %s)",
			contentType, msiURL)
	}

	// Read max+1 so a body pinned exactly at the cap is detected as oversized
	// rather than silently truncated (m2).
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMSISize+1))
	if err != nil {
		return "", "", "", fmt.Errorf("reading MSI body: %w", err)
	}
	if int64(len(body)) > maxMSISize {
		return "", "", "", fmt.Errorf("MSI too large (> %d bytes)", maxMSISize)
	}
	if len(body) < minMSISize {
		return "", "", "", fmt.Errorf("MSI too small: %d bytes (expected at least %d)", len(body), minMSISize)
	}

	if err := a.settingChanged(); err != nil {
		return "", "", "", err
	}
	// Verify BEFORE trusting the file — never hand an unverified MSI to msiexec.
	// Feed the same update_rejected self-metric the ZIP path uses so a
	// mis-published or tampered MSI is visible to fleet monitoring (m3, #266).
	sig, err := a.fetchSignature(msiURL + ".minisig")
	if err != nil {
		agentstate.IncrementUpdateRejected("signature_unavailable")
		return "", "", "", fmt.Errorf("update REJECTED — MSI signature unavailable: %w", err)
	}
	if err := verifyArchiveSignature(body, sig); err != nil {
		agentstate.IncrementUpdateRejected("signature_invalid")
		return "", "", "", fmt.Errorf("update REJECTED — verifying MSI signature: %w", err)
	}
	a.logger.Info().Str("msi_url", msiURL).Msg("Update MSI signature verified")

	// Stage under an application-owned directory with an unpredictable per-run
	// name, never the shared temp dir: msiexec re-reads this file from disk while
	// elevated, so a fixed path in a world-writable location is a TOCTOU handle a
	// local attacker could use to swap in an unverified MSI after the check above.
	stageDir, err = secureStageDir(updateStagingBaseDir())
	if err != nil {
		return "", "", "", fmt.Errorf("staging MSI update: %w", err)
	}
	staged := false
	cleanupDir := stageDir // A refusal returns an empty stageDir, set before the deferred cleanup runs.
	defer func() {
		if !staged {
			if rmErr := os.RemoveAll(cleanupDir); rmErr != nil {
				a.logger.Warn().Err(rmErr).Str("dir", cleanupDir).Msg("Failed to clean up staging dir")
			}
		}
	}()

	// Windows Installer records this file name for the product; a later run of
	// the same MSI by hand is a repair, which looks for the recorded name beside
	// the file launched and fails with 1603 when it differs. The name is ours,
	// never one a server sent.
	msiPath, err = writeStagedFile(stageDir, a.msiFileName(version), body)
	if err != nil {
		return "", "", "", fmt.Errorf("staging MSI: %w", err)
	}
	// The signature does not name the version: an older, genuinely signed
	// MSI served under this URL would downgrade the host, which the MSI now
	// accepts. The version inside the verified file is the binding.
	productVersion, err := a.msiVersionOf(msiPath)
	if err != nil {
		agentstate.IncrementUpdateRejected("version_unreadable")
		return "", "", "", fmt.Errorf("update REJECTED — reading the MSI version: %w", err)
	}
	if !msiVersionMatches(productVersion, version) {
		agentstate.IncrementUpdateRejected("version_mismatch")
		return "", "", "", fmt.Errorf("update REJECTED — the MSI is version %s, expected %s", productVersion, version)
	}
	if err := a.checkMsiEdition(msiPath, stageDir); err != nil {
		return "", "", "", err
	}
	logPath = filepath.Join(stageDir, "senhub-agent-update.log")
	staged = true
	return msiPath, logPath, stageDir, nil
}

// launchMsiInstaller starts the staged MSI. Tests inject a.launchInstaller to
// assert orchestration without spawning a process; production launches msiexec
// detached from an absolute System32 path.
func (a *autoUpdate) launchMsiInstaller(msiPath, logPath string) error {
	if a.launchInstaller != nil {
		return a.launchInstaller(msiPath, logPath)
	}
	cmd := exec.Command(msiexecPath(), "/i", msiPath, "/qn", "/l*v", logPath) // #nosec G204 - fixed args, staged path, absolute msiexec
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// launchMsiRollback stages the signed MSI of a previous version and launches
// it detached: the MajorUpgrade removes the failed product and installs the
// older one, configuration under %ProgramData% is preserved. Never uninstall:
// a full uninstall wipes the configuration.
func (a *autoUpdate) launchMsiRollback(version string) error {
	a = a.outsideCheck()
	if a.dryRun {
		a.logger.Info().Str("version", version).Msg("Dry run: skipping MSI rollback")
		return nil
	}
	// Same registry as the update that is being undone: a host pointed at
	// its own registry must not fetch the previous MSI from the default one.
	registry := ""
	if a.configSource != nil {
		registry = a.configSource.GetConfiguration().Agent.RegistryUrl
	}
	msiURL, err := a.GetMsiUrl(registry, version)
	if err != nil {
		return fmt.Errorf("generating the MSI URL for the rollback to %s: %w", version, err)
	}
	msiPath, logPath, stageDir, err := a.stageVerifiedMsi(msiURL, version)
	if err != nil {
		return err
	}
	launched := false
	defer func() {
		if !launched {
			if rmErr := os.RemoveAll(stageDir); rmErr != nil {
				a.logger.Warn().Err(rmErr).Str("dir", stageDir).Msg("Failed to clean up staging dir")
			}
		}
	}()
	if err := a.launchMsiRollbackInstaller(msiPath, logPath); err != nil {
		return fmt.Errorf("launching the MSI rollback installer: %w", err)
	}
	launched = true
	a.logger.Error().
		Str("version", version).
		Str("msi", msiPath).
		Str("log", logPath).
		Msg("Launched msiexec to install the previous version; Windows Installer stops and restarts the service")
	return nil
}

// launchMsiRollbackInstaller runs the staged rollback MSI detached. The sc.exe
// step that follows the install puts the service restart policy back after
// Windows Installer ran, whatever the restored version does (an older MSI may
// not restore it). Tests inject a.launchRollback.
func (a *autoUpdate) launchMsiRollbackInstaller(msiPath, logPath string) error {
	if a.launchRollback != nil {
		return a.launchRollback(msiPath, logPath)
	}
	sys32 := system32Path()
	cmdExe := filepath.Join(sys32, "cmd.exe")
	cmdLine := fmt.Sprintf(
		`"%s" /d /c start "" /wait "%s" /i "%s" /qn /l*v "%s" & "%s" failure senhub-agent reset= 86400 actions= restart/10000/restart/10000/restart/10000`,
		cmdExe, filepath.Join(sys32, "msiexec.exe"), msiPath, logPath, filepath.Join(sys32, "sc.exe"))
	cmd := exec.Command(cmdExe) // #nosec G204 - fixed interpreter, staged paths quoted above
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       cmdLine,
		CreationFlags: detachedProcess | createNewProcessGroup,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// msiVersionOf reads the ProductVersion of a staged MSI; tests replace the
// reader, their fixtures are not MSI databases.
func (a *autoUpdate) msiVersionOf(path string) (string, error) {
	if a.readMsiVersion != nil {
		return a.readMsiVersion(path)
	}
	return msiProductVersion(path)
}
