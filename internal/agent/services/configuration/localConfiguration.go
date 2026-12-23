// LocalConfiguration handles configuration from YAML files
// Responsibilities:
// - Local YAML configuration loading
// - Agent key generation
// - TLS certificate management
package configuration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/fsnotify/fsnotify"
	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/configuration/secret"
	"senhub-agent.go/internal/agent/services/logger"
)

// LocalConfigurationData represents the YAML configuration structure
type LocalConfigurationData struct {
	ConfigVersion int              `yaml:"config_version"` // Configuration format version
	Agent         LocalAgentConfig `yaml:"agent"`
	Storage       []StorageConfig  `yaml:"storage"`
	// DisabledOutputs are the outputs an overlay disabled: never
	// instantiated, kept so the health can report them.
	DisabledOutputs []StorageConfig   `yaml:"-"`
	Probes          []ProbeConfig     `yaml:"probes"`
	AutoUpdate      *AutoUpdateConfig `yaml:"auto_update,omitempty"`
	Cache           *CacheConfig      `yaml:"cache,omitempty"`
	// Logs holds the settings of the agent's log rail. Absent, the
	// default masking preset applies.
	Logs *LogsConfig `yaml:"logs,omitempty"`
	// Entities configures the entity rail's PRODUCER. It sits here
	// rather than under an output because what this host is does not
	// depend on where the description is shipped: the detector feeds a
	// fan-out channel every output may subscribe to. Absent, the agent
	// falls back to whatever an OTLP output declares, which is where
	// this used to live (#932).
	Entities *EntitiesConfig `yaml:"entities,omitempty"`
	// Governance is the operator-asserted ownership, criticality,
	// location and lifecycle of the host this agent runs on. It is kept
	// raw: the governance package owns the shape and the closed sets.
	Governance map[string]interface{} `yaml:"governance,omitempty"`
	// Extensions holds the top-level blocks a registered extension
	// claims, keyed by block name. Any other unknown top-level key is
	// dropped by normalizeYAMLTypes, as it always was.
	Extensions map[string]interface{} `yaml:",inline"`
}

// EntitiesConfig is the operator's control over entity detection.
//
// Detection has a cost — every source is polled on a cycle, and the
// dependency scanner reads sockets — so an agent that does not want it
// pays nothing, and one that does says so here rather than inheriting
// the decision from an output's settings.
type EntitiesConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Interval string `yaml:"interval,omitempty"`
	// DependsOn maps this host's outbound dependencies. Off by default:
	// reading which peers a host talks to can be privacy-sensitive.
	DependsOn *EntitiesDependsOnConfig `yaml:"depends_on,omitempty"`
	// Neighbors reports this host's ARP/NDP neighbours as network.neighbor
	// entities. Off by default: a Toise older than the type rejects them.
	Neighbors *EntitiesNeighborsConfig `yaml:"neighbors,omitempty"`
	// Aggregation links a LAG member port to its aggregate
	// (aggregated_into). Off by default: a Toise older than the relation
	// rejects it.
	Aggregation *EntitiesAggregationConfig `yaml:"aggregation,omitempty"`
	// InboundCallers reports who connects to this host's listeners as OTLP
	// log records and one metric, never as entities. Off by default: which
	// clients reach a host can be sensitive.
	InboundCallers *EntitiesInboundCallersConfig `yaml:"inbound_callers,omitempty"`
	// EBPF lets the dependency scanner ask the optional senhub-ebpf helper
	// which process owns a socket it cannot read. On by default: it does
	// nothing unless the helper's socket exists.
	EBPF *EntitiesEBPFConfig `yaml:"ebpf,omitempty"`
	// Software reports the host's installed software (dpkg, rpm, the
	// Windows Uninstall keys) as host.software entities. Off by default:
	// a Toise older than the type rejects them.
	Software *EntitiesSoftwareConfig `yaml:"software,omitempty"`
}

// EntitiesSoftwareConfig is the installed-software inventory.
type EntitiesSoftwareConfig struct {
	Enabled bool `yaml:"enabled"`
	// Interval is how often the package databases are read; "" means 1h.
	Interval string `yaml:"interval,omitempty"`
}

// EntitiesEBPFConfig is the switch of the eBPF helper client.
type EntitiesEBPFConfig struct {
	Enabled *bool `yaml:"enabled,omitempty"`
}

