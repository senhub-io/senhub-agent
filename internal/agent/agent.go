// Package agent manages the core agent lifecycle and services orchestration.
//
// Configuration is read from local YAML files (the `agent.yaml` +
// `probes.d/` + `strategies.d/` multi-file layout, or a single file).
// Data-push strategies (senhub, otlp, http, prtg, …) send metrics to
// whichever back-end the operator wires up in `strategies.d/`.
package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/extensionhost"
	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/entitydetect"
	"senhub-agent.go/internal/agent/services/instanceid"
	"senhub-agent.go/internal/cliexit"

	agentCliArgs "senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/auto_update"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/data_store/agentmetrics"
	"senhub-agent.go/internal/agent/services/discover"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/services/sensor"
	"senhub-agent.go/internal/agent/services/statuschan"

	// Blank import: the strategy implementations register themselves with
	// the data store, so an agent that builds a data store must pull them
	// in. Importing them here rather than from the hub is what lets the
	// hub stay ignorant of its sinks (#288).
	_ "senhub-agent.go/internal/agent/services/data_store/strategyreg"
)

// Service is the lifecycle contract every agent service implements.
// Kept as an alias so callers outside this package keep reading
// agent.Service while there is exactly one definition of it.
type Service = lifecycle.Service

// Agent defines interface for main agent operations
type Agent interface {
	Start(ctx context.Context) error
	Shutdown(context.Context) error
}

// bootGuard is the part of the update rollback the agent drives at start.
type bootGuard interface {
	RolledBack() bool
	ConfirmWhenHealthy(ctx context.Context)
	StoppedCleanly()
}

type bootSlot struct {
	mu    sync.Mutex
	guard bootGuard
}

type agent struct {
	statusChan         *statuschan.Service
	supervisor         *lifecycle.Supervisor
	logger             *logger.Logger
	agentConfiguration configuration.AgentConfiguration
	localConfiguration *configuration.LocalConfiguration
	store              data_store.DataStore
	sensors            sensor.Sensor
	entityDetector     *entitydetect.Service
	updater            auto_update.AutoUpdate
	extensions         []Service
	removeLeftovers    func()
	// beginBoot counts this start against a pending update and may roll the
	// previous binary back. Nil when update rollback is not wired (tests).
	beginBoot func() bootGuard
	// boot holds the guard between Start and Shutdown so a clean stop can
	// un-count this boot. Nil when update rollback is not wired (tests).
	boot *bootSlot
	// exitFn is called by handleStartError with cliexit.Failure. It defaults to
	// os.Exit; tests inject a no-op to capture the call without aborting.
	exitFn func(int)
}

// NewAgent initializes a new agent using CLI arguments parsed from os.Args.
func NewAgent() Agent {
	args := agentCliArgs.MustParse()
	return NewAgentWithArgs(args)
}

