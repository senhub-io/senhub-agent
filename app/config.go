// Configuration management - config generation and validation
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/filetail"
	"senhub-agent.go/internal/agent/probes/logparse"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store"
	httpstrategy "senhub-agent.go/internal/agent/services/data_store/strategies/http"
	"senhub-agent.go/internal/agent/services/data_store/strategies/otlp"
	"senhub-agent.go/internal/agent/services/entitydetect"
	"senhub-agent.go/internal/agent/services/governance"
	"senhub-agent.go/internal/agent/services/license"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
)

// generateConfiguration runs at install time. In addition to
// triggering the LocalConfiguration loader (which creates the
// config-file parent directory and writes a default config), it
// eagerly creates the multi-file layout directories (probes.d,
// strategies.d) and the log directory so the first `agent run` finds
// a fully-formed install layout.
func generateConfiguration(args *cliArgs.ParsedArgs) error {
	appLogger := agentLogger.NewLogger(args)

	// Resolve absolute config path so we know where to create the
	// sibling probes.d / strategies.d directories.
	absConfigPath, err := cliArgs.GetAbsoluteConfigPath(args.ConfigPath)
	if err == nil {
		configDir := filepath.Dir(absConfigPath)
		for _, sub := range []string{"probes.d", "strategies.d"} {
			d := filepath.Join(configDir, sub)
			if mkErr := os.MkdirAll(d, 0750); mkErr != nil {
				appLogger.Warn().Err(mkErr).Str("dir", d).Msg("Failed to pre-create install directory")
			}
		}
	}

	// Eager-create the log directory so it doesn't have to wait for
	// the first log write. Soft-fail (warn only) because the directory
	// is also lazy-created by the logger on first write.
	logDir := agentLogger.LogBaseDir()
	if mkErr := os.MkdirAll(logDir, 0750); mkErr != nil {
		appLogger.Warn().Err(mkErr).Str("dir", logDir).Msg("Failed to pre-create log directory at install time")
	}

	localConfig := configuration.NewLocalConfiguration(args, appLogger)

	// Install is a one-shot: the loader is started only to create and
	// seal the configuration, then stopped so its watcher goroutine does
	// not outlive the command.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := localConfig.Start(ctx); err != nil {
		return fmt.Errorf("failed to create configuration: %w", err)
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), lifecycle.DefaultStopBudget)
	defer stopCancel()
	if err := localConfig.Shutdown(stopCtx); err != nil {
		appLogger.Warn().Err(err).Msg("Configuration loader did not stop cleanly after install")
	}

	return nil
}

// cleanupTargets decides what an uninstall removes for the configuration
// itself, split out so the decision is testable without deleting
// anything.
//
// installed says whether the config lives in the directory this platform
// installs into. When it does, the whole directory goes: it holds
// probes.d/, strategies.d/ and the sealed secret store, and leaving
// those behind is what #841 was about. When it does not — an explicit
// --config-path pointing somewhere the agent does not own — only the
// config file goes, because the neighbours are not ours to delete.
func cleanupTargets(configPath string, installed bool) (files []string, dirs []string) {
	if installed {
		dir := filepath.Dir(configPath)
		if dir != "" && dir != "." && dir != string(filepath.Separator) {
			if _, err := os.Stat(dir); err == nil {
				return nil, []string{dir}
			}
		}
		return nil, nil
	}
	if _, err := os.Stat(configPath); err == nil {
		return []string{configPath}, nil
	}
	return nil, nil
}

// cleanupFiles removes configuration files, logs, and certificates during uninstall
func cleanupFiles(args *cliArgs.ParsedArgs) {
	var filesToRemove []string
	var dirsToRemove []string

	// Configuration file - use absolute path to ensure correct file is found
	configPath, err := cliArgs.GetAbsoluteConfigPath(args.ConfigPath)
	if err != nil {
		// Fallback to provided path if absolute path resolution fails
		configPath = args.ConfigPath
		if configPath == "" {
			configPath = "./agent-config.yaml"
		}
	}
	// The whole installed configuration directory goes, not just
	// agent.yaml. It also holds probes.d/, strategies.d/ and the sealed
	// secret store, and removing only the top file left an operator who
	// answered "yes" with their probes, their outputs AND their sealed
	// credentials still on disk under a "Cleanup completed" line (#841).
	//
	// Guarded on the INSTALLED directory: a config passed with an
	// explicit --config-path may live next to files the agent does not
	// own, and removing its parent would take them too. In that case the
	// old, narrow behaviour applies — the config file only.
	cfgFiles, cfgDirs := cleanupTargets(configPath, withinInstalledConfigDir(configPath))
	filesToRemove = append(filesToRemove, cfgFiles...)
	dirsToRemove = append(dirsToRemove, cfgDirs...)

	// Certificate directory (use absolute path)
	currentDir, err := os.Getwd()
	if err == nil {
		certsDir := filepath.Join(currentDir, "certs")
		if _, err := os.Stat(certsDir); err == nil {
			dirsToRemove = append(dirsToRemove, certsDir)
		}
	}

	// Log files and directory. Paths must match exactly what
	// logger.LogBaseDir() returns; in 0.2.0+ Linux moved from
	// /var/log/senhub to /var/log/senhub-agent, and the Windows
	// casing was lowercased (logs, not Logs).
	logPaths := []string{
		"/Library/Logs/SenHub",          // macOS
		"/var/log/senhub-agent",         // Linux (0.2.0+)
		"/var/log/senhub",               // Linux (pre-0.2.0) — cleanup leftover
		"C:\\ProgramData\\SenHub\\logs", // Windows (0.2.0+ casing)
		"C:\\ProgramData\\SenHub\\Logs", // Windows (pre-0.2.0 casing) — cleanup leftover
		"./logs",                        // Local logs if any
	}

	for _, logPath := range logPaths {
		if _, err := os.Stat(logPath); err == nil {
			dirsToRemove = append(dirsToRemove, logPath)
		}
	}

	// The pre-0.5.4 second copy of the binary (#794). Uninstalling must not
	// leave behind an executable owned by a service user that is about to be
	// orphaned: nothing runs it any more, but it is still a writable binary
	// sitting in a state directory, which is exactly the shape this release
	// removed.
	if _, err := os.Stat(legacyManagedBinaryDir); err == nil {
		dirsToRemove = append(dirsToRemove, legacyManagedBinaryDir)
	}

	// Remove files
	for _, file := range filesToRemove {
		if err := os.Remove(file); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not remove %s: %v\n", file, err)
		} else {
			fmt.Printf("Removed: %s\n", file)
		}
	}

	// Remove directories. What they hold is counted before they go:
	// RemoveAll deletes the whole tree, and reporting only the top-level
	// file list made "removed 0 files" the summary of an uninstall that
	// had just deleted a sealed secret store and a licence token. On a
	// destructive command the summary is the one line the operator reads
	// to confirm what happened.
	filesInDirs := 0
	for _, dir := range dirsToRemove {
		n := countFilesUnder(dir)
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not remove directory %s: %v\n", dir, err)
			continue
		}
		fmt.Printf("Removed directory: %s (%d files)\n", dir, n)
		filesInDirs += n
	}

	if len(filesToRemove) == 0 && len(dirsToRemove) == 0 {
		fmt.Println("No additional files to clean up")
	} else {
		fmt.Printf("\nCleanup completed - removed %d files and %d directories\n",
			len(filesToRemove)+filesInDirs, len(dirsToRemove))
	}
}

