//senhub-agent/internal/agent/services/data_store/data_store.go

// Package data_store implements configurable data routing system
// Responsibilities:
// - Routes datapoints to appropriate strategies
// - Manages strategy lifecycle (creation/destruction)
// - Handles hot configuration updates
package data_store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/datasample"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
	"sort"
	"strings"
)

// Data store is responsible for storing and synchronizing data to the server.

type AddCallback func([]datapoint.DataPoint, StrategyRouter) error

// SyncStrategy defines the interface for implementing different data synchronization backends.
// Each strategy must handle its own data buffering and synchronization logic.
type SyncStrategy interface {
	// GetStrategyName returns the unique identifier of the strategy
	GetStrategyName() string

	// GetStrategyParams returns the current configuration parameters
	GetStrategyParams() map[string]interface{}

	// ValidateConfigParams verifies if provided configuration is valid
	ValidateConfigParams(configuration.StorageConfigParams) error

	// Start initiates the strategy's background processes. They run
	// until ctx is cancelled or Shutdown is called; a strategy never
	// stops itself (#285).
	Start(ctx context.Context) error

	// AddDataPoints queues data points for synchronization
	AddDataPoints([]datapoint.DataPoint) error

	// Shutdown gracefully stops the strategy
	Shutdown(context.Context) error
}

// DataStore coordinates data collection and routing between probes and sync strategies
type DataStore interface {
	lifecycle.Service
	GetCallback() AddCallback
}

type dataStore struct {
	// strategies holds an immutable snapshot of the active strategy
	// set. Probe goroutines Load() it on every datapoint callback;
	// the config watcher builds a NEW slice and Store()s it — readers
	// never observe a partially rebuilt list (#260).
	strategies atomic.Pointer[[]SyncStrategy]
	// refreshMu serializes configuration refreshes (single writer). It
	// also guards runCtx and replacedThisRefresh.
	refreshMu sync.Mutex
	// runCtx is the lifecycle context the store was started with — the
	// cancellation root every strategy inherits, including the ones a
	// config reload creates after Start returned.
	runCtx context.Context
	// replacedThisRefresh collects the instances retrieveOrCreate already
	// shut down as replaced during the current refresh. The cleanup loop
	// re-Shutdowns them (idempotent) but must not log them as if a live
	// strategy were being removed: both lines carry the same strategy
	// NAME, so an operator reading the journal saw the replacement start
	// and be "removed" in the same millisecond (#827). Guarded by
	// refreshMu, like every field it touches.
	replacedThisRefresh map[SyncStrategy]bool
	// runningProbes is the set of enabled probe names seen by the last
	// refresh, case-folded. Guarded by refreshMu. Nil until the first
	// refresh, so nothing is retired at start-up.
	runningProbes       map[string]bool
	logger              *logger.ModuleLogger
	configProvider      configuration.ConfigurationProvider
	agentConfig         configuration.AgentConfiguration
	transformerRegistry *transformers.TransformerRegistry
	// transformerFallbackWarned memoizes probe types already warned
	// about a missing transformer YAML, so the warning fires once per
	// probe type instead of once per datapoint per cycle. Same
	// warn-once pattern as prometheusWarnedMetrics in the http strategy.
	transformerFallbackWarned sync.Map
}

// activeStrategies returns the current immutable strategy snapshot.
func (d *dataStore) activeStrategies() []SyncStrategy {
	if p := d.strategies.Load(); p != nil {
		return *p
	}
	return nil
}

func NewDataStore(
	agentConfig configuration.AgentConfiguration,
	configProvider configuration.ConfigurationProvider,
	baseLogger *logger.Logger,
) DataStore {
	// Create module-specific logger for data store
	moduleLogger := logger.NewModuleLogger(baseLogger, "data_store")
	moduleLogger.Debug().Msg("Creating new DataStore instance")

	ds := &dataStore{
		logger:              moduleLogger,
		configProvider:      configProvider,
		agentConfig:         agentConfig,
		transformerRegistry: transformers.SharedRegistry(baseLogger),
	}
	empty := make([]SyncStrategy, 0)
	ds.strategies.Store(&empty)
	datasample.Default().SetOtelNamer(ds.sampleOtelName)
	moduleLogger.Debug().Msg("DataStore instance created successfully")
	return ds
}

