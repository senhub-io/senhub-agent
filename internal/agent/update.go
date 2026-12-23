package agent

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"

	goversion "github.com/hashicorp/go-version"
	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/auto_update"
	"senhub-agent.go/internal/agent/services/instanceid"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/cliexit"
)

// UpdateOption customises the update command.
type UpdateOption func(*updateOptions)

type updateOptions struct {
	afterInstall func(newBinary string, requested bool) (string, error)
	refreshUnit  func(newBinary string) (string, error)
	restoreUnit  func() error
	restart      func(startIfStopped bool) (string, error)
}

// AfterInstall registers a hook run once the new binary is on disk and
// before the operator-facing summary is printed. It receives the path the
// new binary was written to and returns an extra path it reconciled, or
// "" when it had nothing to do. requested reports that the operator named
// the version on the command line rather than asking for "latest".
//
// The caller in app uses it to propagate the new binary to the
// systemd-managed service copy: only that package knows about units, and
// it cannot be called from here (app imports this package, not the
// reverse). A failing hook fails the command — an update that left the
// service on the old binary did not do what the operator asked (#723).
func AfterInstall(hook func(newBinary string, requested bool) (string, error)) UpdateOption {
	return func(o *updateOptions) { o.afterInstall = hook }
}

// RefreshUnit registers the hook that brings the installed systemd unit up
// to date with the new binary before the service restarts. An agent
// upgraded with the binary alone otherwise kept the unit it was installed
// with, and an older unit can forbid what the new binary does. It returns a
// line to print when it changed the unit, "" when there was nothing to do.
// Its failure is a warning, never a stop: the binary is installed and the
// service restarts on the unit it has.
func RefreshUnit(hook func(newBinary string) (string, error)) UpdateOption {
	return func(o *updateOptions) { o.refreshUnit = hook }
}

// RestartService registers the hook that restarts the installed service
// once the new binary is in place and says what now runs. Without it, a
// service kept executing the old, deleted binary after a successful
// update while every check read the new file on disk (#975). It returns
// "" when there is no running service to restart; an error means the
// service did not come back on the new binary, and fails the command.
//
// startIfStopped asks the hook to start a service that is not running: the
// restore after a failed start needs it, the service having crashed.
func RestartService(hook func(startIfStopped bool) (string, error)) UpdateOption {
	return func(o *updateOptions) { o.restart = hook }
}

// UpdateAgent handles the "update" CLI command.
// With --list: lists available versions.
// With a version argument: installs that version.
// Without arguments: checks for newer version and prompts.
func UpdateAgent(args *cliArgs.ParsedArgs, opts ...UpdateOption) {
	log := logger.NewLogger(args)

	options := updateOptions{}
	for _, opt := range opts {
		opt(&options)
	}

	// Read include_beta from config file
	includeBeta := readIncludeBetaFromConfig(args.ConfigPath)

	updater := auto_update.NewAutoUpdate(auto_update.AutoUpdateConfig{
		Logger: log,
		DryRun: args.DryRun,
		// This is the operator running `sudo senhub-agent update`, the only
		// path allowed to install the binary on Linux (#794).
		OperatorDriven: true,
		IncludeBeta:    includeBeta,
		Edition:        buildEdition(),
	})

	if args.WantedVersion != "list" {
		if exe, err := os.Executable(); err == nil {
			switch auto_update.PackageOwner(exe) {
			case "deb":
				fmt.Fprintln(os.Stderr, "This agent was installed from the .deb package: update it with apt (sudo apt update && sudo apt upgrade), using the beta repository for a beta. Replacing the binary here would leave dpkg recording a version that no longer runs.")
				os.Exit(cliexit.Failure)
			case "rpm":
				fmt.Fprintln(os.Stderr, "This agent was installed from the .rpm package: update it with dnf (sudo dnf upgrade), using the beta repository for a beta. Replacing the binary here would leave rpm recording a version that no longer runs.")
				os.Exit(cliexit.Failure)
			}
		}
	}

	// Also include beta if explicitly requesting a beta version
	if args.WantedVersion != "" && auto_update.IsBetaVersion(args.WantedVersion) {
		includeBeta = true
	}

	// --list: show available versions
	if args.WantedVersion == "list" {
		listVersions(updater, includeBeta, log)
		return
	}

	// Explicit version requested
	if args.WantedVersion != "" {
		installVersion(updater, args, log, options)
		return
	}

	// Default: check for new version
	checkAndPrompt(updater, includeBeta, log)
}