// countFilesUnder counts the regular files a directory holds, so an
// uninstall can say how much it removed rather than how many paths it
// was handed. A directory already taken by an earlier RemoveAll counts
// zero, which is correct: its contents were counted with its parent.
func countFilesUnder(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d != nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// showDebugModules displays all available debug modules

func validateConfigPath(configPath string) error {
	// Convert to absolute path for consistent validation
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("failed to resolve absolute path: %w", err)
	}

	// Only allow .yaml and .yml extensions
	ext := strings.ToLower(filepath.Ext(absPath))
	if ext != ".yaml" && ext != ".yml" {
		return fmt.Errorf("config file must have .yaml or .yml extension, got: %s", ext)
	}

	// Ensure the path doesn't contain directory traversal attempts
	cleanPath := filepath.Clean(absPath)
	if cleanPath != absPath {
		return fmt.Errorf("path contains directory traversal attempts")
	}

	// Accept the installed configuration, wherever the platform puts it,
	// plus anything under the working directory (a local bench, a config
	// staged next to the binary).
	//
	// Restricting this to the working directory alone made `status`
	// unusable on every normal install: the config lives in
	// /etc/senhub-agent or C:\ProgramData\SenHub, never under the
	// directory an operator happens to run the command from. The key
	// could not be read, so the command never reached the daemon and
	// silently printed its degraded local view instead.
	if withinInstalledConfigDir(absPath) {
		return nil
	}

	workingDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("failed to get working directory: %w", err)
	}
	relPath, err := filepath.Rel(workingDir, absPath)
	if err != nil || strings.HasPrefix(relPath, "..") {
		return fmt.Errorf("config file must be the installed configuration or live under the current directory")
	}

	return nil
}

// withinInstalledConfigDir reports whether path sits in the directory
// this platform installs the agent configuration into.
func withinInstalledConfigDir(path string) bool {
	installed, err := cliArgs.GetAbsoluteConfigPath("")
	if err != nil {
		return false
	}
	dir := filepath.Dir(installed)
	rel, err := filepath.Rel(dir, path)
	return err == nil && !strings.HasPrefix(rel, "..")
}

// extractAgentKeyFromConfig attempts to extract agent key from local config file
func extractAgentKeyFromConfig(configPath string) (string, error) {
	// Validate the config path for security
	if err := validateConfigPath(configPath); err != nil {
		return "", fmt.Errorf("invalid config path: %w", err)
	}

	// Resolve through the real loader first: since 0.5.x an install seals
	// the key, so the file holds "${secret:agent.key}" and a text search
	// hands that literal to the API. Auth then fails and `status` silently
	// falls back to its degraded local view — on every modern host.
	if cfg, err := configuration.LoadForShow(configPath, configuration.ShowResolved, nil); err == nil {
		if key := strings.TrimSpace(cfg.Agent.Key); key != "" && !strings.Contains(key, "${") {
			return key, nil
		}
	}

	// Fallback: a plain key in a file the loader could not read (a partial
	// or hand-written config still deserves a working status).
	// #nosec G304 - path is validated by validateConfigPath function
	content, err := os.ReadFile(configPath)
	if err != nil {
		return "", err
	}

	lines := strings.Split(string(content), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "key:") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				key := strings.TrimSpace(strings.Trim(parts[1], "\""))
				// An unresolved reference is not a key: handing it to the
				// API fails authentication and sends the caller down the
				// degraded path with no clue why.
				if key != "" && !strings.Contains(key, "${") {
					return key, nil
				}
			}
		}
	}

	return "", fmt.Errorf("agent key not found in config file")
}

