package auto_update

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aead.dev/minisign"
	"github.com/hashicorp/go-version"
	"github.com/ybbus/httpretry"
	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/periodic_scheduler"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/logger"
)

var (
	DEFAULT_REGISTRY_URL            = "https://eu-west-1.intake.senhub.io"
	VERSION_METADATA_LIST_PATH      = "/releases/releases.json"
	VERSION_METADATA_LIST_BETA_PATH = "/releases/beta/releases.json"
	VERSION_METADATA_PATH           = "/download/%s/metadata.json"
	VERSION_BINARY_PATH             = "/download/%s/%s"
	DEFAULT_UPDATE_CHECK_INTERVAL   = 1 * time.Hour
)

// msiManaged is the seam over isMsiManaged() so tests can exercise the
// MSI-managed branches on any platform.
var msiManaged = isMsiManaged

// ConfigSource defines interface for auto-update configuration access
// This allows auto-update to work with both local and remote configurations
type ConfigSource interface {
	// GetConfiguration returns the agent configuration data
	GetConfiguration() configuration.ConfigurationData
	// OnConfigChanged registers a callback for configuration changes
	OnConfigChanged(callback func(string))
}

// Register an event on remote config change
// This function checks for update and applies the update if required

type AutoUpdate interface {
	lifecycle.Service
	Update(expectedVersion string, registryUrl ...string) (bool, error)
	CheckForNewVersion(includeBeta bool) (*VersionMetadata, error)
	ListAvailableVersions(includeBeta bool) ([]VersionMetadata, error)
}

type AutoUpdateConfig struct {
	ConfigSource ConfigSource
	Logger       *logger.Logger
	DryRun       bool
	// OperatorDriven marks an updater built by the `senhub-agent update` CLI,
	// which runs as root at the operator's request. Only such an updater may
	// replace the binary on Linux; the in-process periodic checker inside the
	// daemon must not (#794).
	OperatorDriven bool
	// IncludeBeta is the channel "latest" resolves on when there is no
	// ConfigSource to read it from: the update CLI reads it from the
	// configuration file itself.
	IncludeBeta bool
	// Edition is the edition of the running build (EditionOSS or EditionFull);
	// updates come from the files of the same edition, and with any other
	// value every update is refused.
	Edition string
}

type autoUpdate struct {
	configSource ConfigSource
	logger       *logger.ModuleLogger
	httpClient   *http.Client
	scheduler    *periodic_scheduler.PeriodicScheduler
	includeBeta  bool
	// runCtx is the lifecycle context Start received, kept so a
	// scheduler recreated on an interval change stays attached to the
	// agent's cancellation root.
	runCtx context.Context
	dryRun bool
	// resolved is the concrete version the last Update call resolved, read by
	// the update CLI to say what it installed or would install.
	resolved string
	// cycleMu keeps the scheduler and a configuration reload from running two
	// update cycles at once: both would download and swap the binary.
	cycleMu sync.Mutex
	// rerunCycle records a check that arrived during a cycle, so a reload
	// is not lost until the next scheduled tick.
	rerunCycle atomic.Bool
	// scope is the setting the check in progress started with; nil outside a check. Guarded by cycleMu.
	scope *checkScope
	// acquireUpdateLock replaces the cross-process update lock in tests.
	acquireUpdateLock func() (func(), error)
	// targetPath is the executable to replace; empty means the running
	// one. Set by tests so an update never lands on the test binary.
	targetPath string
	// downloadWait is the first pause between archive download attempts;
	// nil means the default. Tests set it to zero.
	downloadWait *time.Duration
	// downloadIdle is how long the archive body may stay silent before the
	// attempt is abandoned; nil means archiveDownloadIdle.
	downloadIdle *time.Duration
	// operatorDriven is true for the root-run `senhub-agent update` CLI and
	// false for the daemon's periodic checker. See selfApplyRefusal.
	operatorDriven bool
	// msiUpgradeLaunched is set when an MSI-managed update handed the upgrade
	// to msiexec. msiexec stops+restarts the service itself, so the periodic
	// checker must NOT self-exit (which would race the installer). Accessed by
	// concurrent Update() cycles (onConfigChange + the periodic scheduler), so
	// it is atomic and reset at the top of each Update.
	msiUpgradeLaunched atomic.Bool
	stopRequested      atomic.Bool // a clean SCM stop is in flight; see checkForUpdateOnce
	// betaMsiWarned records that we already warned that an opted-in beta cannot
	// be delivered as an MSI, so the warning is emitted once, not every cycle.
	betaMsiWarned atomic.Bool
	// rollbackSkipWarned records that we already said a rolled-back version is
	// being skipped, so the hourly cycle does not repeat it.
	rollbackSkipWarned atomic.Bool
	// stateDir holds the update markers; empty means the agent's own state
	// directory. Set by tests.
	stateDir string
	// seqDir, when set, holds the list sequence floor instead of stateDir.
	// The root update unit keeps it in a directory the service cannot write,
	// so a compromised service cannot lower the floor and replay an old list.
	seqDir string
	// resultPoll is the pause between reads of the root unit's result file;
	// nil means resultPollEvery. Tests set it small.
	resultPoll *time.Duration
	// archiveBase names the release files downloaded
	// (senhub-agent-oss for the open source edition, senhub-agent for the full
	// one); empty refuses every update.
	archiveBase string
	// launchInstaller runs the staged MSI. Nil in production (the real msiexec
	// launch is used); injected by tests to assert applyMsiUpdate orchestration
	// without spawning a process.
	launchInstaller func(msiPath, logPath string) error
	// launchRollback runs the staged MSI of a rollback to the previous
	// version. Nil in production; injected by tests.
	launchRollback func(msiPath, logPath string) error
	// readMsiVersion replaces the msi.dll ProductVersion reader in tests.
	readMsiVersion func(path string) (string, error)
	// extractMsi replaces the extraction of the agent from an MSI in tests.
	extractMsi func(msiPath, dir string) (string, error)
	// lastMsiAttempt records the last version handed to msiexec, the log it
	// wrote to and when it was launched. msiexec is detached and
	// fire-and-forget, so a failed install is otherwise invisible: if a later
	// cycle still wants that same version past the apply grace period, the
	// install did not take — surface it instead of silently re-staging (m8).
	lastMsiAttempt atomic.Pointer[msiAttempt]
	// now replaces time.Now for the MSI attempt grace period and rollback
	// records; nil means time.Now. Set by tests.
	now func() time.Time
	// enabled remembers auto_update.enabled so a change made while the
	// agent runs is logged once.
	enabled enabledState
	// goos replaces runtime.GOOS in the decision of a server-driven update;
	// empty means the running one. Set by tests.
	goos string
	// listRetryWait is the pause before a version list pair is fetched again;
	// nil means the default. Tests set it to zero.
	listRetryWait *time.Duration
	// installMSI replaces applyMsiUpdate in tests of the server-driven path.
	installMSI func(msiURL, version string) error
	// selfReplace remembers the last known self-replaceability so a change
	// (a privileged installer registered or removed while the agent runs)
	// is pushed to status listeners once.
	selfReplace selfReplaceState
}