// EntitiesInboundCallersConfig is the inbound-callers log report.
type EntitiesInboundCallersConfig struct {
	Enabled bool `yaml:"enabled"`
	// PublicAddresses is what leaves the host about a caller whose address is
	// public: "clear" (default), "truncated" (the /24 or /48 only) or "count"
	// (counted, never reported).
	PublicAddresses string `yaml:"public_addresses,omitempty"`
}

type EntitiesAggregationConfig struct {
	Enabled bool `yaml:"enabled"`
}

type EntitiesDependsOnConfig struct {
	Enabled bool `yaml:"enabled"`
	// Debounce is how many consecutive scrapes a peer must persist
	// before its dependency is reported — the line between a durable
	// dependency and a passing connection.
	Debounce     int      `yaml:"debounce,omitempty"`
	ExcludeCIDRs []string `yaml:"exclude_cidrs,omitempty"`
}

type EntitiesNeighborsConfig struct {
	Enabled    bool `yaml:"enabled"`
	ResolvesTo bool `yaml:"resolves_to,omitempty"`
}

// LocalAgentConfig represents agent-specific configuration
type LocalAgentConfig struct {
	Key     string `yaml:"key"`
	License string `yaml:"license,omitempty"` // JWT license token or JSON for testing
	// LicenseRevocations is the signed revocation list read from
	// license.revocations.jwt; never part of the YAML.
	LicenseRevocations string `yaml:"-"`
	// GlobalTags are applied to every datapoint of every probe (multi-site /
	// multi-tenant labelling). A probe's own custom_tags override a global_tag
	// with the same key. Keep small (< ~10 keys) to bound backend cardinality.
	GlobalTags map[string]string `yaml:"global_tags,omitempty"`
}

// TLSConfig represents TLS/HTTPS configuration
type TLSConfig struct {
	Enabled       bool     `yaml:"enabled"`
	MinTlsVersion string   `yaml:"min_tls_version"`
	CipherSuites  []string `yaml:"cipher_suites"`
}

// AutoUpdateConfig represents auto-update configuration
type AutoUpdateConfig struct {
	Enabled     bool   `yaml:"enabled"`
	IncludeBeta bool   `yaml:"include_beta"`
	URL         string `yaml:"url"`
	// Version is the target the active updater tracks: "latest" (the default
	// when omitted) resolves the newest stable from the registry; an explicit
	// version pins to it. Empty here used to leave the active updater comparing
	// against an empty string and concluding "no update required" forever (#567).
	Version string `yaml:"version"`
}

// CacheConfig represents cache configuration
type CacheConfig struct {
	RetentionMinutes int `yaml:"retention_minutes"`
}

// LocalConfiguration manages configuration
type LocalConfiguration struct {
	// dataPo holds the current configuration as an immutable snapshot
	// swapped atomically: the watcher and rewatch goroutines write it
	// while GetConfiguration (every datapoint batch) plus the sensor,
	// auto_update and HTTP readers read it lock-free — the previous
	// bare field was the root cause of the #140 race flakes (audit
	// C3, #268). Writers always build a FRESH LocalConfigurationData
	// and Store it; nobody mutates a stored snapshot.
	dataPo        atomic.Pointer[LocalConfigurationData]
	logger        *logger.ModuleLogger
	configPath    string
	args          *cliArgs.ParsedArgs
	eventNotifier *EventNotifier
	watcher       *fsnotify.Watcher
	// stopCh + watcherWG make the watcher goroutines joinable:
	// Shutdown closes stopCh and waits, so no goroutine outlives the
	// instance (tests saw rewatch goroutines outlive t.TempDir()).
	// stopCh is now the ONLY termination signal the watcher selects on:
	// the lifecycle context closes it through an AfterFunc, so an agent
	// cancellation and a Shutdown converge on one path instead of the
	// watcher racing a caller-owned quit channel that could be nil (#285).
	stopCh         chan struct{}
	stopOnce       sync.Once
	releaseStopCtx func() bool
	watcherWG      sync.WaitGroup

	// newWatcher is fsnotify.NewWatcher, replaceable so a test can
	// exercise the kernel refusing one — the case that used to stop the
	// agent from running at all (#850) and that no test could reach
	// while the constructor was called directly.
	newWatcher func() (*fsnotify.Watcher, error)

	// reloadMu serializes reloads: the file watcher and an extension
	// asking for one would otherwise compare against the same previous
	// configuration and notify twice, or not at all.
	reloadMu sync.Mutex

	// agentKeyHeld tracks whether a changed file key is held back until restart.
	agentKeyHeld atomic.Bool

	// started records that the first load of Start succeeded.
	started       atomic.Bool
	withoutOutput atomic.Bool

	// refusals suppresses refusal warnings repeated by unchanged reloads.
	refusals refusalLog

	// lastCacheRetention is the retention GetCacheConfig last announced, so a
	// value that has not changed is not re-announced on every call.
	lastCacheRetention atomic.Int32
}