// checkConfig validates a configuration file and reports issues.
//
// In 0.2.x+ the agent supports two layouts (monolithic agent-config.yaml
// or multi-file agent.yaml + probes.d/ + strategies.d/) — they are
// auto-detected by configuration.LoadFromDisk. checkConfig now uses
// LoadFromDisk so the result of `agent config check` matches what the
// running agent actually sees: probes declared in probes.d/ fragments
// no longer fall through as "no probes configured" warnings.
//
// Errors that prevent loading (file missing, malformed YAML, broken
// substitution) are returned as outcome.loadErr after a context dump for
// YAML parse errors. Validation errors are collected and reported; the
// caller turns the outcome into the exit code.
func checkConfig(configPath string) checkOutcome {
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		absPath = configPath
	}

	fmt.Printf("Checking configuration: %s\n\n", absPath)

	// The service reads ${env:} values from its unit, which the shell
	// running this check does not have: a bearer token set there made
	// every check end on an error for a working file (#892). Check with
	// the service's environment when it runs this configuration; a
	// variable already exported in the shell wins.
	unitEnv, unitEnvErr := serviceEnvironment(absPath)
	if unitEnvErr != nil {
		fmt.Printf("  [WARN] Could not read the service environment: %v\n", unitEnvErr)
	}
	applied := 0
	for k, v := range unitEnv {
		if _, set := os.LookupEnv(k); !set {
			if err := os.Setenv(k, v); err == nil {
				applied++
			}
		}
	}
	if applied > 0 {
		fmt.Printf("  [OK]   %d variable(s) taken from the senhub-agent service's environment\n", applied)
	}

	// Read raw bytes once so YAML-syntax errors can still print a
	// useful "near this line" context (LoadFromDisk only returns a
	// wrapped error).
	content, err := os.ReadFile(configPath) // #nosec G304 - user-provided path for CLI tool
	if err != nil {
		fmt.Printf("  [ERROR] Cannot read file: %v\n", err)
		return checkOutcome{loadErr: fmt.Errorf("cannot read file: %w", err)}
	}

	// Build a minimal logger for the loader so the WARN events
	// (legacy monolithic detection, duplicate strategy override) reach
	// the operator. WarnLevel keeps the noise low.
	zlog := zerolog.New(os.Stderr).Level(zerolog.WarnLevel)
	base := (*agentLogger.Logger)(&zlog)
	loaderLog := agentLogger.NewModuleLogger(base, "configuration.check")

	config, removed, err := configuration.LoadFromDiskWithRemoved(configPath, loaderLog)
	if err != nil {
		// LoadFromDisk returns wrapped errors for: open failures,
		// YAML parse failures, substitution failures. We've already
		// confirmed the file is readable; the most operator-useful
		// case is a YAML parse error — show the near-context block.
		fmt.Println("  [ERROR] Configuration load failed")
		fmt.Printf("           %v\n", err)
		fmt.Println()
		var parseErr *configuration.ParseError
		if errors.As(err, &parseErr) {
			// Multi-file layouts fail on a probes.d/ or strategies.d/
			// fragment, not on the top-level file we already read.
			// Show the file the decoder actually choked on, and hand
			// the unwrapped decoder error over — the "yaml: line N:"
			// prefix it carries is what locates the offending line.
			src := content
			if parseErr.Path != configPath {
				if raw, readErr := os.ReadFile(parseErr.Path); readErr == nil { // #nosec G304 - path came from the loader walking the configured *.d/ directories
					src = raw
				}
			}
			showYAMLErrorContext(string(src), parseErr.Err)
		}
		return checkOutcome{loadErr: fmt.Errorf("configuration load failed: %w", err)}
	}

	errorCount := 0
	warnings := 0

	// A ${env:NAME} whose variable is not set resolves to "" without a
	// word from the loader. Under the service unit the variable is there;
	// in the shell running this check it usually is not, and the
	// resulting error then points at a file that has no defect (#892).
	// Name the variable first so the errors below read in that light.
	unsetEnv := configuration.UnsetEnvReferences(configPath)
	for _, ref := range unsetEnv {
		fmt.Printf("  [WARN] ${env:%s} in %s: %s is not set in this shell\n", ref.Name, ref.File, ref.Name)
		warnings++
	}
	if len(unsetEnv) > 0 {
		if runtime.GOOS == "windows" {
			fmt.Println("         The service reads its variables from its registry key (HKLM\\SYSTEM\\CurrentControlSet\\")
			fmt.Println("         Services\\senhub-agent, value Environment); set them there or in this shell.")
		} else {
			fmt.Println("         The service reads its variables from its unit; run the check with the same")
			fmt.Println("         environment (systemctl show senhub-agent -p Environment) or export them first.")
		}
	}

	// A top-level key no field reads is dropped by the loader: a typo in a
	// block name loses the whole block without a word.
	if unknown, uerr := configuration.FindUnknownRootKeys(configPath); uerr == nil {
		for _, k := range unknown {
			fmt.Printf("  [WARN] %s: top-level key %q is not read and has no effect (accepted: %s)\n",
				filepath.Base(configPath), k, strings.Join(configuration.KnownRootKeys(), ", "))
			warnings++
		}
	}
	// A key inside the agent block that no field reads is dropped by the
	// loader the same way: a misspelt licence key, or a setting from an
	// older version that no longer does anything.
	if unknown, uerr := configuration.FindUnknownAgentKeys(configPath); uerr == nil {
		for _, k := range unknown {
			fmt.Printf("  [WARN] %s: key \"agent.%s\" is not read and has no effect (accepted under agent: %s)\n",
				filepath.Base(configPath), k, strings.Join(configuration.KnownAgentKeys(), ", "))
			warnings++
		}
	}

	// A start-time split that is refused is only a log line, repeated at
	// every start; say it here, where doctor reads it too.
	if configuration.HasMonolithicMarkers(content) {
		if blocker := configuration.MonolithicSplitBlocker(configPath); blocker != nil {
			fmt.Printf("  [WARN] the agent cannot split %s into probes.d/ and strategies.d/: %v\n", filepath.Base(configPath), blocker)
			warnings++
		} else {
			fmt.Printf("  [INFO] %s is in the single-file layout; the agent splits it into probes.d/ and strategies.d/ at its next start (if it stays so, the start log says why: \"Monolithic config not split\")\n", filepath.Base(configPath))
		}
	}

	// Config version. Validate against the agent's supported range
	// (MinimumConfigVersion..CurrentConfigVersion) rather than a
	// hardcoded literal, so `config check` tracks the source of truth
	// in config_version.go. A missing field defaults to version 1
	// (legacy) at load time, mirroring the loader.
	switch {
	case config.ConfigVersion == 0:
		fmt.Printf("  [ERROR] config_version missing (expected %d)\n", configuration.CurrentConfigVersion)
		errorCount++
	case configuration.ValidateConfigVersion(config.ConfigVersion) != nil:
		fmt.Printf("  [ERROR] config_version: %d (%v)\n",
			config.ConfigVersion, configuration.ValidateConfigVersion(config.ConfigVersion))
		errorCount++
	case config.ConfigVersion < configuration.CurrentConfigVersion:
		fmt.Printf("  [OK]   config_version: %d (agent supports up to %d; will migrate on next write)\n",
			config.ConfigVersion, configuration.CurrentConfigVersion)
	default:
		fmt.Printf("  [OK]   config_version: %d\n", config.ConfigVersion)
	}

	keyLine, keyErr, keyWarn := agentKeyCheckLine(config.Agent.Key)
	fmt.Println(keyLine)
	if keyErr {
		errorCount++
	}
	if keyWarn {
		warnings++
	}

	// License
	if config.Agent.License != "" {
		validator, validatorErr := license.GetDefaultValidator(7)
		if validatorErr != nil {
			fmt.Printf("  [WARN] Cannot initialize license validator: %v\n", validatorErr)
			warnings++
		} else {
			lic, licErr := validator.ValidateLicense(config.Agent.License)
			if licErr != nil {
				fmt.Printf("  [ERROR] agent.license: invalid (%v)\n", licErr)
				errorCount++
			} else {
				fmt.Printf("  [OK]   agent.license: tier=%s, expires=%s\n",
					lic.Tier, lic.ExpiresAt.Format("2006-01-02"))

				if lic.IsExpired {
					fmt.Println("  [WARN] License is EXPIRED")
					warnings++
				}

				// Verify binding
				if config.Agent.Key != "" && !license.VerifyBinding(config.Agent.License, config.Agent.Key, lic) {
					fmt.Println("  [ERROR] License is not bound to this agent key")
					errorCount++
				} else if config.Agent.Key != "" {
					fmt.Println("  [OK]   License binding verified")
				}
			}
		}
	} else {
		// The free tier is a supported setup, not a condition to fix: it
		// must not turn config check (and a validator built on it) amber.
		fmt.Println("  [INFO] agent.license not set (free tier)")
	}

	// Probes
	if len(config.Probes) == 0 {
		fmt.Println("  [WARN] No probes configured")
		warnings++
	} else {
		disabled := 0
		for _, p := range config.Probes {
			if !p.IsEnabled() {
				disabled++
			}
		}
		if disabled > 0 {
			// Stated up front rather than buried per probe: "n configured" and
			// "n collecting" being different numbers is the first thing an
			// operator needs to know when data is missing.
			fmt.Printf("  [OK]   %d probe(s) configured, %d disabled\n", len(config.Probes), disabled)
		} else {
			fmt.Printf("  [OK]   %d probe(s) configured\n", len(config.Probes))
		}
		// A key at the probe level that no field reads is dropped by the
		// loader and the probe runs without it: a warning, as an unread
		// key inside params is.
		if unknown, uerr := configuration.FindUnknownProbeKeys(configPath); uerr == nil {
			for _, u := range unknown {
				fmt.Printf("  [WARN] Probe %q: key %q is not read at the probe level and has no effect (accepted: %s); parameters belong under params\n",
					u.Probe, u.Key, strings.Join(configuration.KnownProbeKeys(), ", "))
				warnings++
			}
		}
		registeredProbes := probes.GetRegisteredProbeTypes()
		duplicate := duplicateProbeIndexes(config.Probes)
		for i, p := range config.Probes {
			if p.Name == "" {
				fmt.Println("  [ERROR] Probe with empty name")
				errorCount++
				continue
			}
			if duplicate[i] {
				fmt.Printf("  [ERROR] Probe %q (type: %s): the name is already used by an earlier probe; the agent runs the first and ignores this one\n", p.Name, p.Type)
				errorCount++
				continue
			}
			if p.Type == "" {
				fmt.Printf("  [ERROR] Probe %q: type is missing\n", p.Name)
				errorCount++
				continue
			}
			if !registeredProbes[p.Type] {
				fmt.Printf("  [ERROR] Probe %q: %s\n", p.Name, license.NotInThisBuild(p.Type))
				errorCount++
				continue
			}
			// An output that cannot consume logs would silently swallow
			// this probe's records: they would be routed to it, and it
			// would never read the log rail. Refuse the value instead of
			// letting the operator discover it as missing data (#836).
			badRouting := false
			onlyRemovedOutputs := len(p.LogStrategies) > 0
			for _, target := range p.LogStrategies {
				if _, removed := configuration.LookupRemovedOutput(target); removed {
					continue
				}
				onlyRemovedOutputs = false
				if !configuration.IsLogCapableStrategy(target) {
					fmt.Printf("  [ERROR] Probe %q: log_strategies names %q, which cannot receive logs (accepted: %s)\n",
						p.Name, target, strings.Join(configuration.LogCapableStrategies, ", "))
					errorCount++
					badRouting = true
				}
			}
			if badRouting {
				// Don't follow an ERROR with an OK line describing the
				// routing that was just rejected — the operator would
				// have to read both to know which one holds.
				continue
			}

			if !p.IsEnabled() {
				fmt.Printf("  [OFF]  Probe %q (type: %s) - disabled, will not collect\n", p.Name, p.Type)
			} else if onlyRemovedOutputs {
				fmt.Printf("  [OK]   Probe %q (type: %s), logs routed to no output\n", p.Name, p.Type)
			} else if len(p.LogStrategies) > 0 {
				fmt.Printf("  [OK]   Probe %q (type: %s), logs routed to %s\n",
					p.Name, p.Type, strings.Join(p.LogStrategies, ", "))
			} else {
				fmt.Printf("  [OK]   Probe %q (type: %s)\n", p.Name, p.Type)
			}

			// Validate required params per probe type
			e, w := validateProbeParams(p.Name, p.Type, p.Params)
			errorCount += e
			warnings += w
			errorCount += reportGovernanceProblems(p)
			errorCount += reportCollectTimeoutProblems(p)
		}
		for _, o := range filetailOverlaps(config.Probes) {
			fmt.Printf("  [WARN] %s is read by filetail probes %s: each line is sent once per probe and the probes share one rotation notice; declare the file in a single probe\n",
				o.path, strings.Join(o.probes, " and "))
			warnings++
		}
		for _, o := range configuration.SNMPPollTargetOverlaps(config.Probes) {
			quoted := make([]string, len(o.Probes))
			for i, name := range o.Probes {
				quoted[i] = fmt.Sprintf("%q", name)
			}
			fmt.Printf("  [WARN] %s is polled by snmp_poll probes %s with the same credential: the device is read once per probe and its metrics are duplicated; poll it from a single probe\n",
				o.Target, strings.Join(quoted, " and "))
			warnings++
		}
	}

	for _, notice := range removed {
		if notice.File != "" {
			fmt.Printf("  [WARN] Output %q in %s was removed in %s and is ignored; the other outputs run. Replace it with %s, then delete the entry\n",
				notice.Output, notice.File, notice.RemovedIn, notice.Replacement)
		} else if notice.NoLogOutput {
			fmt.Printf("  [WARN] Probe %q: log_strategies names only %q, removed in %s; this probe's logs now go to no output until you set log_strategies (for example [otlp])\n",
				notice.Probe, notice.Output, notice.RemovedIn)
		} else {
			fmt.Printf("  [WARN] Probe %q: log_strategies names %q, removed in %s; the name is ignored and the probe's logs go to the other outputs listed\n",
				notice.Probe, notice.Output, notice.RemovedIn)
		}
		warnings++
	}

	// Storage
	if len(config.Storage) == 0 {
		fmt.Println("  [ERROR] at least one storage strategy is required (the agent refuses to load a configuration without one)")
		errorCount++
	} else {
		if err := configuration.HostNameConflict(config.Agent.GlobalTags, config.Storage); err != nil {
			fmt.Printf("  [ERROR] %v\n", err)
			errorCount++
		}
		validStrategies := map[string]bool{}
		for _, name := range data_store.RegisteredStrategyNames() {
			validStrategies[name] = true
		}
		for _, s := range config.Storage {
			if s.Name == "" {
				fmt.Println("  [ERROR] storage strategy name cannot be empty")
				errorCount++
				continue
			}
			if !validStrategies[s.Name] {
				fmt.Printf("  [WARN] Storage %q: unknown strategy\n", s.Name)
				warnings++
				continue
			}
			// A key no strategy reads is invisible at runtime: the file
			// says one thing and the agent does another, which is how
			// `insecure: true` came to mean a TLS handshake (#846).
			for _, unread := range data_store.UnreadParamsFor(s.Name, s.Params) {
				if unread.Replacement != "" {
					fmt.Printf("         [WARN] Storage %q: param %q is not read; write %s instead\n",
						s.Name, unread.Key, unread.Replacement)
					warnings++
					continue
				}
				fmt.Printf("         [WARN] Storage %q: param %q is not read by the %s strategy and has no effect\n",
					s.Name, unread.Key, s.Name)
				warnings++
			}
			for _, unread := range data_store.UnreadBlockParamsFor(s.Name, s.Params) {
				fmt.Printf("         [WARN] Storage %q: param %q is not read by the %s strategy and has no effect\n",
					s.Name, unread, s.Name)
				warnings++
			}

			// And the validation the agent runs at construction: a
			// configuration this refuses is a configuration that will be
			// dropped, and reporting it valid here only moves the
			// discovery to the restart (#848).
			if verr := data_store.ValidateStrategyParams(s.Name, s.Params); verr != nil {
				fmt.Printf("  [ERROR] Storage %q: %v\n", s.Name, verr)
				var blank *otlp.BlankCredentialError
				if errors.As(verr, &blank) && len(unsetEnv) > 0 {
					fmt.Printf("          The credential is empty because %s is not set in this shell (see above);\n", unsetEnvNames(unsetEnv))
					fmt.Println("          the file itself may be correct.")
				}
				errorCount++
				continue
			}

			if s.Name == "otlp" {
				if otlp.StalenessEvictionDisabled(s.Params) {
					fmt.Printf("  [WARN] Strategy %q: staleness_ttl disables series eviction\n", s.Name)
					fmt.Println("         A series whose producer disappears (a target removed from a probe,")
					fmt.Println("         a probe denied by licence) stays in the store and the checkpoint,")
					fmt.Println("         and every restart exports its last value again.")
					warnings++
				}
				if otlp.KeepaliveOutlastsStaleness(s.Params) {
					fmt.Printf("  [WARN] Strategy %q: keepalive_interval is not below staleness_ttl\n", s.Name)
					fmt.Println("         A series is evicted before its keepalive is due, so a probe slower")
					fmt.Println("         than the export disappears from the backend between two runs.")
					warnings++
				}
				if verr := otlp.ValidateEntitiesRedactAttributes(s.Params); verr != nil {
					fmt.Printf("  [ERROR] Storage %q: %v\n", s.Name, verr)
					errorCount++
					continue
				}
			}
			if s.Name != "http" {
				fmt.Printf("  [OK]   Storage: %s\n", s.Name)
				continue
			}
			policy, perr := httpstrategy.ParseConsolePolicy(s.Params)
			if perr != nil {
				fmt.Printf("  [ERROR] Storage %q: %v\n", s.Name, perr)
				fmt.Println("          The agent runs with this file, but its console stays read-only until the block is fixed.")
				errorCount++
				continue
			}
			fmt.Printf("  [OK]   Storage: %s\n", s.Name)
			fmt.Printf("  [INFO] Console mode: %s (%s)\n", policy.Mode(), policy.Describe())
		}
		reportEntityEmission(config.Entities, config.Storage)
	}

	errorCount += reportAgentGovernanceProblems(config.Governance)
	errorCount += reportLogsProblems(config.Logs)

	extErrors, extWarnings := reportExtensions(config)
	errorCount += extErrors
	warnings += extWarnings

	errorCount, warnings = reportNagiosFile(configPath, errorCount, warnings)

	// Binary writability. What is correct differs per platform: on Linux the
	// daemon must NOT be able to write its own executable (#794), everywhere
	// else the in-process updater needs to (#377). checkAutoUpdateWritability
	// reports whichever is wrong for the platform it runs on.
	//
	// Checked whenever the agent is configured, not only when auto_update is
	// enabled: on Linux a writable binary is a security finding on its own, and
	// turning auto-update off does not make it safe.
	// The registry URL is a BASE the agent appends to. A value carrying
	// a path the agent adds itself doubles it, and updates then fail
	// silently — the host stays on its installed version with
	// `enabled: true` still in the file. Say so at check time rather
	// than letting it be discovered months later (#747, #840).
	if config.AutoUpdate != nil {
		if p := configuration.CheckRegistryURL(config.AutoUpdate.URL); p != nil {
			if p.Suggestion != "" {
				fmt.Printf("  [WARN] auto_update.url %s\n", p.Reason)
				fmt.Printf("         configured: %s\n", config.AutoUpdate.URL)
				fmt.Printf("         write instead: %s\n", p.Suggestion)
				warnings++
			} else {
				fmt.Printf("  [ERROR] auto_update.url %s\n", p.Reason)
				fmt.Printf("          configured: %s\n", config.AutoUpdate.URL)
				errorCount++
			}
		}
	}

	if warn := checkAutoUpdateWritability(); warn != "" {
		fmt.Printf("  [WARN] %s\n", warn)
		warnings++
	} else if config.AutoUpdate != nil && config.AutoUpdate.Enabled {
		if runtime.GOOS == "linux" {
			fmt.Println("  [OK]   auto_update.enabled: new versions are reported; install them with 'sudo senhub-agent update'")
		} else {
			fmt.Println("  [OK]   auto_update.enabled: binary is replaceable in place")
		}
	}

	// Summary
	fmt.Println()
	if errorCount == 0 && warnings == 0 {
		fmt.Println("Configuration is valid.")
	} else if errorCount == 0 {
		fmt.Printf("Configuration is valid with %d warning(s).\n", warnings)
	} else {
		fmt.Printf("Configuration has %d error(s) and %d warning(s).\n", errorCount, warnings)
	}
	return checkOutcome{errors: errorCount, warnings: warnings}
}