// msiAttempt is the record of a launched MSI upgrade used to detect a
// previous install that never applied (m8).
type msiAttempt struct {
	version string
	logPath string
	at      time.Time
}

func NewAutoUpdate(config AutoUpdateConfig) AutoUpdate {
	// Create module-specific logger for auto-update service
	moduleLogger := logger.NewModuleLogger(config.Logger, "service.auto_update")

	httpClient := httpretry.NewDefaultClient(
		httpretry.WithMaxRetryCount(3),
	)

	au := &autoUpdate{
		configSource: config.ConfigSource,
		logger:       moduleLogger,
		httpClient:   httpClient,
		dryRun:       config.DryRun,

		operatorDriven: config.OperatorDriven,
		includeBeta:    config.IncludeBeta,
		archiveBase:    archiveBaseForEdition(config.Edition),
	}
	// The daemon's boot guard rolls a failed MSI update back by launching the
	// previous MSI; register the launcher the rollback env will pick up. The
	// operator-driven update CLI runs outside the service lifecycle and never
	// registers one.
	if !config.OperatorDriven && msiManaged() {
		registerMsiRollback(au.launchMsiRollback)
	}
	return au
}
func (a *autoUpdate) GetName() string {
	return "AutoUpdate"
}

func (a *autoUpdate) createScheduler() {
	var scheduler periodic_scheduler.PeriodicScheduler
	if a.scheduler != nil {
		scheduler := *a.scheduler
		// shutdown existing scheduler
		if err := scheduler.Shutdown(context.Background()); err != nil {
			a.logger.Error().
				Err(err).
				Msg("Failed to shutdown existing scheduler")
		}
	}
	scheduler = periodic_scheduler.NewPeriodicScheduler(periodic_scheduler.PeriodicSchedulerConfig{
		Interval:          a.GetUpdateCheckInterval(),
		MaxRetries:        3,
		ExecuteOnStart:    true,
		ExecuteOnShutdown: false,
		Execute:           a.PeriodicalCheckForUpdate,
	}, a.logger.Logger)

	a.scheduler = &scheduler
}

func (a *autoUpdate) Start(ctx context.Context) error {
	a.stopRequested.Store(false)
	a.runCtx = ctx
	enabled, _ := a.effectiveSettings()
	a.noteEnabled(enabled)
	a.configSource.OnConfigChanged(a.onConfigChange)
	setResumeHook(a.checkAfterResume)
	setDirectiveHook(a.checkAfterDirective)
	setSettingHook(a.publishSetting)

	a.noteSelfReplace()
	a.publishSetting()

	a.createScheduler()
	if err := (*a.scheduler).Start(ctx); err != nil {
		a.logger.Error().
			Err(err).
			Msg("Failed to start scheduler")
		return fmt.Errorf("failed to start auto-update scheduler: %w", err)
	}

	return nil
}

func (a *autoUpdate) Shutdown(ctx context.Context) error {
	// First of all: a check in progress then stops before it can install.
	a.stopRequested.Store(true)
	setResumeHook(nil)
	setDirectiveHook(nil)
	setSettingHook(nil)
	if a.scheduler == nil {
		return nil
	}
	if err := (*a.scheduler).Shutdown(ctx); err != nil {
		a.logger.Error().
			Err(err).
			Msg("Failed to shutdown scheduler")
		return fmt.Errorf("failed to shutdown auto-update scheduler: %w", err)
	}
	return nil
}

func (a *autoUpdate) onConfigChange(string) {
	enabled, _ := a.effectiveSettings()
	a.noteEnabled(enabled)
	a.publishSetting()
	if err := a.PeriodicalCheckForUpdate(); err != nil {
		a.logger.Error().
			Err(err).
			Msg("Failed to check for update during config change")
	}
	// Recreate scheduler if interval changed (without re-registering callback)
	if a.scheduler != nil && (*a.scheduler).GetInterval() != a.GetUpdateCheckInterval() {
		if err := (*a.scheduler).Shutdown(context.Background()); err != nil {
			a.logger.Error().
				Err(err).
				Msg("Failed to shutdown scheduler during config change")
		}
		a.createScheduler()
		// The replacement scheduler inherits the SAME lifecycle context
		// as the one it replaces. Passing nil here used to hand the
		// restarted scheduler no external cancellation at all — an
		// interval change silently detached auto-update from agent
		// shutdown (#285).
		if err := (*a.scheduler).Start(a.runCtx); err != nil {
			a.logger.Error().
				Err(err).
				Msg("Failed to restart scheduler during config change")
		}
	}
}