// NewAgentWithArgs initializes a new agent with explicit CLI arguments.
//
// The bring-up wires the local configuration loader, the data store
// (which fans out to the configured strategies) and the sensor pool.
// Auto-update is enabled when the loaded configuration's auto_update
// block has Enabled = true.
func NewAgentWithArgs(args *agentCliArgs.ParsedArgs) Agent {
	logger := logger.NewLogger(args)
	logger.Debug().Any("args", args).Msg("Agent configuration")
	logger.Info().Msg("Initializing agent")

	localConfiguration := configuration.NewLocalConfiguration(args, logger)

	agentKey := localConfiguration.GetAgentKey()
	if agentKey == "" {
		// LocalConfiguration generates a UUID on first start; this
		// branch only fires if `agent run` is invoked before
		// `agent install` (so the configuration file does not yet
		// exist on disk). Downstream code expects a non-empty value
		// so we substitute a clearly recognisable placeholder.
		agentKey = "pending"
	}

	agentConfiguration := configuration.NewAgentConfigurationWithLocal(
		agentKey,
		localConfiguration,
		logger,
	)

	store := data_store.NewDataStore(
		agentConfiguration,
		localConfiguration,
		logger,
	)

	logRedactionWarnings := func() {
		for _, err := range localConfiguration.ApplyLogRedaction() {
			logger.Error().Err(err).Msg("Log masking rule skipped; the other rules still apply")
		}
	}
	logRedactionWarnings()
	agentstate.SetPEMOverflowHandler(func(probe, source string, records, bytes int) {
		logger.Warn().
			Str("probe", probe).
			Str("source", source).
			Int("masked_records", records).
			Int("masked_bytes", bytes).
			Msg("Private key block without END line: masking stopped at its bound, the following records of this source are no longer masked as key lines")
	})
	localConfiguration.OnConfigChanged(func(string) { logRedactionWarnings() })

	sensors := sensor.NewSensor(
		store.GetCallback(),
		localConfiguration,
		logger,
	)

	// Feed the "uncovered services" self-metric. The source scans listening
	// sockets and classifies them against the live applied configuration
	// (read through the provider, never a disk re-read), caching off the hot
	// path so each scrape stays non-blocking. See discover.UncoveredMetric.
	discoverCatalog := discover.CatalogFromRegistry()
	agentmetrics.SetUncoveredServicesSource(discover.NewUncoveredMetric(
		discover.ReadListeners,
		func() []discover.ProbeTarget {
			return discover.TargetsFromConfig(localConfiguration.GetConfiguration().Probes, discoverCatalog)
		},
		discoverCatalog,
		discover.CurrentLocalHost(),
		func(err error) {
			logger.Warn().Err(err).Msg("discover: listing services for the uncovered-services metric failed")
		},
	))

	// Entity detection is a producer, not an output: it feeds a fan-out
	// channel any output may subscribe to. Starting it here rather than
	// inside the OTLP strategy is what lets an agent configured for
	// another output produce entities at all (#932).
	entityDetector := entitydetect.New(
		entitydetect.Resolve(
			localConfiguration.GetEntitiesConfig(),
			localConfiguration.GetConfiguration().StorageConfig,
			configuration.AgentInstanceID(localConfiguration.GetAuthenticationKey()),
		).WithAgentGovernance(localConfiguration.GetGovernance()),
		logger,
	)

	// A re-key is announced once per state directory, not at every start.
	// Probes publish their first entity events as soon as they start, so the
	// marker store must be active before the supervisor starts any service.
	rekeyStateDir := instanceid.OwnStateDir()
	entity.EnableRekeyMarkers(rekeyStateDir, func(err error) {
		logger.Warn().Err(err).Str("state_dir", rekeyStateDir).
			Msg("cannot record that identity re-keys were announced; they will be announced again at the next start")
	})

	// Decide once per installation whether declared identity migrations may
	// be announced: they only make sense if this agent already emitted the
	// old keys, i.e. it was running before this version. On a fresh install
	// they would alias identities that never existed. Read before Write: the
	// instance id file existing now is what says this start is not the first.
	// Only a missing file says this is the first start: an unreadable one
	// still says an earlier agent ran here.
	_, statErr := os.Stat(filepath.Join(rekeyStateDir, instanceid.FileName))
	hadPrior := !errors.Is(statErr, fs.ErrNotExist)
	migrate, err := entity.DecideIdentityMigrations(rekeyStateDir, hadPrior)
	if err != nil {
		logger.Warn().Err(err).Str("state_dir", rekeyStateDir).
			Msg("cannot persist the identity migration decision; it applies to this process only")
	}
	decision := map[bool]string{true: "migrate", false: "fresh"}[migrate]
	logger.Info().Str("decision", decision).Msg("identity migration decision for this installation")

	// Another agent on this host reads this file to recognise this one as
	// the node it reports itself as, instead of minting a second.
	if key := localConfiguration.GetAuthenticationKey(); key != "" {
		dir := instanceid.OwnStateDir()
		if err := instanceid.Write(dir, configuration.AgentInstanceID(key), key); err != nil {
			logger.Warn().Err(err).Str("dir", dir).Msg("Could not publish the agent instance id for other agents on this host; they will describe this agent under a second identity")
		}

		// A clone of this machine keeps the agent key, and so this agent's
		// identity, on the original. Say so locally: metrics and entities
		// mix silently otherwise. Re-keying stays manual, since a legitimate
		// move of the hardware looks the same.
		hostAttrs, hostErr := common.GetHostResourceAttributes()
		if hostErr != nil {
			logger.Debug().Err(hostErr).Msg("Host id unavailable; identity copy check skipped")
		}
		hostID := hostAttrs["host.id"]
		status, prev, idErr := instanceid.CheckIdentity(dir, configuration.AgentInstanceID(key), hostID, time.Now())
		switch {
		case idErr != nil:
			logger.Warn().Err(idErr).Str("dir", dir).Msg("Could not check whether this agent's identity is already in use on another host")
		case status == instanceid.IdentityHostChanged:
			logger.Warn().
				Str("recorded_host_id", prev.HostID).
				Str("host_id", hostID).
				Time("recorded_at", prev.RecordedAt).
				Msg("This agent's configuration was copied from another machine: the same agent key, and so the same service.instance.id, is in use there. Run 'senhub-agent config regenerate-key' on the copy")
		case status == instanceid.IdentityRekeyed:
			logger.Info().Msg("Agent key changed since the last start; identity recorded again")
		}
	}

	// The console applies an output change on save, entities included:
	// follow the configuration rather than the state it had at start.
	localConfiguration.OnConfigChanged(func(string) {
		if err := entityDetector.Reconfigure(entitydetect.Resolve(
			localConfiguration.GetEntitiesConfig(),
			localConfiguration.GetConfiguration().StorageConfig,
			configuration.AgentInstanceID(localConfiguration.GetAuthenticationKey()),
		).WithAgentGovernance(localConfiguration.GetGovernance())); err != nil {
			logger.Warn().Err(err).Msg("Entity detection could not follow the configuration change")
		}
	})

	var updater auto_update.AutoUpdate
	autoUpdateConfig := localConfiguration.GetAutoUpdateConfig()
	// The service is always created: auto_update.enabled can be flipped at
	// runtime and every cycle re-reads the current setting, so gating
	// creation on the startup value would require a restart to take effect.
	if autoUpdateConfig.Enabled {
		logger.Info().Str("url", autoUpdateConfig.URL).Bool("enabled", autoUpdateConfig.Enabled).Msg("Auto-update enabled")
		// Fail loud, not silent: under the hardened non-root unit a
		// root-owned binary can never be replaced in place, so every
		// hourly cycle would fail at write time with a permission error
		// (#377). Surface one clear diagnostic at startup instead.
		if warn := auto_update.CheckBinaryReplaceable(); warn != "" {
			logger.Warn().Msg(warn)
		}
	} else {
		logger.Info().Msg("Auto-update disabled")
	}
	updater = auto_update.NewAutoUpdate(auto_update.AutoUpdateConfig{ConfigSource: localConfiguration, Logger: logger, DryRun: false, Edition: buildEdition()})

	extensions := extensionhost.Services(extensionhost.Deps{
		Logger:            logger,
		Config:            localConfiguration,
		Version:           agentCliArgs.Version,
		StartTime:         time.Now(),
		IsProbeRegistered: isProbeRegistered,
	})

	auto_update.RegisterPackageInstaller()

	return agent{
		statusChan:         statuschan.New(logger, localConfiguration.GetConfigPath(), agentCliArgs.Version, agentCliArgs.CommitHash),
		supervisor:         lifecycle.NewSupervisor(logger),
		entityDetector:     entityDetector,
		logger:             logger,
		agentConfiguration: agentConfiguration,
		localConfiguration: localConfiguration,
		store:              store,
		sensors:            sensors,
		updater:            updater,
		extensions:         extensions,
		removeLeftovers:    func() { auto_update.RemoveUpdateLeftovers(logger) },
		beginBoot:          func() bootGuard { return auto_update.BeginBoot(logger) },
		boot:               &bootSlot{},
		exitFn:             os.Exit,
	}
}