func (d *dataStore) GetName() string {
	return "DataStore"
}

// Helper functions for logging

// getTagValue retrieves a tag value by key
func getTagValue(tags []tags.Tag, key string) string {
	for _, tag := range tags {
		if tag.Key == key {
			return tag.Value
		}
	}
	return ""
}

// min returns the smaller of two integers
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// truncateString truncates a string to the given maximum length
func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// enrichWithConfiguredTags overlays the agent-level global_tags and each
// probe instance's operator tags (its governance attributes, then its
// custom_tags) onto every datapoint, in one place for all sinks. Priority
// on a key conflict is custom_tags > governance > global_tags > built-in
// (the tags the probe already emitted). Per-probe tags are matched to a
// datapoint by its probe_name tag. No-op (and no allocation) when nothing
// is configured.
func (d *dataStore) enrichWithConfiguredTags(data []datapoint.DataPoint) []datapoint.DataPoint {
	cfg := d.configProvider.GetConfiguration()
	global := tags.MapToTags(cfg.Agent.GlobalTags)

	var customByProbe map[string][]tags.Tag
	for _, p := range cfg.Probes {
		operator, err := operatorTagsForProbe(p)
		if err != nil {
			d.logger.Warn().Err(err).Msg("governance block ignored on datapoints")
			continue
		}
		if len(operator) == 0 {
			continue
		}
		if customByProbe == nil {
			customByProbe = make(map[string][]tags.Tag)
		}
		customByProbe[p.Name] = tags.MapToTags(operator)
	}

	if len(global) == 0 && customByProbe == nil {
		return data
	}

	for i := range data {
		custom := customByProbe[getTagValue(data[i].Tags, "probe_name")]
		if len(global) == 0 && len(custom) == 0 {
			continue
		}
		data[i].Tags = tags.MergeTags(data[i].Tags, global, custom)
	}
	return data
}

// sampleOtelName is the OTel name the definition of probeType gives metric, "" when it declares none or skips it.
func (d *dataStore) sampleOtelName(probeType, metric string) string {
	def := d.transformerRegistry.GetProbeDefinition(probeType)
	if def == nil {
		return ""
	}
	for _, metricDefinition := range def.Metrics {
		if metricDefinition.Name != metric {
			continue
		}
		if metricDefinition.Otel == nil || metricDefinition.Otel.Skip {
			return ""
		}
		return metricDefinition.Otel.Name
	}
	return ""
}

// routesTo reports whether a batch for targets goes to strategy.
func routesTo(strategy SyncStrategy, targets []string) bool {
	for _, target := range targets {
		if target == strategy.GetStrategyName() {
			return true
		}
	}
	return consumesOtelMetrics(strategy) && targetsStrategy(targets, "otlp")
}