func (a *autoUpdate) Update(expectedVersionStr string, registryUrl ...string) (bool, error) {
	// A prior cycle's MSI-launched state must not leak into this decision: reset
	// before we decide, so PeriodicalCheckForUpdate reads a value set (or not) by
	// this same cycle.
	a.msiUpgradeLaunched.Store(false)
	a.resolved = ""

	var registry string
	if len(registryUrl) > 0 {
		registry = registryUrl[0]
	}

	var expectedVersion string
	if a.operatorDriven {
		resolved, err := a.resolveVersion(
			expectedVersionStr,
			a.GetRegistryUrl(registry),
		)
		if err != nil {
			return false, err
		}
		expectedVersion = resolved
	} else {
		expectedVersion = a.getExpectedVersion(
			expectedVersionStr,
			a.GetRegistryUrl(registry),
		)
		if err := a.settingChanged(); err != nil {
			return false, err
		}
	}
	a.resolved = expectedVersion

	currentVersionStr := cliArgs.Version
	if expectedVersion != "" && expectedVersion == cliArgs.Version {
		agentstate.SetUpdateAvailability(expectedVersion, false)
	}
	if expectedVersion == "" || expectedVersion == cliArgs.Version {
		a.logger.Debug().Msg("No update required")
		return false, nil
	}

	// Auto-update used to fire on any version-string mismatch — including
	// downgrades. An agent running a beta would silently revert to the
	// latest prod when the update server's "latest" alias resolved to a
	// release older than the running beta. The daemon and `update latest`
	// keep strict-greater-than per semver, with pre-release ordering
	// honoured; a version the operator names on the command line is
	// installed even when older, except on an MSI install.
	operatorExplicit := a.operatorDriven && IsExactVersion(expectedVersionStr)
	proceed, downgrade, err := decideUpdate(currentVersionStr, expectedVersion, operatorExplicit, msiManaged())
	if err != nil {
		if operatorExplicit {
			return false, err
		}
		a.logger.Warn().
			Str("current_version", currentVersionStr).
			Str("expected_version", expectedVersion).
			Err(err).
			Msg("Auto-update skipped: cannot parse version for comparison")
		return false, nil
	}
	if !proceed {
		a.logger.Debug().
			Str("current_version", currentVersionStr).
			Str("expected_version", expectedVersion).
			Msg("Auto-update skipped: expected version is not newer than current")
		agentstate.SetUpdateAvailability(expectedVersion, false)
		return false, nil
	}
	if downgrade {
		a.logger.Info().
			Str("current_version", currentVersionStr).
			Str("expected_version", expectedVersion).
			Msg("Installing an older version on the operator's request")
	}
	if !downgrade {
		agentstate.SetUpdateAvailability(expectedVersion, true)
	}

	a.logger.Info().
		Str("current_version", currentVersionStr).
		Str("expected_version", expectedVersion).
		Msg("Update required")

	// The operator naming a version on the command line keeps the last word;
	// the periodic check does not retry a version that failed to boot — or
	// whose MSI never applied — until a newer one is released. Checked before
	// the MSI branch so it covers both delivery paths.
	if !a.operatorDriven {
		if skip, rec := a.rollbackEnvFor("").skipsVersion(expectedVersion); skip {
			if a.rollbackSkipWarned.CompareAndSwap(false, true) {
				a.logger.Warn().
					Str("skipped_version", expectedVersion).
					Str("failed_version", rec.FailedVersion).
					Msg("Auto-update skipped: that version failed to start after an earlier update and was rolled back; waiting for a newer release")
			}
			return false, nil
		}
	}

	// MSI-managed installs update by applying a new signed MSI rather than
	// self-replacing the binary, so Windows Installer tracking (repair,
	// upgrade, ARP version) stays coherent. Gated on isMsiManaged(), which is
	// only true on an MSI install — a ZIP/script install keeps the binary path
	// below unchanged.
	if msiManaged() {
		// The MSI build matrix does not (and cannot: ProductVersion carries no
		// pre-release suffix) publish beta MSIs. On an include_beta MSI host,
		// 'latest' can resolve to a beta whose MSI is never built — downloading
		// it would 404 to an HTML landing page and surface as an hourly
		// "signature verification failed". Skip it and stay put (M4).
		if IsBetaVersion(expectedVersion) {
			if a.operatorDriven {
				return false, fmt.Errorf("%s is a beta release, and beta releases are not published as MSI; this MSI-managed install stays on %s", expectedVersion, currentVersionStr)
			}
			if a.betaMsiWarned.CompareAndSwap(false, true) {
				a.logger.Warn().
					Str("expected_version", expectedVersion).
					Msg("Beta releases are not available as MSI; staying on current version")
			}
			return false, nil
		}

		// If a previous cycle already launched an MSI for this exact version and
		// we are still here wanting it past the apply grace period, the install
		// did not apply (1618, a policy block, a service-stop timeout...):
		// msiexec restarts the service on success, so a surviving process on the
		// same version is the failure signal. Mark it so neither path retries
		// (m8). Within the grace period msiexec may still be running: wait.
		if prev := a.lastMsiAttempt.Load(); prev != nil && canonicalVersion(prev.version) == canonicalVersion(expectedVersion) {
			if a.msiAttemptFailed(expectedVersion) {
				a.markMsiInstallFailed(expectedVersion, prev.logPath)
				return false, nil
			}
			a.logger.Debug().
				Str("version", expectedVersion).
				Msg("Previous MSI launch for this version is still within its apply grace period; not relaunching")
			return false, nil
		}

		msiURL, err := a.GetMsiUrl(registry, expectedVersion)
		if err != nil {
			a.logger.Error().Err(err).Msg("Failed to generate MSI URL")
			return false, err
		}
		a.logger.Info().Str("msi_url", msiURL).Msg("Applying MSI-managed update")
		if err := a.msiInstaller()(msiURL, expectedVersion); err != nil {
			if !errors.Is(err, errSettingChanged) {
				a.logger.Error().Err(err).Msg("Failed to apply MSI update")
			}
			return false, err
		}
		return true, nil
	}

	binaryUrl, err := a.GetBinaryUrl(registry, expectedVersion)
	if err != nil {
		a.logger.Error().
			Err(err).
			Msg("Failed to generate binary URL")
		return false, err
	}

	if !a.operatorDriven {
		// The binary on disk may already be this version, written by an
		// "update --no-restart" the service has not restarted into yet;
		// applying it again would keep it as the "previous" binary.
		if a.rollbackEnvFor("").stagedAwaitingRestart(expectedVersion) {
			a.logger.Info().
				Str("version", expectedVersion).
				Msg("Auto-update skipped: this version is already installed and waits for a service restart")
			return false, nil
		}
	}

	// Refuse to replace the binary from inside the daemon where the platform
	// does not allow it. Checked BEFORE the download: there is no point
	// fetching an artifact we will not install, and an hourly download that
	// always ends in a permission error is the failure #377 described.
	if refusal := a.selfApplyRefusal(); refusal != "" {
		a.logger.Info().
			Str("available_version", expectedVersion).
			Msg(refusal)
		return false, nil
	}

	a.logger.Debug().
		Str("binary_url", binaryUrl).
		Msg("Downloading binary")

	err = a.doUpdate(binaryUrl, expectedVersion)
	if err != nil {
		if !errors.Is(err, errSettingChanged) {
			a.logger.Error().
				Err(err).
				Msg("Failed to update binary")
		}
		return false, err
	}

	return true, nil
}