// snapshot returns the current immutable configuration snapshot
// (never nil after construction). Callers must not mutate it.
func (lc *LocalConfiguration) snapshot() *LocalConfigurationData {
	return lc.dataPo.Load()
}

// storeData publishes d as the new current snapshot.
func (lc *LocalConfiguration) storeData(d LocalConfigurationData) {
	lc.dataPo.Store(&d)
	common.SetHostNameOverride(HostNameOverride(d.Agent.GlobalTags, d.Storage))
}

// NewLocalConfiguration creates a new LocalConfiguration instance
func NewLocalConfiguration(
	args *cliArgs.ParsedArgs,
	baseLogger *logger.Logger,
) *LocalConfiguration {
	// Create module-specific logger for local configuration
	moduleLogger := logger.NewModuleLogger(baseLogger, "configuration.local")
	moduleLogger.Debug().Msg("Creating new LocalConfiguration instance")

	// Determine config path using absolute path based on binary location
	// This fixes Windows Service issue where working directory != binary directory
	configPath := args.ConfigPath
	absolutePath, err := cliArgs.GetAbsoluteConfigPath(configPath)
	if err != nil {
		moduleLogger.Error().
			Err(err).
			Str("config_path", configPath).
			Msg("Failed to determine absolute config path, using provided path as-is")
		// Fallback to provided path or default
		if configPath == "" {
			configPath = "./agent-config.yaml"
		}
	} else {
		configPath = absolutePath
	}

	lc := &LocalConfiguration{
		logger:        moduleLogger,
		configPath:    configPath,
		args:          args,
		eventNotifier: NewEventNotifier(moduleLogger.Logger),
		newWatcher:    fsnotify.NewWatcher,
	}
	lc.storeData(LocalConfigurationData{})

	// Try to load existing configuration immediately
	if _, err := os.Stat(lc.configPath); err == nil {
		// File exists, load it
		if err := lc.loadConfiguration(); err != nil {
			moduleLogger.Warn().Err(err).Msg("Failed to load existing configuration, will use defaults")
		}
	}

	moduleLogger.Debug().
		Str("config_path", configPath).
		Msg("LocalConfiguration instance created successfully")
	return lc
}

// GetName returns the service name
func (lc *LocalConfiguration) GetName() string {
	return "LocalConfiguration"
}

// GetAgentKey returns the agent key from the local configuration
func (lc *LocalConfiguration) GetAgentKey() string {
	return lc.snapshot().Agent.Key
}

// GetAuthenticationKey implements AgentConfiguration interface
// GetConfigPath returns the absolute path of the agent config file.
func (lc *LocalConfiguration) GetConfigPath() string {
	return lc.configPath
}

func (lc *LocalConfiguration) GetAuthenticationKey() string {
	return lc.snapshot().Agent.Key
}

// GetGlobalTags implements AgentConfiguration interface — the
// agent-level global_tags emitted as OTLP Resource attributes (#202).
func (lc *LocalConfiguration) GetGlobalTags() map[string]string {
	return lc.snapshot().Agent.GlobalTags
}