func listVersions(updater auto_update.AutoUpdate, includeBeta bool, log *logger.Logger) {
	fmt.Println()
	fmt.Println("Fetching available versions...")
	fmt.Println()

	// Fetch stable
	stable, err := updater.ListAvailableVersions(false)
	if err != nil {
		log.Error().Err(err).Msg("Failed to fetch versions")
		os.Exit(cliexit.Failure)
	}
	stable = auto_update.DedupeVersions(stable)

	// Fetch beta only if enabled
	var beta []auto_update.VersionMetadata
	if includeBeta {
		beta, err = updater.ListAvailableVersions(true)
		if err != nil {
			log.Debug().Err(err).Msg("Failed to fetch beta versions")
		}
		beta = auto_update.DedupeVersions(beta)
	}

	// Sort stable versions
	sortVersions(stable)

	fmt.Printf("  Current version: %s\n\n", cliArgs.Version)

	fmt.Println("  Stable releases:")
	for _, v := range stable {
		marker := "  "
		if v.Version == cliArgs.Version {
			marker = "* "
		}
		fmt.Printf("    %s%s\n", marker, v.Version)
	}

	// Extract beta-only versions
	stableSet := make(map[string]bool)
	for _, v := range stable {
		stableSet[v.Version] = true
	}
	var betaOnly []auto_update.VersionMetadata
	for _, v := range beta {
		if !stableSet[v.Version] {
			betaOnly = append(betaOnly, v)
		}
	}

	if len(betaOnly) > 0 {
		sortVersions(betaOnly)
		fmt.Println()
		fmt.Println("  Beta releases:")
		for _, v := range betaOnly {
			marker := "  "
			if v.Version == cliArgs.Version {
				marker = "* "
			}
			fmt.Printf("    %s%s\n", marker, v.Version)
		}
	}

	fmt.Println()
	fmt.Println("  To install: senhub-agent update <version>")
	fmt.Println()
}

func installVersion(updater auto_update.AutoUpdate, args *cliArgs.ParsedArgs, log *logger.Logger, options updateOptions) {
	fmt.Printf("Updating from %s to %s...\n", cliArgs.Version, args.WantedVersion)

	// Resolve our own path BEFORE the update. selfupdate replaces the
	// binary by renaming the running file out of the way and writing the
	// new one at this path, so afterwards os.Executable() (via
	// /proc/self/exe) resolves to the renamed — and usually already
	// deleted — old inode, not to the new release.
	self, exeErr := os.Executable()
	if exeErr != nil {
		log.Error().Err(exeErr).Msg("Cannot resolve the running executable")
		os.Exit(cliexit.Failure)
	}

	// The service updates itself on Windows; holding the shared lock keeps
	// its cycle from swapping the binary under this install. It is released
	// when this process exits, os.Exit included.
	if !args.DryRun {
		release, lockErr := takeInstallLock(func() (func(), error) {
			return auto_update.AcquireUpdateLock(instanceid.OwnStateDir())
		}, log)
		if lockErr != nil {
			log.Error().Err(lockErr).Msg("Update not started")
			os.Exit(cliexit.Failure)
		}
		defer release()
	}

	updated, err := updater.Update(args.WantedVersion, args.UpdateRegistryUrl)
	if err != nil {
		log.Error().Err(err).Msg("Update failed")
		os.Exit(cliexit.Failure)
	}

	// The hook runs even when the binary was already at the wanted version:
	// that is exactly the state a host lands in once the service copy has
	// self-updated past the CLI one, and re-running `update` is how an
	// operator repairs it. A dry run writes nothing, so it must not
	// propagate the still-current binary either.
	reconciled := ""
	if options.afterInstall != nil && !args.DryRun {
		reconciled, err = options.afterInstall(self, auto_update.IsExactVersion(args.WantedVersion))
		if err != nil {
			log.Error().Err(err).Msg("Updating the systemd-managed service binary failed")
			os.Exit(cliexit.Failure)
		}
	}

	unitLine, unitFailed := "", false
	if (updated || reconciled != "") && !args.DryRun && !args.NoRefreshUnit && options.refreshUnit != nil {
		unitLine, unitFailed = refreshUnitStep(options.refreshUnit, self, log)
	}

	restarted := ""
	if (updated || reconciled != "") && !args.DryRun && !args.NoRestart && options.restart != nil {
		// A reconciled service copy that does not start is restored the same
		// way: the CLI binary it was copied from has its .previous.
		restarted, err = restartOrRestore(updater, args, log, options, self, updated || reconciled != "")
		if err != nil {
			log.Error().Err(err).Msg("The new binary is installed but the service does not run it")
			os.Exit(cliexit.Failure)
		}
	}
	restartLine := "Restart the agent to use the new version (MSI-managed installs restart automatically)."
	if restarted != "" {
		restartLine = restarted
	}

	wanted := args.WantedVersion
	if r, ok := updater.(interface{ ResolvedVersion() string }); ok && r.ResolvedVersion() != "" {
		wanted = r.ResolvedVersion()
	}
	writeUpdateSummary(os.Stdout, updateSummary{
		dryRun:      args.DryRun,
		updated:     updated,
		self:        self,
		reconciled:  reconciled,
		restartLine: restartLine,
		unitLine:    unitLine,
		current:     cliArgs.Version,
		wanted:      wanted,
	})
	if unitFailed {
		os.Exit(cliexit.Warning)
	}
}