// ResolvedVersion returns the version the last Update call resolved its
// request to, or "" before any call.
func (a *autoUpdate) ResolvedVersion() string { return a.resolved }

// msiFileName is the name the MSI of a version is published under for
// this edition and architecture.
//
// Derive the arch from the running binary, matching the ZIP path
// (getBinaryNameForOptions). Today the ship matrix is windows/amd64 only,
// but a future windows/arm64 build carrying the MSI marker must not silently
// fetch an amd64 MSI (m9).
func (a *autoUpdate) msiFileName(version string) string {
	return fmt.Sprintf("%s-%s-%s.msi", a.archiveBase, version, runtime.GOARCH)
}

// GetMsiUrl builds the download URL of the per-version MSI installer, alongside
// the ZIP path. The filename matches what the windows-msi workflow publishes
// (<archive base>-<version>-amd64.msi); a detached minisign signature is expected
// next to it as <url>.minisig, verified exactly like the ZIP archive.
func (a *autoUpdate) GetMsiUrl(registryUrl, version string) (string, error) {
	if a.archiveBase == "" {
		return "", errEditionUnknown
	}
	registryUrl = a.GetRegistryUrl(registryUrl)
	downloadPath := fmt.Sprintf(VERSION_BINARY_PATH, FormatVersionForUrl(version), a.msiFileName(version))
	return url.JoinPath(registryUrl, downloadPath)
}

// doUpdate downloads the per-platform release ZIP, extracts the agent
// binary from inside it and applies the upgrade via selfupdate.Apply
// (atomic rename). Pre-0.2.0 the registry served raw binaries directly;
// 0.2.0+ wraps them in OS-named ZIPs so the file name matches what an
// operator downloading from the GitHub release would see, and so the
// release matrix stops shipping duplicate raw + zipped variants.
func (a *autoUpdate) doUpdate(downloadURL, toVersion string) error {
	if a.dryRun {
		a.logger.Info().Msg("Dry run: Skipping update")
		return nil
	}

	if !strings.HasPrefix(downloadURL, "https://") {
		return fail(ReasonDownload, fmt.Errorf("unsafe URL scheme - only HTTPS URLs are allowed: %s", downloadURL))
	}
	setStatus(Status{State: StateDownloading, Target: toVersion})

	a.logger.Info().
		Str("download_url", downloadURL).
		Msg("Downloading update archive")

	// Use the retry-wrapped client (a.httpClient), not http.DefaultClient:
	// the default client has no timeout, so a CDN that accepts the
	// connection but never sends bytes would hang this goroutine
	// forever — and since the caller os.Exit(0)s on success, a hung
	// download silently stalls the hourly update check with no log.
	// The archive goes to disk, next to the binary it will replace, and
	// the minisign digest is computed on the way through. Buffering it in
	// memory, then the decompressed binary again, cost about 250 MB on a
	// 100 MB binary and got the updater OOM-killed on a 2 GB host without
	// swap (#891). The binary's directory is chosen over the system temp
	// directory because the latter is often a tmpfs, which is RAM too.
	target, err := a.targetBinaryPath()
	if err != nil {
		return fail(ReasonInstall, err)
	}
	archive, err := os.CreateTemp(filepath.Dir(target), ".senhub-agent-update-*.zip")
	if err != nil {
		return fail(ReasonInstall, fmt.Errorf("creating the update archive next to %s: %w", target, err))
	}
	archivePath := archive.Name()
	defer os.Remove(archivePath)

	digest, size, err := a.downloadArchive(downloadURL, archive)
	if closeErr := archive.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fail(ReasonDownload, fmt.Errorf("writing update archive to %s: %w", archivePath, err))
	}
	if size > maxArchiveSize {
		return fail(ReasonDownload, fmt.Errorf("update archive too large (> %d bytes)", maxArchiveSize))
	}
	if size < 1024*1024 {
		return fail(ReasonDownload, fmt.Errorf("update archive too small: %d bytes (expected at least 1MB)", size))
	}

	if err := a.settingChanged(); err != nil {
		return err
	}
	// Verify the detached minisign signature of the archive BEFORE
	// parsing it as a ZIP: integrity must not rest on TLS to a
	// config-settable registry URL (#266). A missing or invalid
	// signature is either a mis-published release or a tampered
	// artifact — refuse loudly either way.
	signature, err := a.fetchSignature(downloadURL + ".minisig")
	if err != nil {
		agentstate.IncrementUpdateRejected("signature_unavailable")
		return fail(ReasonSignature, fmt.Errorf("update REJECTED — signature unavailable: %w", err))
	}
	if err := verifyArchiveFile(digest, archivePath, signature); err != nil {
		agentstate.IncrementUpdateRejected("signature_invalid")
		return fail(ReasonSignature, fmt.Errorf("update REJECTED — %w", err))
	}
	a.logger.Info().Msg("Update archive signature verified")

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fail(ReasonInstall, fmt.Errorf("opening update archive as zip: %w", err))
	}
	defer func() {
		if cErr := zr.Close(); cErr != nil {
			a.logger.Warn().Err(cErr).Str("archive", archivePath).Msg("Failed to close update archive")
		}
	}()

	// The archive ships exactly one entry: the agent binary. On
	// Windows it's named `senhub-agent.exe`; everywhere else
	// `senhub-agent`. We accept either to be tolerant of an
	// upgrade-from-different-OS-arch packaging mistake.
	var entry *zip.File
	for _, f := range zr.File {
		if f.Name == "senhub-agent" || f.Name == "senhub-agent.exe" {
			entry = f
			break
		}
	}
	if entry == nil {
		names := make([]string, 0, len(zr.File))
		for _, f := range zr.File {
			names = append(names, f.Name)
		}
		return fail(ReasonInstall, fmt.Errorf("update archive does not contain senhub-agent binary; found entries: %v", names))
	}

	a.logger.Info().
		Int64("archive_size", size).
		Uint64("binary_size", entry.UncompressedSize64).
		Msg("Update archive download validation passed, applying update")

	rc, err := entry.Open()
	if err != nil {
		return fail(ReasonInstall, fmt.Errorf("opening binary entry inside archive: %w", err))
	}
	defer rc.Close()

	env := a.rollbackEnvFor(target)
	var keepErr error
	ready := func(newPath string) error {
		if err := a.checkEdition(newPath); err != nil {
			return err
		}
		// A refused download leaves the previous binary copy as it was.
		if toVersion != "" {
			keepErr = env.keepPreviousBinary()
		}
		if keepErr != nil {
			a.logger.Warn().Err(keepErr).Str("binary", target).
				Msg("Could not keep the current binary for rollback; this update cannot be rolled back automatically")
		}
		return a.settingChanged()
	}

	setStatus(Status{State: StateInstalling, Target: toVersion})
	if err := applyBinary(rc, target, ready); err != nil {
		return fail(ReasonInstall, fmt.Errorf("failed to apply update: %w", err))
	}

	if toVersion != "" && keepErr == nil {
		if err := env.recordSwap(cliArgs.Version, toVersion); err != nil {
			a.logger.Warn().Err(err).Str("state_dir", env.stateDir).
				Msg("Could not record the update for rollback; this update will not be rolled back automatically")
		}
	}

	a.logger.Info().Msg("Update applied successfully")
	return nil
}