// GetAutoUpdateConfig returns the auto-update configuration, with the
// registry URL normalised.
func (lc *LocalConfiguration) GetAutoUpdateConfig() *AutoUpdateConfig {
	if lc.snapshot().AutoUpdate == nil {
		// Return default configuration
		return &AutoUpdateConfig{
			Enabled: false,
			URL:     "https://eu-west-1.intake.senhub.io",
		}
	}
	cfg := *lc.snapshot().AutoUpdate
	if fixed, changed := NormalizeRegistryURL(cfg.URL); changed {
		// Once per configured value, not once per call: this function is
		// on the hot path — GetConfiguration resolves the auto-update
		// block and runs once per datapoint batch — so the previous
		// unconditional warning meant one identical line per batch, for
		// the life of the process (#840).
		if RegistryURLHadPath(cfg.URL, fixed) && ShouldWarnRegistryURL(cfg.URL) {
			lc.logger.Warn().
				Str("configured", cfg.URL).
				Str("using", fixed).
				Msg("auto_update.url carries a path the agent appends itself, so every derived URL doubled it and updates were failing silently. Using the corrected base — edit the config to stop this warning")
		}
		cfg.URL = fixed
	}
	return &cfg
}

// GetCacheConfig returns the cache configuration.
//
// It is called on every consumer that needs the retention, not once at load,
// so it says as little as possible: an omitted `cache:` block is an accepted
// default, not a fault, and warning about it on each call taught operators to
// read a WARN as noise. The configured value is announced once, and again only
// when a reload changes it.
func (lc *LocalConfiguration) GetCacheConfig() *CacheConfig {
	if lc.snapshot().Cache == nil {
		lc.logger.Debug().Msg("No cache block configured; using the default retention of 5 minutes")
		return &CacheConfig{
			RetentionMinutes: 5,
		}
	}
	cfg := lc.snapshot().Cache
	if lc.lastCacheRetention.Swap(int32(cfg.RetentionMinutes)) != int32(cfg.RetentionMinutes) {
		lc.logger.Info().
			Int("retention_minutes", cfg.RetentionMinutes).
			Msg("Cache configuration loaded from YAML")
	}
	return cfg
}

// GetLogsConfig returns the log rail settings, or nil when the
// configuration does not carry a logs block.
func (lc *LocalConfiguration) GetLogsConfig() *LogsConfig {
	d := lc.snapshot()
	if d == nil {
		return nil
	}
	return d.Logs
}

// ApplyLogRedaction installs the configured masking rules on the log
// rail and returns the problems of the rules it had to skip. It is
// called at start and on every configuration change.
func (lc *LocalConfiguration) ApplyLogRedaction() []error {
	return ApplyLogsConfig(lc.GetLogsConfig())
}

// GetEntitiesConfig returns the global entity-detection block, or nil
// when the configuration does not carry one.
func (lc *LocalConfiguration) GetEntitiesConfig() *EntitiesConfig {
	d := lc.snapshot()
	if d == nil {
		return nil
	}
	return d.Entities
}

// GetGovernance returns the agent-level governance block as loaded
// (references substituted), or nil when the configuration has none.
func (lc *LocalConfiguration) GetGovernance() map[string]interface{} {
	d := lc.snapshot()
	if d == nil {
		return nil
	}
	return d.Governance
}

// GetConfiguration returns the configuration data in ConfigurationData format
func (lc *LocalConfiguration) GetConfiguration() ConfigurationData {
	// Get auto-update configuration
	autoUpdate := lc.GetAutoUpdateConfig()
	snapshot := lc.snapshot()

	// The active updater compares against this target; an empty string makes it
	// conclude "no update required" forever (#567), so an enabled agent with no
	// explicit pin tracks the newest stable ("latest").
	updateVersion := autoUpdate.Version
	if updateVersion == "" {
		updateVersion = "latest"
	}

	// Convert local config format to remote config format
	return ConfigurationData{
		NoOutput:        snapshot.Agent.Key != "" && len(snapshot.Storage) == 0,
		StorageConfig:   snapshot.Storage,
		DisabledStorage: snapshot.DisabledOutputs,
		Probes:          snapshot.Probes,
		Agent: AgentConfig{
			RegistryUrl:        autoUpdate.URL,
			Version:            updateVersion,
			UpdateEnabled:      autoUpdate.Enabled,
			IncludeBeta:        autoUpdate.IncludeBeta,
			License:            snapshot.Agent.License,
			LicenseRevocations: snapshot.Agent.LicenseRevocations,
			AuthenticationKey:  snapshot.Agent.Key,
			GlobalTags:         snapshot.Agent.GlobalTags,
		},
	}
}

// OnConfigChanged registers a callback for configuration changes
func (lc *LocalConfiguration) OnConfigChanged(callback func(string)) {
	lc.logger.Info().Msg("Registering new configuration change callback")
	lc.eventNotifier.RegisterObserver(callback)
}