// agentKeyCheckLine reports the agent key without its value: the key is
// the bearer token a monitoring tool reads the agent with, and the output
// of a check gets pasted into tickets and chats.
func agentKeyCheckLine(key string) (line string, isError, isWarning bool) {
	switch {
	case key == "":
		return "  [ERROR] agent.key is missing", true, false
	case !uuidShape.MatchString(key):
		return "  [WARN] agent.key: set, but not a UUID (the agent generates a random UUID; a short key is guessable)", false, true
	default:
		return "  [OK]   agent.key: set (UUID, value hidden; `senhub-agent key show` prints it)", false, false
	}
}

var uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// showYAMLErrorContext shows the problematic line from the YAML file
func showYAMLErrorContext(content string, yamlErr error) {
	errMsg := yamlErr.Error()

	// Extract line number from "yaml: line N: ..."
	lineNum := 0
	if _, err := fmt.Sscanf(errMsg, "yaml: line %d:", &lineNum); err != nil || lineNum == 0 {
		fmt.Printf("  %s\n", errMsg)
		return
	}

	lines := strings.Split(content, "\n")
	fmt.Printf("  Error at line %d: %s\n\n", lineNum, errMsg[strings.Index(errMsg, ":")+2:])

	// Show context: 2 lines before, the error line, 2 lines after
	start := lineNum - 3
	if start < 0 {
		start = 0
	}
	end := lineNum + 2
	if end > len(lines) {
		end = len(lines)
	}

	for i := start; i < end; i++ {
		marker := "  "
		if i == lineNum-1 {
			marker = ">>"
		}
		fmt.Printf("  %s %3d | %s\n", marker, i+1, lines[i])
	}
	fmt.Println()

	// Common hints
	if strings.Contains(errMsg, "could not find expected ':'") {
		fmt.Println("  Hint: Check for missing space after ':' (e.g., 'key:value' should be 'key: value')")
	} else if strings.Contains(errMsg, "did not find expected") {
		fmt.Println("  Hint: Check indentation — YAML uses spaces, not tabs")
	}
}