// targetBinaryPath is the executable the update replaces: the running
// one, unless a test pointed the updater elsewhere.
func (a *autoUpdate) targetBinaryPath() (string, error) {
	if a.targetPath != "" {
		return a.targetPath, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locating the running executable: %w", err)
	}
	return exe, nil
}

const (
	maxArchiveSize       = 200 * 1024 * 1024
	archiveDownloadTries = 4
	archiveDownloadWait  = 2 * time.Second
	// archiveDownloadIdle bounds the silence on an open archive body. A cut
	// stream is retried, but a stalled one (connection open, no byte) would
	// otherwise be waited on forever.
	archiveDownloadIdle = 60 * time.Second
)

// downloadArchive fetches the release archive into file and returns the
// digest computed on the way through. The retry of the HTTP client covers
// the connection only; a stream cut halfway through the body (a CDN that
// resets about half of the large downloads) is final for it. The whole
// request is therefore repeated here, from an emptied file, with a growing
// pause.
//
// The archive is asked for as it is stored: a transparent gzip layer
// would hash the decompressed stream, and the signature covers the zip.
func (a *autoUpdate) downloadArchive(downloadURL string, file *os.File) (*minisign.Reader, int64, error) {
	var lastErr error
	wait := archiveDownloadWait
	if a.downloadWait != nil {
		wait = *a.downloadWait
	}
	for attempt := 1; attempt <= archiveDownloadTries; attempt++ {
		if attempt > 1 {
			a.logger.Warn().Err(lastErr).Int("attempt", attempt).Int("of", archiveDownloadTries).
				Msg("Update download interrupted; retrying the whole request")
			time.Sleep(wait)
			wait *= 2
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return nil, 0, fmt.Errorf("rewinding the update archive: %w", err)
			}
			if err := file.Truncate(0); err != nil {
				return nil, 0, fmt.Errorf("emptying the update archive: %w", err)
			}
		}
		digest, size, retryable, err := a.downloadArchiveOnce(downloadURL, file)
		if err == nil {
			return digest, size, nil
		}
		if !retryable {
			return nil, 0, err
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("download failed after %d attempts: %w", archiveDownloadTries, lastErr)
}

// downloadArchiveOnce is one GET. retryable is true only for a body that
// ended early or broke: a refusal (status, content type, size) is the
// same on the next attempt.
func (a *autoUpdate) downloadArchiveOnce(downloadURL string, file *os.File) (digest *minisign.Reader, size int64, retryable bool, err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil) // #nosec G107 - URL is validated for HTTPS scheme by the caller
	if err != nil {
		return nil, 0, false, fmt.Errorf("failed to download update: %w", err)
	}
	req.Header.Set("User-Agent", "senhub-agent/"+cliArgs.Version)
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := a.registryClient().Do(req)
	if err != nil {
		return nil, 0, false, fmt.Errorf("failed to download update: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, 0, false, fmt.Errorf("failed to download update: HTTP %d %s from %s",
			resp.StatusCode, resp.Status, downloadURL)
	}

	// The release pipeline serves ZIPs as application/zip; some CDNs
	// (GitHub's release storage in particular) report
	// application/octet-stream. Reject html / json which would
	// indicate we landed on an error page rather than the archive.
	contentType := resp.Header.Get("Content-Type")
	if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "application/json") {
		return nil, 0, false, fmt.Errorf("invalid content type for archive download: %s (expected zip/octet-stream, got %s)",
			contentType, downloadURL)
	}

	idle := archiveDownloadIdle
	if a.downloadIdle != nil {
		idle = *a.downloadIdle
	}
	watched := newIdleReader(resp.Body, idle, cancel)
	defer watched.stop()
	digest = minisign.NewReader(io.LimitReader(watched, maxArchiveSize+1))
	size, err = io.Copy(file, digest)
	if err != nil {
		if watched.stalled.Load() {
			err = fmt.Errorf("no data received for %s: %w", idle, err)
		}
		return nil, size, true, err
	}
	if resp.ContentLength > 0 && size < resp.ContentLength {
		return nil, size, true, fmt.Errorf("body ended after %d of %d bytes", size, resp.ContentLength)
	}
	return digest, size, false, nil
}