// Start initializes the local configuration and begins file watching
func (lc *LocalConfiguration) Start(ctx context.Context) error {
	lc.logger.Info().Msg("Starting LocalConfiguration with file watching")

	// Migrate configuration if needed (before loading)
	migrator := NewConfigMigrator(lc.configPath, lc.logger.Logger)
	if err := migrator.MigrateIfNeeded(); err != nil {
		lc.logger.Warn().Err(err).Msg("Configuration migration failed, continuing with current format")
	}

	// Both steps below read the configuration file. On a first install there
	// is none yet — loadOrCreateConfiguration writes it a few lines down — so
	// there is nothing to seal and nothing to migrate. Running them anyway
	// made a clean install report two warnings naming a missing file, which
	// is the first thing an operator sees on a machine that is in fact fine.
	if _, statErr := os.Stat(lc.configPath); statErr == nil {
		// Split a monolithic file first: the administration key lives in the
		// http output, which only has a mapping to receive it once the
		// strategies are fragments. Minted before the split, the key found
		// no http entry in a `storage:` sequence and the fragment came out
		// without one. The seal below finds the layout already split.
		splitBackup, splitErr := harmoniseLayout(lc.configPath, lc.logger)
		if splitErr != nil {
			lc.logger.Warn().Err(splitErr).Msg("Monolithic config not split; continuing with the current layout")
		}

		// Give an installation made before the read and administration
		// surfaces were told apart the key the second one now needs —
		// before the seal below, so the fresh plaintext key is moved
		// into the OS store in the same start rather than sitting in
		// the file until the next one.
		ensureAdminKeyOrWarn(lc.configPath, lc.logger)

		// Seal any inline plaintext secrets into the OS-native store (default
		// policy). Non-fatal by design: SealInlineSecrets restores its own backups
		// on any error, and we continue with the existing config rather than
		// refusing to start — a sealing fault must never brick the agent.
		// A layout that could not be split is reported above; sealing would
		// repeat the same refusal as a second, misleading failure.
		var sealErr error
		if splitErr == nil {
			sealErr = SealInlineSecrets(lc.configPath, lc.logger)
		}
		if sealErr == nil && splitBackup != "" {
			if err := os.Remove(splitBackup); err != nil && !os.IsNotExist(err) {
				lc.logger.Warn().Err(err).Str("file", splitBackup).Msg("Could not remove harmonise backup (plaintext may linger)")
			}
		}
		if err := sealErr; errors.Is(err, secret.ErrSealNeedsRoot) {
			lc.logger.Info().
				Str("seal_with", "sudo senhub-agent secret migrate --wire-unit").
				Msg("Inline secrets left in place: the secret store seals only as root")
		} else if errors.Is(err, secret.ErrConfigDirReadOnly) {
			warnOnce("seal-readonly", filepath.Dir(lc.configPath), func() {
				lc.logger.Info().Msg("Inline secrets left in place: the configuration directory is read-only; reference them with ${env:}, ${file:} or ${secret:}")
			})
		} else if err != nil {
			lc.logger.Warn().Err(err).Msg("Sealing inline secrets failed; continuing with the existing config")
		}

		// Converge on the file-based license: an install carrying a JWT inline in
		// agent.yaml is moved to the license.jwt sidecar. Non-fatal by design, and
		// a no-op once migrated or when the field is a ${...} reference — like the
		// seal above, a migration fault must never brick the agent.
		if err := MigrateLicenseToSidecar(lc.configPath, lc.logger); err != nil {
			lc.logger.Warn().Err(err).Msg("Migrating inline license to sidecar failed; continuing with the existing config")
		}
	}

	// Load or create configuration
	if err := lc.loadOrCreateConfiguration(); err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	lc.started.Store(true)
	lc.announceOutputs()
	lc.logChosenHTTPPort()

	// Initialize file watcher. We watch:
	//   - the directory containing the top-level config file
	//     (configPath / agent.yaml), filtered to agent.yaml and the
	//     two license sidecars — for monolithic configs this is the
	//     whole story; for multi-file it carries the global blocks.
	//     Watching the directory survives an editor that deletes and
	//     recreates the file, and lets a license dropped beside the
	//     config apply to a running agent.
	//   - the probes.d/ and strategies.d/ sibling directories when
	//     they exist. fsnotify on a directory emits events for every
	//     entry inside, so add/remove/edit of a fragment file
	//     triggers a reload without an agent restart. Pre-0.2.x
	//     these directories were silently unwatched — operators had
	//     to restart to pick up new fragments.
	//
	// None of this is fatal. The watch is a convenience — an edit picked
	// up without a restart — and it can fail for reasons that have
	// nothing to do with the operator's file: inotify has a per-user
	// instance quota, and a host running k3s can hold most of it. Exiting
	// there meant the agent restarted five times, systemd gave up, and
	// the host stopped being monitored because a convenience could not
	// start (#850). A configuration that cannot be LOADED is still fatal:
	// that is the operator's file, and it is checked above.
	var err error
	lc.watcher, err = lc.newWatcher()
	if err != nil {
		lc.degradeToUnwatched(agentstate.ConfigWatchUnavailable, err)
		return nil
	}

	baseDir := filepath.Dir(lc.configPath)
	if err := lc.watcher.Add(baseDir); err != nil {
		_ = lc.watcher.Close()
		lc.watcher = nil
		lc.degradeToUnwatched(agentstate.ConfigWatchNotWatched, err)
		return nil
	}
	lc.logger.Info().Str("dir", baseDir).Msg("Started watching configuration directory")

	for _, sub := range []string{"probes.d", "strategies.d"} {
		dir := filepath.Join(baseDir, sub)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			// Directory absent (typical for a legacy monolithic
			// install) — skip silently. A later `agent config
			// migrate` will create it and we'll be watching once
			// the operator restarts the agent. The trade-off here
			// is deliberate: hot-detecting a new directory means
			// watching the PARENT for create events, which then
			// triggers reloads on every unrelated file in
			// /etc/senhub-agent/ — too noisy.
			lc.logger.Debug().Str("dir", dir).Msg("fragment directory not watched (absent)")
			continue
		}
		if err := lc.watcher.Add(dir); err != nil {
			_ = lc.watcher.Close()
			lc.watcher = nil
			lc.degradeToUnwatched(agentstate.ConfigWatchNotWatched, err)
			return nil
		}
		lc.logger.Info().Str("dir", dir).Msg("Started watching fragment directory")
	}

	// Start watching goroutine (joinable: Shutdown closes stopCh and
	// waits on watcherWG). Cancelling ctx closes the same channel, so
	// the watcher has exactly one termination signal.
	agentstate.ClearConfigWatchDisabled()

	lc.stopCh = make(chan struct{})
	if ctx != nil {
		lc.releaseStopCtx = context.AfterFunc(ctx, func() {
			lc.stopOnce.Do(func() { close(lc.stopCh) })
		})
	}
	lc.watcherWG.Add(1)
	go lc.watchConfigFile()

	return nil
}