// services is the ordered service set. Start brings them up in this
// order and Shutdown tears them down in reverse, so producers (probes)
// stop before the consumer (data store) and the configuration provider
// outlives everything that reads it. The probes come last: a probe whose
// start is slow must not keep the status channel, the entity detector,
// or the updater from running, and those keep reporting while the
// probes stop.
func (a agent) services() []Service {
	servicesToStart := []Service{
		a.localConfiguration,
		a.store,
	}
	if a.statusChan != nil {
		servicesToStart = append(servicesToStart, a.statusChan)
	}
	if a.entityDetector != nil {
		servicesToStart = append(servicesToStart, a.entityDetector)
	}
	// The extensions come before the updater: the OpAMP extension restores
	// a stored Fleet pause when it starts, and the updater checks at once.
	// An extension must therefore not need the updater running in its Start.
	servicesToStart = append(servicesToStart, a.extensions...)
	if a.updater != nil {
		a.logger.Info().Msg("Adding auto-updater to services")
		servicesToStart = append(servicesToStart, a.updater)
	}
	return append(servicesToStart, a.sensors)
}

// StopBudget is the wall-clock the caller must allow for Shutdown: the
// sum of the services' own budgets, since they stop one after the other.
func (a agent) StopBudget() time.Duration {
	return lifecycle.TotalStopBudget(a.services()...)
}