// validateProbeParams checks required parameters for each probe type
// duplicateProbeIndexes marks every probe whose name an earlier probe
// already uses: the sensor starts the first and skips the rest, so each
// of them is configuration that never collects.
func duplicateProbeIndexes(list []configuration.ProbeConfig) map[int]bool {
	seen := map[string]bool{}
	dup := map[int]bool{}
	for i, p := range list {
		if p.Name == "" {
			continue
		}
		if seen[p.Name] {
			dup[i] = true
		}
		seen[p.Name] = true
	}
	return dup
}

type pathOverlap struct {
	path   string
	probes []string
}

// filetailOverlaps lists every path pattern declared by more than one
// enabled filetail probe. nxadm/tail delivers a path's change events to
// a single tail per process, so two tails on one file both miss its
// rotation.
func filetailOverlaps(list []configuration.ProbeConfig) []pathOverlap {
	owners := map[string][]string{}
	var order []string
	for _, p := range list {
		if p.Type != "filetail" || !p.IsEnabled() {
			continue
		}
		var paths []string
		switch v := p.Params["paths"].(type) {
		case []string:
			paths = v
		case []interface{}:
			for _, raw := range v {
				if s, ok := raw.(string); ok {
					paths = append(paths, s)
				}
			}
		}
		seen := map[string]bool{}
		for _, s := range paths {
			if s == "" {
				continue
			}
			clean := filepath.Clean(s)
			if seen[clean] {
				continue
			}
			seen[clean] = true
			if len(owners[clean]) == 0 {
				order = append(order, clean)
			}
			owners[clean] = append(owners[clean], fmt.Sprintf("%q", p.Name))
		}
	}
	var out []pathOverlap
	for _, path := range order {
		if len(owners[path]) > 1 {
			out = append(out, pathOverlap{path: path, probes: owners[path]})
		}
	}
	return out
}