func (d *dataStore) GetCallback() AddCallback {
	d.logger.Debug().Msg("GetCallback called")
	return func(data []datapoint.DataPoint, probe StrategyRouter) error {
		d.logger.Debug().Int("datapoints_count", len(data)).Msg("Callback called")

		strategies := d.activeStrategies()
		if len(strategies) == 0 {
			d.logger.Warn().Msg("No strategies configured in datastore")
			return nil
		}

		// Apply unit corrections to all datapoints before routing to strategies
		correctedData := d.applyUnitCorrections(data)
		if len(correctedData) != len(data) {
			d.logger.Debug().
				Int("original_count", len(data)).
				Int("corrected_count", len(correctedData)).
				Msg("Unit corrections applied to datapoints")
		}

		// Apply configured tags uniformly before routing to any sink:
		// agent global_tags + per-probe custom_tags, priority
		// custom_tags > global_tags > built-in probe tags.
		correctedData = d.enrichWithConfiguredTags(correctedData)

		targetStrategies := probe.GetTargetStrategies()
		d.logger.Debug().
			Strs("target_strategies", targetStrategies).
			Msg("Target strategies")

		routed := make([]string, 0, len(strategies))
		for _, strategy := range strategies {
			if routesTo(strategy, targetStrategies) {
				routed = append(routed, strategy.GetStrategyName())
			}
		}
		datasample.Default().Record(correctedData, routed)

		for _, strategy := range strategies {
			if !routesTo(strategy, targetStrategies) {
				// Skip strategies that are not in the target list
				d.logger.Debug().
					Str("strategy", strategy.GetStrategyName()).
					Msg("Skipping strategy")
				continue
			}

			d.logger.Debug().
				Str("strategy", strategy.GetStrategyName()).
				Int("datapoints_count", len(correctedData)).
				Msg("Sending data to strategy")

			if sink, ok := strategy.(ProbeCadenceSink); ok {
				if pc, ok := probe.(probeCadence); ok {
					sink.NoteProbeCadence(pc.GetName(), pc.GetInterval())
				}
			}

			// Log the first few events for debugging
			if strategy.GetStrategyName() == "event" && len(correctedData) > 0 {
				for i := 0; i < min(3, len(correctedData)); i++ {
					d.logger.Debug().
						Int("event_index", i).
						Str("event_source", getTagValue(correctedData[i].Tags, "event_source")).
						Str("event_id", getTagValue(correctedData[i].Tags, "event_id")).
						Str("message", truncateString(getTagValue(correctedData[i].Tags, "message"), 100)).
						Msg("EVENT DETAIL - About to send to strategy")
				}
			}

			if err := strategy.AddDataPoints(correctedData); err != nil {
				d.logger.Error().
					Err(err).
					Str("strategy", strategy.GetStrategyName()).
					Msg("Error adding data points to strategy")
			} else {
				d.logger.Debug().
					Str("strategy", strategy.GetStrategyName()).
					Int("count", len(correctedData)).
					Msg("Successfully sent datapoints to strategy")
			}
		}
		return nil
	}
}

// StopBudget gives the strategies longer than the default: the senhub
// and otlp sinks flush a buffer over the network on shutdown, and a
// timed-out flush is a batch of metrics silently lost. The flush itself
// is capped lower (the otlp strategy's exporterShutdownBudget), so the
// whole agent stops under the ten seconds a container runtime allows.
func (d *dataStore) StopBudget() time.Duration { return 7 * time.Second }

func (d *dataStore) Start(ctx context.Context) error {
	d.logger.Debug().Msg("Starting DataStore service")

	d.refreshMu.Lock()
	d.runCtx = ctx
	d.refreshMu.Unlock()

	d.OnConfigRefreshed("initial")

	if err := d.refuseToRunBlind(); err != nil {
		return err
	}

	d.configProvider.OnConfigChanged(d.OnConfigRefreshed)
	return nil
}

// refuseToRunBlind stops an agent that would look healthy while doing
// nothing useful. Two cases, both settled at start because neither is
// transient: every output refused, so nothing leaves the host at all;
// or an output that serves a poller could not take its socket, which no
// retry will fix and which, for the HTTP output, also takes away the
// console that would have said so.
func (d *dataStore) refuseToRunBlind() error {
	configured := d.configProvider.GetConfiguration().StorageConfig
	if len(configured) == 0 {
		return nil
	}
	failures := agentstate.GetStrategyFailures()
	running := map[string]bool{}
	for _, s := range d.activeStrategies() {
		running[s.GetStrategyName()] = true
	}

	var blocked []string
	for _, sc := range configured {
		if running[sc.Name] {
			continue
		}
		out, known := outputspec.For(sc.Name)
		if !known || out.Mode != outputspec.ModePull {
			continue
		}
		reason := "did not start"
		if f, ok := failures[sc.Name]; ok {
			reason = f.Detail
			if reason == "" {
				reason = f.Reason
			}
		}
		blocked = append(blocked, sc.Name+": "+reason)
	}
	if len(blocked) > 0 {
		sort.Strings(blocked)
		return fmt.Errorf("an output that a poller reads could not start, and no retry will take the address it was refused: %s", strings.Join(blocked, "; "))
	}

	if len(running) == 0 {
		reasons := make([]string, 0, len(configured))
		for name, failure := range failures {
			reasons = append(reasons, name+": "+failure.Reason)
		}
		sort.Strings(reasons)
		return fmt.Errorf("no output could be started, so nothing would leave this host: %s", strings.Join(reasons, "; "))
	}
	return nil
}

func (d *dataStore) Shutdown(ctx context.Context) error {
	errs := []error{}
	for _, strategy := range d.activeStrategies() {
		err := strategy.Shutdown(ctx)
		if err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("errors shutting down strategies: %w", errors.Join(errs...))
	}
	return nil
}