// cleanUpPreviousUpdate runs whether or not auto-update is enabled: a manual
// "update" leaves the same files behind.
func (a agent) cleanUpPreviousUpdate() {
	if a.removeLeftovers != nil {
		a.removeLeftovers()
	}
}

func (a agent) Start(ctx context.Context) error {
	var guard bootGuard
	if a.beginBoot != nil {
		guard = a.beginBoot()
	}
	if guard != nil && guard.RolledBack() {
		// The previous binary is back in place; exit non-zero so the service
		// manager starts it rather than this one.
		if a.exitFn != nil {
			a.exitFn(cliexit.Failure)
		} else {
			os.Exit(cliexit.Failure)
		}
		return nil
	}

	if a.boot != nil {
		a.boot.mu.Lock()
		a.boot.guard = guard
		a.boot.mu.Unlock()
	}

	a.cleanUpPreviousUpdate()

	if errors := a.supervisor.Start(ctx, a.services()...); len(errors) > 0 {
		a.handleStartError()
	}
	if guard != nil {
		guard.ConfirmWhenHealthy(ctx)
	}

	// Passive version check (non-blocking, log only). The auto-updater
	// (when wired) performs the active upgrade; this only logs the
	// drift between the embedded build tag and the latest release.
	a.checkForNewVersionAtStartup()

	return nil
}

// startupVersionCheckWanted reports whether the startup version check
// should run: only when automatic updates are on, either by a server
// directive in force or, without one, in the local configuration.
func startupVersionCheckWanted(fileEnabled bool, d *auto_update.Directive) bool {
	if d != nil {
		return d.Auto
	}
	return fileEnabled
}

// checkForNewVersionAtStartup logs if a newer release is available on
// the configured update URL. Diagnostic only — the active upgrade is
// driven by the auto-updater service. Skipped when automatic updates
// are off; `senhub-agent update --list` checks by hand.
func (a agent) checkForNewVersionAtStartup() {
	var fileEnabled bool
	if a.localConfiguration != nil {
		fileEnabled = a.localConfiguration.GetAutoUpdateConfig().Enabled
	}
	if !startupVersionCheckWanted(fileEnabled, auto_update.CurrentDirective()) {
		a.logger.Debug().Msg("Version check at start skipped: automatic updates are off")
		return
	}
	if a.updater == nil {
		// No updater configured — instantiate a one-shot dry-run
		// checker so we can still log drift.
		updater := auto_update.NewAutoUpdate(auto_update.AutoUpdateConfig{
			Logger:  a.logger,
			DryRun:  true,
			Edition: buildEdition(),
		})
		a.doVersionCheck(updater)
		return
	}
	a.doVersionCheck(a.updater)
}

func isProbeRegistered(probeType string) bool {
	_, ok := probes.LookupProbeConstructor(probeType)
	return ok
}

// buildEdition names the edition of this build from the probes it carries.
func buildEdition() string {
	return extensionhost.Edition(isProbeRegistered)
}

func (a agent) doVersionCheck(updater auto_update.AutoUpdate) {
	includeBeta := false
	if a.localConfiguration != nil {
		includeBeta = a.localConfiguration.GetAutoUpdateConfig().IncludeBeta
	}

	newer, err := updater.CheckForNewVersion(includeBeta)
	if err != nil {
		a.logger.Debug().Err(err).Msg("Version check failed (non-critical)")
		return
	}
	if newer != nil {
		a.logger.Warn().
			Str("current", agentCliArgs.Version).
			Str("available", newer.Version).
			Msg("A newer version is available. Run 'senhub-agent update --list' to see all versions.")
	} else {
		a.logger.Info().
			Str("version", agentCliArgs.Version).
			Msg("Agent is up to date")
	}
}

func (a agent) Shutdown(ctx context.Context) error {
	errs := a.supervisor.Shutdown(ctx)
	if a.boot != nil {
		a.boot.mu.Lock()
		guard := a.boot.guard
		a.boot.mu.Unlock()
		if guard != nil {
			guard.StoppedCleanly()
		}
	}
	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}

func (a agent) handleStartError() {
	// Exit non-zero so the service manager (systemd, SCM) knows the
	// start failed and does not re-fork indefinitely on a permanent
	// config error. Sending SIGINT to self exits 0 on Linux, which
	// defeats Restart=always and StartLimitBurst protection.
	a.logger.Error().Msg("One or more services failed to start; exiting with error")
	if a.exitFn != nil {
		a.exitFn(cliexit.Failure)
	} else {
		os.Exit(cliexit.Failure)
	}
}