func validateProbeParams(name, probeType string, params map[string]interface{}) (errors, warnings int) {
	// Checked for every probe type, before anything else: a parameter the
	// probe does not read is invisible at runtime, and this verb is where
	// an operator finds out before deploying rather than after (#842).
	errors, warnings = reportLegacyProbeParams(name, probeType, params)

	// A probe that declares its schema is checked against it first: a
	// missing required key, a value outside its closed set or of the
	// wrong shape, and a key the probe never reads are all errors — the
	// file asks for something that will not happen. This is the same
	// front door the web configurator uses, so both give one answer.
	schemaErrors, schemaWarnings := reportSchemaProblems(name, probeType, params)
	errors += schemaErrors
	warnings += schemaWarnings

	// Then ask the probe itself. Every range and coherence check a probe
	// performs lives in its constructor, so a check that never builds one
	// passes on the mistakes operators actually make: `priority: 99` was
	// reported [OK] and the probe then refused to start (#848). The probe
	// is constructed and dropped — no Start, so nothing opens a socket or
	// a file.
	e, w := reportProbeParamProblems(name, probeType, params)
	errors += e
	warnings += w
	warnings += reportMultilineProblems(name, params)
	warnings += reportProcessPerPIDProblems(name, probeType, params)
	if probeType == "filetail" {
		warnings += reportFiletailProtectedHome(name, params)
	}

	// Citrix has two accepted formats: nested director block (0.1.87+) or flat director_url/base_url.
	// Validate manually instead of using a flat required-list.
	if probeType == "citrix" {
		citrixErrors, citrixWarnings := validateCitrixParams(name, params)
		return errors + citrixErrors, warnings + citrixWarnings
	}

	// Check for common misconfigurations
	if probeType == "veeam" {
		if interval, ok := params["interval"]; ok {
			if intVal, ok := interval.(int); ok && intVal < 60 {
				fmt.Printf("         [WARN] Probe %q: interval %ds is very short (recommended: 300s)\n", name, intVal)
				warnings++
			}
		}
	}

	return errors, warnings
}