func (d *dataStore) GenerateStrategyId(strategyName string, params configuration.StorageConfigParams) string {
	// Convert map[interface{}]interface{} to map[string]interface{} if needed
	fixedParams := d.convertMapTypes(params)

	paramsBytes, err := json.Marshal(fixedParams)
	if err != nil {
		d.logger.Error().
			Err(err).
			Str("strategy", strategyName).
			Any("params", configuration.SanitizeOutputParamsForLog(strategyName, params)).
			Msg("marshaling error: failed to marshal strategy parameters - using empty config")
		paramsBytes = []byte("{}")
	}
	if len(params) == 0 {
		paramsBytes = []byte("{}")
	}

	input := fmt.Sprintf("%s-%s", strategyName, string(paramsBytes))
	hash := sha256.New()
	hash.Write([]byte(input))
	return hex.EncodeToString(hash.Sum(nil))
}

// convertMapTypes recursively converts map[interface{}]interface{} to map[string]interface{}
// This fixes YAML parsing issues where Go unmarshals maps with interface{} keys
func (d *dataStore) convertMapTypes(input interface{}) interface{} {
	switch v := input.(type) {
	case map[interface{}]interface{}:
		result := make(map[string]interface{})
		for key, value := range v {
			if keyStr, ok := key.(string); ok {
				result[keyStr] = d.convertMapTypes(value)
			}
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{})
		for key, value := range v {
			result[key] = d.convertMapTypes(value)
		}
		return result
	case []interface{}:
		result := make([]interface{}, len(v))
		for i, item := range v {
			result[i] = d.convertMapTypes(item)
		}
		return result
	default:
		return v
	}
}