// fetchSignature downloads the detached minisign signature published
// next to the release archive (<archive-url>.minisig).
func (a *autoUpdate) fetchSignature(signatureURL string) ([]byte, error) {
	resp, err := a.registryClient().Get(signatureURL) // #nosec G107 - derived from the HTTPS-validated archive URL
	if err != nil {
		return nil, fmt.Errorf("downloading signature: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading signature: HTTP %d %s from %s",
			resp.StatusCode, resp.Status, signatureURL)
	}

	const maxSignatureSize = 64 * 1024
	sig, err := io.ReadAll(io.LimitReader(resp.Body, maxSignatureSize))
	if err != nil {
		return nil, fmt.Errorf("reading signature body: %w", err)
	}
	return sig, nil
}

func (a *autoUpdate) PeriodicalCheckForUpdate() error {
	if Paused() {
		a.logger.Debug().Msg("Update check skipped: paused by an extension")
		return nil
	}
	// Raise the flag before trying the lock: a holder that has just let go
	// either sees it or has already released the lock this call then takes.
	a.rerunCycle.Store(true)
	if !a.cycleMu.TryLock() {
		a.logger.Debug().Msg("Update check deferred: another update cycle is running; it will run again when done")
		return nil
	}
	for {
		a.rerunCycle.Store(false)
		err := a.checkForUpdateOnce()
		if a.rerunCycle.Load() {
			continue
		}
		a.cycleMu.Unlock()
		// A check deferred between the load above and the unlock would
		// otherwise be lost: take the lock back for it unless another
		// caller already holds it and will run the check itself.
		if !a.rerunCycle.Load() || !a.cycleMu.TryLock() {
			return err
		}
	}
}

func (a *autoUpdate) updateLock() (func(), error) {
	if a.acquireUpdateLock != nil {
		return a.acquireUpdateLock()
	}
	return AcquireUpdateLock(a.rollbackEnvFor("").stateDir)
}

func (a *autoUpdate) checkForUpdateOnce() error {
	// A clean stop was already requested: the current version is still the old
	// one on disk, so a new check would redo the update during the shutdown.
	if a.stopRequested.Load() {
		return nil
	}
	// auto_update.enabled can be turned off while the agent runs: the
	// updater started with it on keeps its scheduler, so every check reads
	// the setting in force.
	d := CurrentDirective()
	a.scope = &checkScope{directive: d}
	defer func() { a.scope = nil }()
	a.noteSelfReplace()
	enabled, expectedVersion := a.settingsUnder(d)
	if !enabled {
		a.logger.Debug().Msg("Update check skipped: auto_update is disabled")
		agentstate.ClearUpdateAvailability()
		if d != nil {
			settleStatus(a.rollbackEnvFor("").stateDir)
		}
		return nil
	}

	release, err := a.updateLock()
	if err != nil {
		if errors.Is(err, ErrUpdateInProgress) {
			a.logger.Info().Msg("Update check skipped: an update started by an operator is in progress")
			return nil
		}
		a.logger.Warn().Err(err).Msg("Could not take the update lock; checking without it")
		release = func() {}
	}
	defer release()

	registryUrl := a.configSource.GetConfiguration().Agent.RegistryUrl

	var updateApplied bool
	if d != nil {
		updateApplied, err = a.updateForDirective(*d, registryUrl)
	} else {
		updateApplied, err = a.Update(
			expectedVersion,
			registryUrl,
		)
		if err != nil {
			reportFailure(a.resolved, err)
		} else if !updateApplied {
			settleStatus(a.rollbackEnvFor("").stateDir)
		}
	}
	if errors.Is(err, errSettingChanged) {
		if a.scope.undoRetry != nil {
			a.scope.undoRetry()
		}
		settleStatus(a.rollbackEnvFor("").stateDir)
		a.logger.Info().Msg("Update check stopped: the update setting it started with is no longer in force, or the agent is stopping")
		return nil
	}
	if err != nil {
		a.logger.Error().
			Err(err).
			Msg("Failed to update")

		return err
	}

	if updateApplied && !a.msiUpgradeLaunched.Load() {
		// Binary self-replace path: the new binary is already on disk. A clean
		// SCM stop, restarted by the update watcher, keeps the update from
		// reading as a crash (ent#1095); otherwise exit and let the service
		// manager's recovery restart into it. The MSI path is handled by
		// msiexec (it stops and restarts the service), so we must NOT self-exit
		// there — doing so would race the installer.
		watcherStarted := false
		if serviceSelfStoppable() && a.startFailedStartWatcher(a.resolved, true) {
			watcherStarted = true
			err := requestServiceStop()
			if err == nil {
				a.stopRequested.Store(true)
				a.logger.Info().Msg("Stopping the service to apply the update; the update watcher starts it on the new binary")
				return nil
			}
			a.logger.Warn().Err(err).Msg("Could not request a clean service stop; exiting instead")
		}
		if !watcherStarted {
			a.startFailedStartWatcher(a.resolved, false)
		}
		a.logger.Info().Msg("Exiting to apply update")
		os.Exit(0)
	}

	return nil
}