// reportSchemaProblems checks params against the probe's declared schema
// when it has one, for what nothing else reports: a required key that is
// missing, and a key the probe never reads. A legacy name is left to
// reportLegacyProbeParams, which knows its replacement; a value of the
// wrong shape is left to the constructor probe, which says what the
// probe does with it (#847).
func reportSchemaProblems(name, probeType string, params map[string]interface{}) (errors, warnings int) {
	spec, ok := probes.ProbeSpecFor(probeType)
	if !ok {
		return 0, 0
	}
	legacy := probes.LegacyParamsFor(probeType)
	for _, problem := range spec.CheckParams(params) {
		switch problem.Kind {
		case probes.ProblemMissing:
			fmt.Printf("         [ERROR] Probe %q: param %q is required\n", name, problem.Key)
			errors++
		case probes.ProblemUnknown:
			if _, isLegacy := legacy[problem.Key]; isLegacy {
				continue
			}
			// The agent starts the probe and ignores the key, so the
			// check says so rather than failing a configuration that runs
			// (#973): a script that stops on ERROR stopped on a working file.
			fmt.Printf("         [WARN] Probe %q: param %q is not read by this probe and has no effect\n", name, problem.Key)
			warnings++
		}
	}
	return errors, warnings
}

// reportGovernanceProblems checks the instance's governance block: a key
// the vocabulary does not have, a wrong shape, or a value outside a closed
// set. The block is optional; absent is silent.
func reportGovernanceProblems(p configuration.ProbeConfig) (errors int) {
	if p.Governance == nil {
		return 0
	}
	for _, problem := range probes.CheckGovernance(p.Governance) {
		fmt.Printf("         [ERROR] Probe %q: %s: %s\n", p.Name, problem.Key, problem.Message)
		errors++
	}
	if errors > 0 {
		return errors
	}
	if _, err := p.ParseGovernance(); err != nil {
		fmt.Printf("         [ERROR] Probe %q: governance: %v\n", p.Name, err)
		errors++
	}
	return errors
}

// reportCollectTimeoutProblems checks the probe's collect_timeout: a value
// that is not a duration or a number of seconds, or is negative, is an
// error naming the key. Absent is silent.
func reportCollectTimeoutProblems(p configuration.ProbeConfig) (errors int) {
	if _, err := probes.CollectTimeoutOf(p); err != nil {
		fmt.Printf("         [ERROR] %v\n", err)
		errors++
	}
	return errors
}

// reportLogsProblems checks the `logs:` block: a masking rule whose
// name or pattern cannot be used is an error naming the rule.
func reportLogsProblems(c *configuration.LogsConfig) (errors int) {
	for _, err := range configuration.ValidateLogsConfig(c) {
		fmt.Printf("  [ERROR] Logs: %v\n", err)
		errors++
	}
	return errors
}

// reportAgentGovernanceProblems applies to the agent-level governance
// block the same two checks a probe's block gets.
func reportAgentGovernanceProblems(block map[string]interface{}) (errors int) {
	if block == nil {
		return 0
	}
	for _, problem := range probes.CheckGovernance(block) {
		fmt.Printf("  [ERROR] Agent governance: %s: %s\n", problem.Key, problem.Message)
		errors++
	}
	if errors > 0 {
		return errors
	}
	if _, err := governance.Parse(block); err != nil {
		fmt.Printf("  [ERROR] Agent governance: %v\n", err)
		errors++
	}
	return errors
}

// reportProbeParamProblems builds the probe and reports what it refuses.
//
// Two different answers matter to an operator: a value the probe rejects
// outright (an error — the probe will not start), and a value the probe
// could not read and silently replaced with its default (a warning — the
// probe starts, doing something other than what the file says, #847).
func reportProbeParamProblems(name, probeType string, params map[string]interface{}) (errors, warnings int) {
	ctor, known := probes.LookupProbeConstructor(probeType)
	if !known {
		return 0, 0
	}

	// The probe's own logger goes nowhere: `config check` speaks in
	// [OK]/[WARN]/[ERROR] lines, and a probe logging its construction
	// would interleave with them.
	discard := zerolog.New(io.Discard).Level(zerolog.Disabled)
	probeLogger := (*agentLogger.Logger)(&discard)

	var ctorErr error
	issues := types.CollectParamIssues(func() {
		_, ctorErr = ctor(params, probeLogger)
	})

	for _, issue := range issues {
		fmt.Printf("         [WARN] Probe %q: param %q reads %v, which is not %s — the probe ignores it and uses its default\n",
			name, issue.Key, issue.Got, issue.Want)
		warnings++
	}

	if ctorErr != nil {
		fmt.Printf("         [ERROR] Probe %q: %v\n", name, ctorErr)
		errors++
	}

	return errors, warnings
}

// reportLegacyProbeParams reports the parameter names a probe used to
// answer to and no longer does.
//
// A renamed one is a warning: the configuration still works, and the
// operator is told the spelling to converge on. One with no equivalent
// is an ERROR — they asked for something that will not happen, and
// silence about it is exactly how `sslmode: require` came to mean a
// plaintext connection.
func reportLegacyProbeParams(name, probeType string, params map[string]interface{}) (errors, warnings int) {
	declared := probes.LegacyParamsFor(probeType)
	for _, key := range probes.LegacyParamsUsed(probeType, params) {
		p := declared[key]

		detail := ""
		if p.Replacement != "" {
			detail = fmt.Sprintf(" — use %q", p.Replacement)
		}
		if p.Note != "" {
			detail += " (" + p.Note + ")"
		}

		if p.Accepted {
			fmt.Printf("         [WARN] Probe %q: param %q has been renamed%s\n", name, key, detail)
			warnings++
			continue
		}
		fmt.Printf("         [ERROR] Probe %q: param %q is not read by the %s probe and has no effect%s\n", name, key, probeType, detail)
		errors++
	}
	return errors, warnings
}

// asStringMap coerces a value that may be map[string]interface{} or map[interface{}]interface{}
// (yaml.v2 decodes nested maps with interface keys) into map[string]interface{}.
func asStringMap(v interface{}) (map[string]interface{}, bool) {
	if m, ok := v.(map[string]interface{}); ok {
		return m, true
	}
	if mi, ok := v.(map[interface{}]interface{}); ok {
		out := make(map[string]interface{}, len(mi))
		for k, val := range mi {
			if ks, ok := k.(string); ok {
				out[ks] = val
			}
		}
		return out, true
	}
	return nil, false
}