// RestoreUnit puts back the unit RefreshUnit replaced. It is called when the
// new version did not start, after the previous binary is back and before the
// restart. It does nothing when the unit did not change.
func RestoreUnit(hook func() error) UpdateOption {
	return func(o *updateOptions) { o.restoreUnit = hook }
}

// restartOrRestore restarts the service after an install. When the restart
// fails and a new binary was actually put in place, the previous version is
// restored and restarted instead: the CLI must never leave the host stopped.
func restartOrRestore(updater auto_update.AutoUpdate, args *cliArgs.ParsedArgs, log *logger.Logger, options updateOptions, self string, updated bool) (string, error) {
	restarted, err := options.restart(false)
	if err == nil {
		return restarted, nil
	}
	if !updated {
		return "", err
	}

	wanted := args.WantedVersion
	if r, ok := updater.(interface{ ResolvedVersion() string }); ok && r.ResolvedVersion() != "" {
		wanted = r.ResolvedVersion()
	}

	log.Error().Err(err).Msg("The new version did not start; restoring the previous one")
	restoreLog := logger.NewModuleLogger(log, "service.auto_update")
	restoreBinary := func() error {
		return auto_update.RestoreAfterFailedStart(instanceid.OwnStateDir(), self, wanted, cliArgs.Version, restoreLog)
	}
	if !restorePrevious(options, self, restoreBinary, log) {
		os.Exit(cliexit.Failure)
	}
	log.Error().Str("failed_version", wanted).Str("restored_version", cliArgs.Version).
		Msg("The update failed to start; the previous version is restored and running")
	os.Exit(cliexit.Failure)
	return "", nil
}

// restorePrevious brings back the previous binary, then its unit, then the
// service copy, and starts it; it reports whether the previous version runs.
// A unit that cannot be restored does not stop it: the previous binary may
// still start under the current one.
func restorePrevious(options updateOptions, self string, restoreBinary func() error, log *logger.Logger) bool {
	if err := restoreBinary(); err != nil {
		hint := "restore " + self + ".previous to " + self + " manually, then restart the service"
		if runtime.GOOS == "windows" {
			hint = "reinstall the previous version with: senhub-agent update " + cliArgs.Version
		}
		log.Error().Err(err).Str("hint", hint).Msg("Could not restore the previous binary; the service stays stopped")
		return false
	}
	if options.restoreUnit != nil {
		if err := options.restoreUnit(); err != nil {
			log.Error().Err(err).Msg("Could not restore the previous systemd unit; the previous version starts on the current one")
		}
	}
	if options.afterInstall != nil {
		if _, err := options.afterInstall(self, true); err != nil {
			log.Error().Err(err).Msg("Could not restore the service copy of the previous binary")
			return false
		}
	}
	line, err := options.restart(true)
	if err != nil {
		log.Error().Err(err).Msg("The previous version did not start either")
		return false
	}
	if line != "" {
		log.Info().Msg(line)
	}
	return true
}