// degradeToUnwatched keeps the agent running without a configuration
// watch, and makes the degraded state findable.
//
// The log line is the least reliable of the three surfaces — a host that
// stops being monitored often stops shipping its logs too — so the state
// also reaches a metric and `agent status`.
func (lc *LocalConfiguration) degradeToUnwatched(reason string, cause error) {
	detail := cause.Error()
	agentstate.RecordConfigWatchDisabled(reason, detail)
	lc.logger.Warn().
		Err(cause).
		Str("config_path", lc.configPath).
		Str("reason", reason).
		Msg("Configuration changes will NOT be picked up without a restart: the file watcher could not start. Collection and export are unaffected; edit the configuration and restart the agent to apply it.")
}

// Shutdown performs cleanup and stops file watching
func (lc *LocalConfiguration) Shutdown(ctx context.Context) error {
	lc.logger.Info().Msg("Shutting down LocalConfiguration")

	if lc.releaseStopCtx != nil {
		lc.releaseStopCtx()
		lc.releaseStopCtx = nil
	}
	if lc.stopCh != nil {
		lc.stopOnce.Do(func() { close(lc.stopCh) })
	}
	if lc.watcher != nil {
		if err := lc.watcher.Close(); err != nil {
			lc.logger.Warn().Err(err).Msg("Error closing file watcher")
		}
	}
	// Join the watcher + rewatch goroutines: nothing may outlive the
	// instance (audit C3 — unjoinable watcher).
	lc.watcherWG.Wait()

	return nil
}