// validateCitrixParams validates Citrix probe config (accepts nested director block or flat director_url/base_url).
func validateCitrixParams(name string, params map[string]interface{}) (errors, warnings int) {
	// New format: director: { url, auth: { username, password } }
	if director, ok := asStringMap(params["director"]); ok {
		if url, _ := director["url"].(string); url == "" {
			fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "director.url")
			errors++
		}
		auth, authOK := asStringMap(director["auth"])
		if !authOK {
			fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "director.auth")
			errors++
		} else {
			if u, _ := auth["username"].(string); u == "" {
				fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "director.auth.username")
				errors++
			}
			if p, _ := auth["password"].(string); p == "" {
				fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "director.auth.password")
				errors++
			}
		}
		return errors, warnings
	}

	// Legacy format: director_url (or base_url) + auth: { username, password }
	url, _ := params["director_url"].(string)
	if url == "" {
		url, _ = params["base_url"].(string)
	}
	if url == "" {
		fmt.Printf("         [ERROR] Probe %q: missing required param %q (or %q, or nested %q)\n", name, "director_url", "base_url", "director.url")
		errors++
	}
	auth, authOK := asStringMap(params["auth"])
	if !authOK {
		fmt.Printf("         [ERROR] Probe %q: missing required param %q (or nested %q)\n", name, "auth", "director.auth")
		errors++
	} else {
		if u, _ := auth["username"].(string); u == "" {
			fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "auth.username")
			errors++
		}
		if p, _ := auth["password"].(string); p == "" {
			fmt.Printf("         [ERROR] Probe %q: missing required param %q\n", name, "auth.password")
			errors++
		}
	}
	return errors, warnings
}

// unsetEnvNames joins the distinct variable names of refs for a message.
func unsetEnvNames(refs []configuration.EnvReference) string {
	var names []string
	for _, ref := range refs {
		if len(names) == 0 || names[len(names)-1] != ref.Name {
			names = append(names, ref.Name)
		}
	}
	return strings.Join(names, ", ")
}

// extractAdminKeyFromConfig resolves the administration key of the HTTP
// output — the one the console answers to. It is read through the real
// loader, because an install seals it and the file then holds a
// ${secret:} reference rather than the value.
//
// An empty answer means the installation has no administration key: the
// console is not served, and the caller says so rather than opening an
// address that would answer 404.
func extractAdminKeyFromConfig(configPath string) (string, error) {
	if err := validateConfigPath(configPath); err != nil {
		return "", fmt.Errorf("invalid config path: %w", err)
	}
	cfg, err := configuration.LoadForShow(configPath, configuration.ShowResolved, nil)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", configPath, err)
	}
	for _, out := range cfg.Storage {
		if out.Name != "http" {
			continue
		}
		key, _ := out.Params["admin_key"].(string)
		key = strings.TrimSpace(key)
		if key != "" && !strings.Contains(key, "${") {
			return key, nil
		}
	}
	return "", nil
}

// reportEntityEmission says, next to an OTLP output that just read as
// valid, that no entity event will leave this agent when nothing turns
// emission on. It reports whether the note was printed.
//
// Emission is off unless an `entities:` block or the output's
// `signals.entities.enabled` says otherwise. That default is deliberate,
// so this is a note rather than a warning: an install that never wanted
// entities is correct. What was not correct was the silence — a
// hand-written strategies.d exports metrics and logs normally, `[OK]
// Storage: otlp` prints, and the host is absent from every topology
// built on the rail, with nothing anywhere saying why (#938).
func reportEntityEmission(entities *configuration.EntitiesConfig, storage []configuration.StorageConfig) bool {
	hasOTLP := false
	for _, s := range storage {
		if s.Name == "otlp" {
			hasOTLP = true
		}
	}
	if !hasOTLP || entitydetect.Resolve(entities, storage, "").Enabled {
		return false
	}
	fmt.Println("  [NOTE] No entity event is emitted: neither an `entities:` block nor")
	fmt.Println("         `signals.entities.enabled` on the otlp output is set. Metrics and")
	fmt.Println("         logs export normally; a consumer of the topology sees this host")
	fmt.Println("         as absent. Add `entities: {enabled: true}` to turn it on.")
	return true
}

// reportMultilineProblems warns on a multiline block that parses but
// probably folds lines the reverse of what its author meant, whatever probe
// carries it.
func reportMultilineProblems(name string, params map[string]interface{}) (warnings int) {
	var ml logparse.MultilineConfig
	if err := logparse.ParseMultiline(params, &ml); err != nil {
		return 0
	}
	if w := logparse.MultilineWarning(ml); w != "" {
		fmt.Printf("         [WARN] Probe %q: %s\n", name, w)
		return 1
	}
	return 0
}

// reportFiletailProtectedHome warns on a filetail path the packaged systemd
// unit hides with ProtectHome: such a path stays empty with no other symptom.
func reportFiletailProtectedHome(name string, params map[string]interface{}) (warnings int) {
	if runtime.GOOS != "linux" {
		return 0
	}
	paths, _ := types.StringSliceParam(params, "paths")
	for _, p := range paths {
		dir, hidden := filetail.HiddenByProtectHome(p)
		if !hidden {
			continue
		}
		fmt.Printf("         [WARN] Probe %q: %s is under %s, which the systemd unit hides with ProtectHome; if the agent runs as a service, %s\n", name, p, dir, filetail.ProtectHomeFix)
		warnings++
	}
	return warnings
}

// processPerPIDWarning is the cardinality warning for the process probe
// when top_n is combined with per-process series; empty otherwise.
func processPerPIDWarning(probeType string, params map[string]interface{}) string {
	if probeType != "process" {
		return ""
	}
	detail, _ := params["detail"].(map[string]interface{})
	if perPID, _ := detail["per_pid"].(bool); !perPID {
		return ""
	}
	filter, _ := params["filter"].(map[string]interface{})
	if n, ok := types.IntParam(filter, "top_n"); !ok || n <= 0 {
		return "detail.per_pid only applies with filter.top_n and has no effect without it"
	}
	return "detail.per_pid with filter.top_n tags every series with the process id and creation time: each process entering the top creates new series that are never reused, so the series count grows without bound; leave per_pid off for the stable per-name roll-up"
}

func reportProcessPerPIDProblems(name, probeType string, params map[string]interface{}) (warnings int) {
	if w := processPerPIDWarning(probeType, params); w != "" {
		fmt.Printf("         [WARN] Probe %q: %s\n", name, w)
		return 1
	}
	return 0
}