type updateSummary struct {
	dryRun      bool
	updated     bool
	self        string
	reconciled  string
	restartLine string
	unitLine    string
	current     string
	wanted      string
}

func writeUpdateSummary(w io.Writer, s updateSummary) {
	if s.dryRun {
		if s.updated {
			fmt.Fprintf(w, "Dry run: would install %s over %s; no change made.\n", s.wanted, s.current)
		} else {
			fmt.Fprintf(w, "Dry run: nothing to install over %s; no change made.\n", s.current)
		}
		return
	}
	switch {
	case s.updated && s.reconciled != "":
		fmt.Fprintln(w, "Update installed:")
		fmt.Fprintf(w, "  %s (CLI)\n", s.self)
		fmt.Fprintf(w, "  %s (systemd service)\n", s.reconciled)
		fmt.Fprintln(w, s.restartLine)
	case s.updated:
		fmt.Fprintf(w, "Update installed: %s\n", s.self)
		fmt.Fprintln(w, s.restartLine)
	case s.reconciled != "":
		fmt.Fprintf(w, "Already up to date; the systemd service binary was stale and has been refreshed:\n  %s\n", s.reconciled)
		fmt.Fprintln(w, s.restartLine)
	default:
		fmt.Fprintln(w, "Already up to date.")
	}
	if s.unitLine != "" {
		fmt.Fprintln(w, s.unitLine)
	}
}

// refreshUnitStep runs the unit refresh and returns the line to print and
// whether it failed. A failure is logged and reported, and the update goes
// on: leaving the service stopped would be worse than an older unit.
func refreshUnitStep(hook func(newBinary string) (string, error), newBinary string, log *logger.Logger) (string, bool) {
	line, err := hook(newBinary)
	if err != nil {
		log.Warn().Err(err).Msg("The systemd unit could not be refreshed; the service keeps its current unit. Run 'refresh-unit' to retry")
		return "The systemd unit was not refreshed: " + err.Error(), true
	}
	return line, false
}

func checkAndPrompt(updater auto_update.AutoUpdate, includeBeta bool, log *logger.Logger) {
	newer, err := updater.CheckForNewVersion(includeBeta)
	if err != nil {
		log.Error().Err(err).Msg("Version check failed")
		os.Exit(cliexit.Failure)
	}

	if newer == nil {
		fmt.Printf("Agent %s is up to date.\n", cliArgs.Version)
		return
	}

	fmt.Printf("Current version:   %s\n", cliArgs.Version)
	fmt.Printf("Available version: %s\n", newer.Version)
	fmt.Println()
	fmt.Printf("Run 'senhub-agent update %s' to install.\n", newer.Version)
}

// readIncludeBetaFromConfig reads include_beta from the YAML config file
func readIncludeBetaFromConfig(configPath string) bool {
	// The same resolution the agent uses: with no --config-path that is the
	// OS-canonical agent.yaml, where the daemon read include_beta from.
	resolved, err := cliArgs.GetAbsoluteConfigPath(configPath)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(resolved) // #nosec G304 - CLI tool reads user config
	if err != nil {
		return false
	}
	var raw struct {
		AutoUpdate struct {
			IncludeBeta bool `yaml:"include_beta"`
		} `yaml:"auto_update"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return false
	}
	return raw.AutoUpdate.IncludeBeta
}

func sortVersions(versions []auto_update.VersionMetadata) {
	sort.Slice(versions, func(i, j int) bool {
		vi, err1 := goversion.NewVersion(versions[i].Version)
		vj, err2 := goversion.NewVersion(versions[j].Version)
		if err1 != nil || err2 != nil {
			return versions[i].Version < versions[j].Version
		}
		return vi.LessThan(vj)
	})
}