// GetRegistryUrl resolves the base every update URL is derived from.
//
// Normalisation happens HERE, not only where the configuration is read,
// because this is the one funnel every caller goes through: the periodic
// checker, `update <version>`, `update --list`, and the boot version
// check. Doing it at the config-read site alone left the explicit
// registryUrl argument — the CLI paths — unprotected (#840).
func (a *autoUpdate) GetRegistryUrl(registryUrl string) string {
	if registryUrl == "" {
		return DEFAULT_REGISTRY_URL
	}
	if fixed, changed := configuration.NormalizeRegistryURL(registryUrl); changed {
		if configuration.RegistryURLHadPath(registryUrl, fixed) && configuration.ShouldWarnRegistryURL(registryUrl) && a.logger != nil {
			a.logger.Warn().
				Str("configured", registryUrl).
				Str("using", fixed).
				Msg("registry URL carries a path the agent appends itself; using the corrected base")
		}
		return fixed
	}
	return registryUrl
}

// GetUpdateCheckInterval is the period of the update check: one hour. The
// check also runs at start and on every configuration change.
func (a *autoUpdate) GetUpdateCheckInterval() time.Duration {
	return DEFAULT_UPDATE_CHECK_INTERVAL
}

func (a *autoUpdate) getExpectedVersionFromConfig() string {
	expectedVersion := a.configSource.GetConfiguration().Agent.Version
	registryUrl := a.configSource.GetConfiguration().Agent.RegistryUrl

	return a.getExpectedVersion(expectedVersion, registryUrl)
}

// resolveVersion resolves the version the agent should move to. Unlike
// getExpectedVersion it reports failures as errors, so the operator CLI can
// fail loudly instead of silently staying on the current version.
func (a *autoUpdate) resolveVersion(expectedVersionStr string, registryUrl string) (string, error) {
	currentVersionStr := cliArgs.Version
	registryUrl = a.GetRegistryUrl(registryUrl)

	if expectedVersionStr == "" {
		return currentVersionStr, nil
	}

	// Handle "latest" alias: fetch the highest version from the registry.
	// When include_beta is set, the beta channel is considered too, so a
	// newer beta (e.g. 0.4.2-beta) wins over the latest stable; otherwise
	// only stable releases are resolved (#591).
	if expectedVersionStr == "latest" {
		// The CLI passes the channel through AutoUpdateConfig.IncludeBeta
		// (internal/agent/update.go); the daemon reads it from its
		// configuration via the configSource override below.
		includeBeta := a.includeBeta
		if a.configSource != nil {
			includeBeta = a.configSource.GetConfiguration().Agent.IncludeBeta
		}
		a.logger.Info().
			Bool("include_beta", includeBeta).
			Msg("Version alias 'latest' requested, fetching from registry")

		if includeBeta {
			versions, err := FetchAllVersions(a.registryClient(), registryUrl, true, a.logger)
			if err != nil {
				if errors.Is(err, errSettingChanged) {
					return "", err
				}
				a.logger.Warn().Err(err).Msg("Failed to fetch latest version from registry, skipping update")
				return "", fmt.Errorf("cannot reach the update registry %s: %w", registryUrl, err)
			}
			latest := GetLatestVersion(versions)
			if latest == nil {
				a.logger.Warn().Msg("No versions found in registry")
				return "", fmt.Errorf("no release found in the update registry %s", registryUrl)
			}
			a.logger.Info().
				Str("latest_version", latest.Version).
				Bool("include_beta", true).
				Msg("Resolved 'latest' to version")
			return latest.Version, nil
		}

		bestMatch, err := FetchBestMatchingVersion(
			a.registryClient(),
			registryUrl,
			version.MustConstraints(version.NewConstraint(">= 0")),
		)
		if err != nil {
			if errors.Is(err, errSettingChanged) {
				return "", err
			}
			a.logger.Warn().Err(err).Msg("Failed to fetch latest version from registry, skipping update")
			return "", fmt.Errorf("cannot reach the update registry %s: %w", registryUrl, err)
		}
		if bestMatch == nil {
			a.logger.Warn().Msg("No versions found in registry")
			return "", fmt.Errorf("no release found in the update registry %s", registryUrl)
		}
		a.logger.Info().
			Str("latest_version", bestMatch.Version).
			Bool("include_beta", false).
			Msg("Resolved 'latest' to version")
		return bestMatch.Version, nil
	}

	// The request must parse as a version, a beta, or a constraint before any
	// registry metadata is fetched: an unreadable request never reaches the
	// network.
	_, versionErr := version.NewVersion(expectedVersionStr)
	isBeta := IsBetaVersion(expectedVersionStr)
	_, constraintErr := version.NewConstraint(expectedVersionStr)
	if versionErr != nil && !isBeta && constraintErr != nil {
		return "", fmt.Errorf("not a valid version: %s", expectedVersionStr)
	}

	// In case expected version is an exact match, try to get its metadata
	expectedVersionMetadata, err := fetchVersionMetadata(
		a.registryClient(),
		registryUrl,
		expectedVersionStr,
	)
	if err != nil {
		a.logger.Debug().Err(err).
			Str("expected_version", expectedVersionStr).
			Msg("Failed to fetch version metadata, trying as constraint")
	}

	// Given there is a matching version metadata, use the version from the metadata
	if expectedVersionMetadata != nil {
		a.logger.Debug().
			Str("resolved_version", expectedVersionMetadata.Version).
			Msg("Exact version match found in registry")
		return expectedVersionMetadata.Version, nil
	}

	// Special handling for beta versions which don't parse as constraints
	if isBeta {
		a.logger.Info().
			Str("expected_version", expectedVersionStr).
			Msg("Detected beta version as target")
		if a.operatorDriven {
			return "", fmt.Errorf("cannot fetch version %s from the update registry %s: %w", expectedVersionStr, registryUrl, err)
		}
		return expectedVersionStr, nil
	}

	constraint, err := version.NewConstraint(expectedVersionStr)
	if err != nil {
		a.logger.Error().
			Str("expected_version", expectedVersionStr).
			Err(err).
			Msg("Failed to parse version constraint")

		return "", fmt.Errorf("not a valid version: %s", expectedVersionStr)
	}

	currentVersion, err := version.NewVersion(currentVersionStr)
	if err != nil {
		a.logger.Error().
			Str("current_version", currentVersionStr).
			Err(err).
			Msg("Failed to parse current version")
		return "", fmt.Errorf("cannot parse the running version %s: %w", currentVersionStr, err)
	}

	if constraint.Check(currentVersion) {
		return currentVersionStr, nil
	}

	a.logger.Info().
		Str("current_version", currentVersionStr).
		Str("expected_version", expectedVersionStr).
		Msg("Update required")

	metadata, err := FetchBestMatchingVersion(
		a.registryClient(),
		registryUrl,
		constraint,
	)
	if err != nil {
		if errors.Is(err, errSettingChanged) {
			return "", err
		}
		a.logger.Error().
			Err(err).
			Msg("Failed to fetch best matching version")
		return "", fmt.Errorf("cannot reach the update registry %s: %w", registryUrl, err)
	}

	if metadata == nil {
		return "", fmt.Errorf("version %s not found in the update registry %s", expectedVersionStr, registryUrl)
	}
	return metadata.Version, nil
}