// OnConfigRefreshed updates strategy configurations based on remote changes.
// It ensures smooth transition between configurations by:
//   - Preserving existing strategy instances when possible
//   - Validating new configurations before applying
//   - Cleaning up unused strategies
func (d *dataStore) OnConfigRefreshed(reason string) {
	d.logger.Debug().Str("reason", reason).Msg("OnConfigRefreshed called")

	d.refreshMu.Lock()
	defer d.refreshMu.Unlock()

	previous := d.activeStrategies()
	newStrategies := make(map[string]SyncStrategy)
	d.replacedThisRefresh = make(map[SyncStrategy]bool)

	storageConfigs := d.configProvider.GetConfiguration().StorageConfig
	configuredNames := make([]string, 0, len(storageConfigs))
	for _, sc := range storageConfigs {
		configuredNames = append(configuredNames, sc.Name)
	}
	// A strategy the operator deleted outright must stop being reported
	// as failing; only the ones still in the configuration can fail.
	agentstate.PruneStrategyFailures(configuredNames)
	agentstate.PruneExportActivity(configuredNames)

	for _, storageConfig := range storageConfigs {
		strategy := d.retrieveOrCreate(storageConfig)
		if strategy == nil {
			continue
		}
		name := strategy.GetStrategyName()
		if existing, ok := newStrategies[name]; ok {
			// Duplicate strategy name in one refresh — e.g. two identically
			// named blocks in a legacy monolithic `storage:` list (the .d
			// loader dedups; the monolithic list does not). The extra
			// instance was already created and Started, and since it is
			// neither the kept one nor in `previous`, the cleanup loop below
			// would never shut it down: it leaks its goroutines and, for a
			// bus-consuming strategy like `event`, its live log subscription
			// double-delivers every record. Shut the extra down; keep the
			// first (m11).
			if existing != strategy {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				if err := strategy.Shutdown(ctx); err != nil {
					d.logger.Error().Err(err).Str("strategy", name).Msg("Failed to shut down duplicate strategy")
				}
				cancel()
			}
			d.logger.Warn().Str("strategy", name).Msg("Duplicate strategy name in configuration; keeping the first, ignoring the extra")
			continue
		}
		newStrategies[name] = strategy
		d.logger.Debug().Str("strategy", name).Msg("Strategy active")
	}

	next := make([]SyncStrategy, 0, len(newStrategies))
	kept := make(map[SyncStrategy]bool, len(newStrategies))
	for _, strategy := range newStrategies {
		next = append(next, strategy)
		kept[strategy] = true
	}
	d.strategies.Store(&next)
	d.retireRemovedProbes(next)

	// Shut down strategies dropped or replaced by this refresh —
	// otherwise their listener ports, gRPC connections and scheduler
	// goroutines leak (and a recreated HTTP strategy fails to bind).
	for _, old := range previous {
		if kept[old] {
			continue
		}
		if d.replacedThisRefresh[old] {
			// Already stopped above, when its replacement was created.
			// Shutdown is idempotent, so this second call is a no-op; log
			// it at debug so the journal does not read as "the strategy
			// that just started was removed" (#827).
			d.logger.Debug().
				Str("strategy", old.GetStrategyName()).
				Msg("Replaced strategy instance already shut down; cleanup pass is a no-op")
		} else {
			d.logger.Info().
				Str("strategy", old.GetStrategyName()).
				Msg("Shutting down strategy removed by config refresh")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := old.Shutdown(ctx); err != nil {
			d.logger.Error().
				Err(err).
				Str("strategy", old.GetStrategyName()).
				Msg("Failed to shut down removed strategy")
		}
		cancel()
	}

	// Publish the correlation context for the log/trace rails so operator
	// custom_tags + global_tags reach logs the same way they reach metrics
	// — logs never pass through this router, so without this they would
	// miss the per-probe tags entirely (#294).
	d.publishSignalContext()
}

// retireRemovedProbes tells the outputs that keep per-probe state which
// probes stopped running with this refresh: removed from the
// configuration, renamed or disabled. A probe whose parameters changed
// keeps its name and is not retired; it restarts and overwrites its
// values. The caller holds refreshMu.
func (d *dataStore) retireRemovedProbes(strategies []SyncStrategy) {
	current := make(map[string]bool)
	for _, p := range d.configProvider.GetConfiguration().Probes {
		if p.IsEnabled() {
			current[strings.ToLower(p.Name)] = true
		}
	}
	previous := d.runningProbes
	d.runningProbes = current

	var retired []string
	for name := range previous {
		if !current[name] {
			retired = append(retired, name)
		}
	}
	if len(retired) == 0 {
		return
	}
	sort.Strings(retired)
	datasample.Default().Forget(retired)
	d.logger.Info().Strs("probes", retired).Msg("Dropping the last values of probes no longer running")
	for _, strategy := range strategies {
		if sink, ok := strategy.(ProbeRetireSink); ok {
			sink.ForgetProbes(retired)
		}
	}
}

// publishSignalContext snapshots the agent's global_tags and per-probe
// operator tags (governance attributes, then custom_tags) into agentstate
// so the log rail can stamp them for cross-signal correlation. Rebuilt on every config refresh; the maps are
// plain string maps so agentstate stays free of configuration types.
func (d *dataStore) publishSignalContext() {
	cfg := d.configProvider.GetConfiguration()

	var customByProbe map[string]map[string]string
	var redactOff map[string]struct{}
	for _, p := range cfg.Probes {
		if p.LogRedact != nil && !*p.LogRedact {
			if redactOff == nil {
				redactOff = make(map[string]struct{})
			}
			redactOff[p.Name] = struct{}{}
		}
		operator, err := operatorTagsForProbe(p)
		if err != nil {
			d.logger.Warn().Err(err).Msg("governance block ignored on log records")
			continue
		}
		if len(operator) == 0 {
			continue
		}
		if customByProbe == nil {
			customByProbe = make(map[string]map[string]string, len(cfg.Probes))
		}
		customByProbe[p.Name] = operator
	}

	var global map[string]string
	if len(cfg.Agent.GlobalTags) > 0 {
		global = make(map[string]string, len(cfg.Agent.GlobalTags))
		for k, v := range cfg.Agent.GlobalTags {
			global[k] = v
		}
	}

	agentstate.SetSignalContext(&agentstate.SignalContext{
		CustomTagsByProbe: customByProbe,
		GlobalTags:        global,

		LogRedactOffProbes: redactOff,
	})
}

func (d *dataStore) retrieveOrCreate(strategyConfig configuration.StorageConfig) SyncStrategy {
	d.logger.Debug().
		Str("strategy", strategyConfig.Name).
		Msg("retrieveOrCreate called")

	searchStrategyId := d.GenerateStrategyId(strategyConfig.Name, strategyConfig.Params)

	// replaced holds the same-named strategy this refresh is about to recreate
	// (it could not be live-updated). It MUST be shut down before its
	// replacement starts: strategies that own process-global state — the OTLP
	// strategy registers its entity sources and runs the single entity detector
	// through the package-global registry/channel — would otherwise overlap a
	// stale producer with the fresh one, duplicating heartbeats and leaving the
	// old detector polling sources the new instance already owns (#495).
	var replaced SyncStrategy

	// Search for existing strategy with the same name
	for _, strategy := range d.activeStrategies() {
		if strategy.GetStrategyName() == strategyConfig.Name {
			// Strategy of same type found, check if parameters have changed
			strategyId := d.GenerateStrategyId(strategy.GetStrategyName(), strategy.GetStrategyParams())
			if strategyId == searchStrategyId {
				d.logger.Debug().Msg("Found existing strategy with same configuration")
				return strategy
			} else {
				// Same name but different parameters - try to update
				d.logger.Info().
					Any("old_params", configuration.SanitizeOutputParamsForLog(strategy.GetStrategyName(), strategy.GetStrategyParams())).
					Any("new_params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
					Msg("Strategy configuration changed, attempting update")

				// Try to update the strategy if it supports live updates
				if updatable, ok := strategy.(LiveUpdatable); ok {
					if err := updatable.UpdateConfiguration(strategyConfig.Params); err != nil {
						d.logger.Warn().
							Err(err).
							Msg("Failed to update strategy configuration, will recreate")
						// If update fails, continue to create a new strategy
						replaced = strategy
						break
					} else {
						d.logger.Info().Msg("Strategy configuration updated successfully")
						return strategy
					}
				} else {
					d.logger.Debug().Msg("Strategy does not support live updates, will recreate")
					// Strategy does not support live updates, continue to recreate
					replaced = strategy
					break
				}
			}
		}
	}

	// Build and validate the replacement BEFORE touching the running
	// instance. A configuration that cannot be used (a key file the service
	// cannot read, a malformed value) used to stop the working output first
	// and then fail, leaving the agent with no output of that type until a
	// restart. Construction is side-effect free: every strategy takes its
	// ports, subscriptions and goroutines in Start.
	strategy, refusal := d.buildStrategy(strategyConfig)
	if strategy == nil {
		if replaced != nil {
			d.logger.Error().
				Str("strategy", strategyConfig.Name).
				Str("reason", refusal).
				Msg("New configuration refused; the output keeps running with its previous configuration")
			return replaced
		}
		return nil
	}

	// Tear the old instance down before the replacement starts so a strategy
	// owning process-global state hands it off cleanly rather than overlapping
	// (#495). Shutdown is idempotent, so the post-refresh cleanup in
	// OnConfigRefreshed re-calling it is a no-op.
	if replaced != nil {
		if d.replacedThisRefresh != nil {
			d.replacedThisRefresh[replaced] = true
		}
		d.logger.Info().
			Str("strategy", replaced.GetStrategyName()).
			Msg("Shutting down replaced strategy before starting its replacement")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if err := replaced.Shutdown(ctx); err != nil {
			d.logger.Error().
				Err(err).
				Str("strategy", replaced.GetStrategyName()).
				Msg("Failed to shut down replaced strategy")
		}
		cancel()
	}

	// runCtx is read under refreshMu, which every caller of this
	// function already holds. A nil means the store was never Started
	// (config-show, tests): the strategy still stops via Shutdown, it
	// just has no external cancellation.
	runCtx := d.runCtx
	if runCtx == nil {
		runCtx = context.Background()
	}

	if err := strategy.Start(runCtx); err != nil {
		d.logger.Error().
			Err(err).
			Msg("Failed to start strategy")
		agentstate.RecordStrategyFailure(strategyConfig.Name, agentstate.StrategyFailureStart, err.Error())
		return nil
	}

	// Running: drop any failure recorded by an earlier attempt, so a
	// fixed configuration stops alerting on the next refresh without an
	// agent restart.
	agentstate.ClearStrategyFailure(strategyConfig.Name)
	d.logger.Debug().Msg("Strategy created successfully")
	return strategy
}

// buildStrategy constructs and validates a strategy without starting it.
// On refusal it records the failure for the console and returns the reason.
func (d *dataStore) buildStrategy(strategyConfig configuration.StorageConfig) (SyncStrategy, string) {
	d.logger.Debug().
		Any("params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
		Msg("Creating new strategy")

	factory, known := lookupStrategyFactory(strategyConfig.Name)
	if !known {
		d.logger.Error().
			Str("strategy", strategyConfig.Name).
			Strs("available", RegisteredStrategyNames()).
			Any("params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
			Msg("Unknown strategy")
		agentstate.RecordStrategyFailure(strategyConfig.Name, agentstate.StrategyFailureUnknownType, "no strategy of this type is compiled into this build")
		return nil, "no strategy of this type is compiled into this build"
	}

	strategy, err := factory(strategyConfig.Params, StrategyDeps{
		AgentConfig: d.agentConfig,
		Logger:      d.logger.Logger,
		Registry:    d.transformerRegistry,
	})
	if err != nil {
		d.logger.Error().
			Err(err).
			Str("strategy", strategyConfig.Name).
			Any("params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
			Msg("Invalid strategy configuration, strategy skipped")
		agentstate.RecordStrategyFailure(strategyConfig.Name, agentstate.StrategyFailureInvalidConfig, err.Error())
		return nil, err.Error()
	}

	if strategy == nil {
		d.logger.Error().
			Any("params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
			Msg("Failed to create strategy")
		agentstate.RecordStrategyFailure(strategyConfig.Name, agentstate.StrategyFailureCreate, "strategy constructor returned nothing")
		return nil, "strategy constructor returned nothing"
	}

	if err := strategy.ValidateConfigParams(strategyConfig.Params); err != nil {
		d.logger.Error().
			Any("params", configuration.SanitizeOutputParamsForLog(strategyConfig.Name, strategyConfig.Params)).
			Err(err).
			Msg("Invalid strategy configuration")
		agentstate.RecordStrategyFailure(strategyConfig.Name, agentstate.StrategyFailureInvalidConfig, err.Error())
		return nil, err.Error()
	}
	return strategy, ""
}

// applyUnitCorrections applies unit corrections to datapoints for consistent metrics across all strategies
func (d *dataStore) applyUnitCorrections(datapoints []datapoint.DataPoint) []datapoint.DataPoint {
	if len(datapoints) == 0 {
		return datapoints
	}

	correctedDatapoints := make([]datapoint.DataPoint, len(datapoints))
	correctionCount := 0

	for i, dp := range datapoints {
		// Convert tags from []tags.Tag to map[string]string for transformer
		tagMap := make(map[string]string)
		for _, tag := range dp.Tags {
			tagMap[tag.Key] = tag.Value
		}

		// Get probe name and type from tags to load appropriate transformer
		probeName := tagMap["probe_name"]
		probeType := tagMap["probe_type"]
		if probeName == "" {
			// If no probe_name, copy datapoint as-is
			correctedDatapoints[i] = dp
			continue
		}

		// Fallback: if probe_type is missing, use probe_name (backward compatibility)
		if probeType == "" {
			probeType = probeName
		}

		// Load transformer for this probe
		// IMPORTANT: Use probeType (technical identifier) NOT probeName (display name)
		// This ensures multiple probes of the same type share transformer definitions
		transformer, err := d.transformerRegistry.LoadTransformer(probeType, "friendly")
		if err != nil {
			d.logger.Debug().
				Err(err).
				Str("probe_name", probeName).
				Str("probe_type", probeType).
				Msg("No transformer available for unit correction")
			d.noteTransformerFallback(probeName, probeType, tagMap)
			correctedDatapoints[i] = dp
			continue
		}

		// Try to apply unit corrections if transformer supports them
		correctedValue := dp.Value
		if defTransformer, ok := transformer.(interface {
			ApplyUnitCorrection(string, float64, map[string]string) (float64, bool)
		}); ok {
			originalFloat64 := dp.Value
			if newValue, applied := defTransformer.ApplyUnitCorrection(dp.Name, originalFloat64, tagMap); applied {
				correctedValue = newValue
				correctionCount++

				// Debug, not Info, and without a derived ratio: a unit
				// correction is a permanent property of the probe's
				// definition, not an event. At Info this printed a
				// five-field line for EVERY corrected datapoint of every
				// cycle, burying the journal under a restatement of the
				// YAML (#295). The factor is the two values divided,
				// which a reader can do and a disabled log line should
				// not compute.
				d.logger.Debug().
					Str("metric", dp.Name).
					Str("probe", probeName).
					Float64("original_value", originalFloat64).
					Float64("corrected_value", newValue).
					Msg("Unit correction applied")
			}
		} else {
			// Only the legacy fallback transformer (created when a probe
			// has no YAML definition) lacks ApplyUnitCorrection: the
			// datapoint ships with no unit injection and no corrections.
			// Make that visible instead of silently degrading.
			d.noteTransformerFallback(probeName, probeType, tagMap)
		}

		// Inject the unit tag from the YAML definition when the probe
		// didn't add one. Producers (cpu, memory, …) emit raw DataPoints
		// without a unit tag and rely on the YAML to declare it; without
		// the tag, downstream strategies that consume DataPoints directly
		// (OTLP push, future Zabbix, …) cannot trigger unit-based
		// conversions in otelmapper.Resolve (% → ratio, MB → bytes, …)
		// and emit wrong absolute values.
		//
		// Done once here, in the data_store, so every strategy receives
		// a fully-tagged datapoint. Single source of truth: the YAML.
		enrichedTags := dp.Tags
		if _, hasUnit := tagMap["unit"]; !hasUnit {
			if unitProvider, ok := transformer.(interface {
				GetUnit(metricName string) string
			}); ok {
				if u := unitProvider.GetUnit(dp.Name); u != "" {
					enrichedTags = append([]tags.Tag{}, dp.Tags...)
					enrichedTags = append(enrichedTags, tags.Tag{Key: "unit", Value: u})
				}
			}
		}

		// Create corrected datapoint
		correctedDatapoints[i] = datapoint.DataPoint{
			Name:        dp.Name,
			Value:       correctedValue,
			Timestamp:   dp.Timestamp,
			Tags:        enrichedTags,
			Histogram:   dp.Histogram,
			Description: dp.Description,
		}
	}

	if correctionCount > 0 {
		// Also Debug: on a host whose definitions declare corrections this
		// fires on every collection cycle, forever, saying nothing that
		// changed.
		d.logger.Debug().
			Int("total_datapoints", len(datapoints)).
			Int("corrections_applied", correctionCount).
			Msg("Unit corrections applied to batch")
	}

	return correctedDatapoints
}

// noteTransformerFallback surfaces a probe shipping datapoints without a
// transformer YAML definition: it bumps the lifetime
// senhub.agent.transformer.fallback counter on every affected datapoint
// and logs a Warn once per probe type — symmetric with the OTel path,
// which warns once per metric when no OTel mapping exists.
//
// Datapoints that carry no definition by design are exempt: OTLP-ingested
// metrics (metric_type=otlp_ingest) and typed pass-through metrics
// (otel_type tag) are already OTel-shaped and never had a YAML row.
func (d *dataStore) noteTransformerFallback(probeName, probeType string, tagMap map[string]string) {
	if tagMap["metric_type"] == otelmapper.MetricTypeOTLPIngest || tagMap["otel_type"] != "" {
		return
	}
	agentstate.IncrementTransformerFallbacks()
	if _, seen := d.transformerFallbackWarned.LoadOrStore(probeType, struct{}{}); seen {
		return
	}
	d.logger.Warn().
		Str("probe_name", probeName).
		Str("probe_type", probeType).
		Msg("Probe has no transformer definition - datapoints ship without unit injection or corrections. Add a YAML under transformers/definitions to fix.")
}

// OtelMetricSink is implemented by a strategy that consumes the same
// mapper-shaped metrics the OTLP output consumes. The probes name their
// target strategies in a fixed list written before such sinks existed
// (senhub, prtg, http, otlp); rather than editing every probe when one is
// added, the store sends to any sink of this kind whatever it sends to
// otlp.
type OtelMetricSink interface {
	ConsumesOtelMetrics() bool
}

func consumesOtelMetrics(s SyncStrategy) bool {
	sink, ok := s.(OtelMetricSink)
	return ok && sink.ConsumesOtelMetrics()
}

func targetsStrategy(targets []string, name string) bool {
	for _, t := range targets {
		if t == name {
			return true
		}
	}
	return false
}