// getExpectedVersion resolves the version the agent should move to for the
// daemon's periodic check. The daemon keeps running its version when nothing
// resolves; the operator CLI gets the error instead (see Update).
func (a *autoUpdate) getExpectedVersion(expectedVersionStr string, registryUrl string) string {
	resolved, err := a.resolveVersion(expectedVersionStr, registryUrl)
	if err != nil {
		if !errors.Is(err, errSettingChanged) {
			a.logger.Warn().Err(err).Str("expected_version", expectedVersionStr).Msg("Update skipped: the expected version could not be resolved")
		}
		return cliArgs.Version
	}
	return resolved
}

// getBinaryNameForOptions returns the asset filename to download for
// the given OS/arch. 0.2.0+ ships ZIP archives named
// `senhub-agent-<os>-<arch>.zip` or `senhub-agent-oss-<os>-<arch>.zip`
// for the open source edition; the binary inside the archive is
// always `senhub-agent` (or `senhub-agent.exe` on Windows). Pre-0.2.0
// shipped raw binaries with an `_os_arch` suffix; the auto-updater
// will not be able to upgrade from a pre-0.2.0 install to a 0.2.0
// release using the registry directly — operators must replace the
// binary manually for that one transition.
func (a *autoUpdate) getBinaryNameForOptions(goos, goarch string) string {
	return fmt.Sprintf("%s-%s-%s.zip", a.archiveBase, goos, goarch)
}

func (a *autoUpdate) GetBinaryUrl(
	registryUrl string,
	version string,
) (string, error) {
	if a.archiveBase == "" {
		return "", errEditionUnknown
	}
	arch := runtime.GOARCH
	os := runtime.GOOS
	registryUrl = a.GetRegistryUrl(registryUrl)

	filename := a.getBinaryNameForOptions(os, arch)
	formattedVersion := FormatVersionForUrl(version)

	// Always use the same download path pattern, regardless of beta or not
	downloadPath := fmt.Sprintf(VERSION_BINARY_PATH, formattedVersion, filename)

	return url.JoinPath(registryUrl, downloadPath)
}

// CheckForNewVersion checks if a newer version is available without installing.
// Returns the latest available version metadata if newer than current, nil otherwise.
func (a *autoUpdate) CheckForNewVersion(includeBeta bool) (*VersionMetadata, error) {
	registryUrl := a.GetRegistryUrl("")
	versions, err := FetchAllVersions(a.httpClient, registryUrl, includeBeta, a.logger)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch versions: %w", err)
	}

	latest := GetLatestVersion(versions)
	if latest == nil {
		return nil, nil
	}

	currentVer, err := version.NewVersion(cliArgs.Version)
	if err != nil {
		return nil, fmt.Errorf("failed to parse current version %s: %w", cliArgs.Version, err)
	}

	latestVer, err := version.NewVersion(latest.Version)
	if err != nil {
		return nil, fmt.Errorf("failed to parse latest version %s: %w", latest.Version, err)
	}

	if latestVer.GreaterThan(currentVer) {
		return latest, nil
	}

	return nil, nil
}

// ListAvailableVersions returns all versions available for update
func (a *autoUpdate) ListAvailableVersions(includeBeta bool) ([]VersionMetadata, error) {
	registryUrl := a.GetRegistryUrl("")
	return FetchAllVersions(a.httpClient, registryUrl, includeBeta, a.logger)
}

// idleReader abandons a body that stays silent: when no read returns a byte
// for the idle duration, onStall cancels the request, which turns the blocked
// Read into an error the retry loop treats like a cut stream.
type idleReader struct {
	r       io.Reader
	idle    time.Duration
	timer   *time.Timer
	stalled atomic.Bool
}

func newIdleReader(r io.Reader, idle time.Duration, onStall func()) *idleReader {
	ir := &idleReader{r: r, idle: idle}
	ir.timer = time.AfterFunc(idle, func() {
		ir.stalled.Store(true)
		onStall()
	})
	return ir
}

func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.timer.Reset(ir.idle)
	}
	return n, err
}

func (ir *idleReader) stop() { ir.timer.Stop() }
