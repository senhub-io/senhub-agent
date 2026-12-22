// senhub-agent/internal/agent/services/data_store/strategy_http.go
package http

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/license"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/services/status"
	"senhub-agent.go/internal/agent/types/datapoint"
	"sort"
	"strings"
	"sync"
)

// HTTPSyncStrategy implements an HTTP server that exposes metrics via REST endpoints
type HTTPSyncStrategy struct {
	// runCtx is the lifecycle context Start received, kept so a live
	// reconfiguration restarts the server under the same cancellation
	// root rather than an orphaned background one.
	runCtx      context.Context
	agentConfig configuration.AgentConfiguration
	params      map[string]interface{}
	logger      *logger.ModuleLogger
	server      *http.Server
	cache       *MetricCache
	agentKey    string
	// licenseValidatorFn overrides the embedded-key validator; tests only.
	licenseValidatorFn  func() (*license.JWTValidator, error)
	port                int
	bindAddress         string // IP address to bind to
	transformerRegistry *transformers.TransformerRegistry
	startTime           time.Time              // agent start time for uptime calculation
	assetHandler        *AssetHandler          // asset handler for templates and static files
	formatConverter     *FormatConverter       // format conversion for monitoring tools
	webInterface        *WebInterface          // web UI interface handler
	authManager         *AuthenticationManager // authentication and security manager
	healthManager       *HealthManager         // health check and system monitoring manager
	metricsProcessor    *MetricsProcessor      // metrics processing and format conversion manager
	configManager       *ConfigurationManager  // configuration management and validation
	serverManager       *ServerManager         // HTTP server lifecycle and routing management
	debugManager        *DebugManager          // debug and admin utilities manager
	apiManager          *APIManager            // API endpoints manager (PRTG, SenHub, Info)
	nagiosManager       *NagiosManager         // Nagios endpoints and processing manager
	utilsManager        *UtilsManager          // utility functions and helper methods manager
	statusService       *status.StatusService  // centralized status calculation service
	lookupRegistry      *LookupRegistry        // lookup definitions registry for status/health mappings
	lookupsManager      *LookupsManager        // lookups API endpoints manager
	router              *mux.Router            // what SetupRoutes built; the endpoint list walks it

	// firstDataWindow and firstDataWait override the defaults; tests only.
	firstDataWindow     time.Duration
	firstDataWait       time.Duration
	firstDataWaitLogged sync.Map // lower-cased probe name -> struct{}, one Debug line per probe
}

// SenHubMetric represents a metric in standardized SenHub raw format
type SenHubMetric struct {
	Name        string            `json:"name,omitempty" yaml:"name"` // Technical metric name
	Channel     string            `json:"channel" yaml:"channel"`     // Transformed display name (main field)
	Value       interface{}       `json:"value" yaml:"value"`
	Unit        string            `json:"unit,omitempty" yaml:"unit"`
	Timestamp   time.Time         `json:"timestamp,omitempty" yaml:"timestamp"`
	ProbeName   string            `json:"probe_name,omitempty" yaml:"probe_name"`
	Tags        map[string]string `json:"tags,omitempty" yaml:"tags"`
	Description string            `json:"description,omitempty" yaml:"description,omitempty"`
}

// SenHubResponse wraps SenHub metrics with status information
type SenHubResponse struct {
	Metrics []SenHubMetric `json:"metrics"`
	Status  string         `json:"status"`
	Message string         `json:"message"`
	Date    int64          `json:"date"` // Unix timestamp in milliseconds
}

// PRTGRequest represents the POST body for PRTG endpoints
type PRTGRequest struct {
	Probe  string                 `json:"probe"`
	Target string                 `json:"target"`
	Config map[string]interface{} `json:"config"`
}

// PRTGResponse represents the JSON response format for PRTG
type PRTGResponse struct {
	PRTG PRTGResult `json:"prtg"`
}

// PRTGResult contains the array of channels for PRTG
type PRTGResult struct {
	Result []PRTGChannel `json:"result"`
	Text   string        `json:"text,omitempty"`
}

// PRTGChannel represents a single metric channel for PRTG
type PRTGChannel struct {
	Channel         string  `json:"channel"`
	Value           float64 `json:"value"`
	Float           *int    `json:"float,omitempty"` // Pointer to make optional for lookup metrics
	Unit            string  `json:"unit,omitempty"`
	CustomUnit      string  `json:"customunit,omitempty"`
	LimitMode       int     `json:"limitmode,omitempty"`
	LimitMaxWarning float64 `json:"limitmaxwarning,omitempty"`
	LimitMaxError   float64 `json:"limitmaxerror,omitempty"`
	LimitMinError   float64 `json:"limitminerror,omitempty"`
	LimitErrorMsg   string  `json:"limiterrormsg,omitempty"`
	ValueLookup     string  `json:"valuelookup,omitempty"`
	Warning         int     `json:"warning,omitempty"`
}

// MetricFilter represents query parameters for filtering metrics

// NewHTTPSyncStrategy creates a new HTTP sync strategy
func NewHTTPSyncStrategy(
	agentConfig configuration.AgentConfiguration,
	params map[string]interface{},
	baseLogger *logger.Logger,
) interface{} {
	// Create module-specific logger for HTTP strategy
	moduleLogger := logger.NewModuleLogger(baseLogger, "strategy.http")

	// Get cache configuration from agent config
	cacheRetentionMinutes := 5 // Default value

	// Try to get cache config from agentConfiguration (which may have LocalConfiguration reference)
	if agentConfigWithCache, ok := agentConfig.(interface {
		GetCacheConfig() *configuration.CacheConfig
	}); ok {
		cacheConfig := agentConfigWithCache.GetCacheConfig()
		cacheRetentionMinutes = cacheConfig.RetentionMinutes
		moduleLogger.Info().
			Int("retention_minutes", cacheRetentionMinutes).
			Msg("Using cache configuration from agent config")
	} else {
		moduleLogger.Info().
			Str("config_type", fmt.Sprintf("%T", agentConfig)).
			Int("default_retention_minutes", cacheRetentionMinutes).
			Msg("Using default cache configuration (no cache config interface)")
	}

	strategy := &HTTPSyncStrategy{
		agentConfig:         agentConfig,
		params:              params,
		logger:              moduleLogger,
		agentKey:            agentConfig.GetAuthenticationKey(),
		port:                8080,      // Default port
		bindAddress:         "0.0.0.0", // Default to all interfaces
		transformerRegistry: transformers.SharedRegistry(moduleLogger.Logger),

		startTime:    time.Now(), // Initialize start time for uptime calculation
		assetHandler: NewAssetHandler(agentConfig.GetAuthenticationKey()),
		cache:        NewMetricCache(time.Duration(cacheRetentionMinutes)*time.Minute, moduleLogger),
	}

	// Initialize format converter after cache is created
	strategy.formatConverter = NewFormatConverter(strategy.transformerRegistry, moduleLogger, strategy.cache)

	// Initialize authentication manager
	strategy.authManager = NewAuthenticationManager(strategy.agentKey, adminKeyFrom(params), agentConfig, moduleLogger)

	// Initialize web interface handler
	strategy.webInterface = NewWebInterface(strategy, moduleLogger)

	// Initialize health manager
	strategy.healthManager = NewHealthManager(strategy, moduleLogger, strategy.startTime)

	// Initialize configuration manager
	strategy.configManager = NewConfigurationManager(agentConfig, params, moduleLogger)

	// Update strategy fields from configuration manager
	strategy.port = strategy.configManager.GetPort()
	strategy.bindAddress = strategy.configManager.GetBindAddress()
	strategy.cache.SetMaxSeries(strategy.configManager.GetMaxCacheSize())
	strategy.formatConverter.checkResultChannel = strategy.configManager.IsPRTGCheckResultChannel

	// Initialize debug manager
	strategy.debugManager = NewDebugManager(strategy, moduleLogger)

	// Initialize API manager
	strategy.apiManager = NewAPIManager(strategy, moduleLogger)

	// Initialize Nagios manager
	strategy.nagiosManager = NewNagiosManager(strategy, moduleLogger)

	// Initialize utils manager
	strategy.utilsManager = NewUtilsManager(strategy, moduleLogger)

	// Initialize lookup registry
	lookupRegistry, err := NewLookupRegistry(moduleLogger.Logger)
	if err != nil {
		moduleLogger.Error().Err(err).Msg("Failed to initialize lookup registry - lookups will be unavailable")
		// Continue without lookups - non-critical feature
	} else {
		strategy.lookupRegistry = lookupRegistry
		// Initialize lookups manager only if registry loaded successfully
		strategy.lookupsManager = NewLookupsManager(strategy)
	}

	// Initialize the metrics processor AFTER the lookup registry: it
	// captures the registry at construction, and the previous order
	// handed it a nil — lookup-based status mapping silently never ran
	// (audit A7 construction-order defect, #273).
	strategy.metricsProcessor = NewMetricsProcessor(strategy.cache, strategy.formatConverter, strategy.lookupRegistry, moduleLogger)

	// Initialize status service with centralized status calculations
	buildInfo := strategy.utilsManager.parseVersionInfo()
	strategy.statusService = status.NewStatusService(moduleLogger.Logger, buildInfo.Version, buildInfo.Commit)

	// Configure status service with cache provider and agent mode
	cacheAdapter := NewHTTPCacheAdapter(strategy.cache, moduleLogger.Logger)
	strategy.statusService.SetCacheProvider(cacheAdapter)

	// Initialize server manager (must be last, needs access to all other modules)
	strategy.serverManager = NewServerManager(strategy, moduleLogger)

	return strategy
}

// GetStrategyName returns the strategy identifier
// NoteProbeCadence records how often a probe collects, so the pull
// outputs keep serving its last value until its next run is due.
func (h *HTTPSyncStrategy) NoteProbeCadence(probeName string, interval time.Duration) {
	h.cache.NoteProbeCadence(probeName, interval)
}

// ForgetProbes drops the cached values of probes that stopped running,
// so the PRTG, Nagios, Prometheus and console views stop listing them.
func (h *HTTPSyncStrategy) ForgetProbes(probeNames []string) {
	h.cache.ForgetProbes(probeNames)
}

func (h *HTTPSyncStrategy) GetStrategyName() string {
	return "http"
}

// GetStrategyParams returns current configuration parameters
func (h *HTTPSyncStrategy) GetStrategyParams() map[string]interface{} {
	return h.params
}

// ValidateConfigParams validates the provided configuration
func (h *HTTPSyncStrategy) ValidateConfigParams(params configuration.StorageConfigParams) error {
	return h.configManager.ValidateConfigParams(params)
}

// Start initializes the HTTP server and cache cleanup
func (h *HTTPSyncStrategy) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	h.runCtx = ctx

	h.logger.Info().
		Int("port", h.port).
		Str("bind_address", h.bindAddress).
		Msg("Starting HTTP strategy")

	// Delegate server startup to ServerManager
	if err := h.serverManager.Start(ctx); err != nil {
		return fmt.Errorf("failed to start HTTP server: %w", err)
	}

	// Keep reference to server for compatibility
	h.server = h.serverManager.GetServer()

	return nil
}

// AddDataPoints stores the received datapoints in cache
func (h *HTTPSyncStrategy) AddDataPoints(datapoints []datapoint.DataPoint) error {
	h.logger.Debug().Int("count", len(datapoints)).Msg("HTTP Strategy - Received datapoints")

	// Use the cache's method to add data points
	h.cache.AddDataPointsWithTransformer(datapoints, h.transformerRegistry)

	// Get cache info for logging
	cacheInfo := h.cache.GetCacheInfo()
	h.logger.Debug().
		Int("count", len(datapoints)).
		Int("total_time_series", cacheInfo.TotalMetrics).
		Int("active_probes", cacheInfo.ProbeCount).
		Msg("Datapoints added to TSDB cache")

	return nil
}

// Shutdown gracefully stops the HTTP server and cleanup routines
func (h *HTTPSyncStrategy) Shutdown(ctx context.Context) error {
	h.logger.Info().Msg("Shutting down HTTP strategy")

	// Delegate shutdown to ServerManager
	return h.serverManager.Shutdown(ctx)
}

// setupRoutes configures HTTP routes (delegated to ServerManager)
func (h *HTTPSyncStrategy) setupRoutes() *mux.Router {
	// Delegate to ServerManager for consistency
	return h.serverManager.setupRoutes()
}

// handlePRTGMetricsGET handles GET requests for PRTG metrics (delegated to APIManager)
func (h *HTTPSyncStrategy) handlePRTGMetricsGET(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandlePRTGMetricsGET(w, r)
}

// EndpointsListResponse represents the response for listing all available endpoints
type EndpointsListResponse struct {
	Endpoints []EndpointInfo `json:"endpoints"`
}

// EndpointInfo represents information about an endpoint
type EndpointInfo struct {
	Path        string   `json:"path"`
	Methods     []string `json:"methods"`
	Description string   `json:"description"`
	Category    string   `json:"category"`
}

// ProbesListResponse represents the response for listing available probes
type ProbesListResponse struct {
	Probes []ProbeInfo `json:"probes"`
}

// ProbeInfo represents information about a probe
type ProbeInfo struct {
	Name         string `json:"name"`
	MetricsCount int    `json:"metrics_count"`
	LastUpdate   string `json:"last_update,omitempty"`
}

// handleListProbes handles GET requests to list available probes (delegated to APIManager)
func (h *HTTPSyncStrategy) handleListProbes(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleListProbes(w, r)
}

// handlePRTGMetrics handles POST requests for PRTG metrics (delegated to APIManager)
func (h *HTTPSyncStrategy) handlePRTGMetrics(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandlePRTGMetrics(w, r)
}

// EndpointsInfoResponse represents the response for /info/endpoints
type EndpointsInfoResponse struct {
	Endpoints []EndpointInfoStatus `json:"endpoints"`
}

type EndpointInfoStatus struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// SystemInfoResponse represents the response for /info/system
type SystemInfoResponse struct {
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	// CoreCommit is the open-core commit the binary was built from.
	CoreCommit string `json:"core_commit,omitempty"`
	// InstanceID is the agent's service.instance.id, as its telemetry and
	// its entity carry it. Not a credential: shown so an operator can find
	// this agent in a metrics store or a topology graph.
	InstanceID string              `json:"instance_id"`
	GoVersion  string              `json:"go_version"`
	OS         string              `json:"os"`
	Arch       string              `json:"arch"`
	Port       int                 `json:"port"`
	Uptime     string              `json:"uptime"`
	Health     HealthCheckResponse `json:"health"`
	Cache      CacheInfoResponse   `json:"cache"`
	Resources  ResourcesInfo       `json:"resources"`
	// Console tells the console which changes this agent allows, so it
	// can leave out the controls that would be refused.
	Console ConsoleInfo `json:"console"`
	// StrategyFailures lists the configured outputs that are NOT running.
	// Served here rather than computed by the CLI, because the CLI is a
	// separate process: reading the in-memory state there would always
	// find it empty while the daemon holds the truth (#826).
	StrategyFailures []StrategyFailureInfo `json:"strategy_failures,omitempty"`
	// OutputsFailing names every output that is not delivering: the
	// ones that could not start and the ones whose last export failed.
	OutputsFailing []string `json:"outputs_failing,omitempty"`
	// ConfigPath is the directory the configuration is read from.
	ConfigPath string `json:"config_path,omitempty"`
	// ConfigWatch is set only when the agent is running WITHOUT a
	// configuration watch: an edit then needs a restart to apply. Same
	// reasoning as above — the daemon holds the truth, the CLI does not.
	ConfigWatch    *ConfigWatchInfo    `json:"config_watch,omitempty"`
	RemovedOutputs []RemovedOutputInfo `json:"removed_outputs,omitempty"`
}

// ConsoleInfo is the effective console policy as the page reads it.
type ConsoleInfo struct {
	ReadOnly  bool   `json:"read_only"`
	AllowExec bool   `json:"allow_exec"`
	Mode      string `json:"mode"`
}

// OTLPInfoResponse represents the response for /info/otlp — a snapshot
// of every OTLP self-metric exposed by `agentstate`. Designed to feed
// the CLI `agent status --otlp` view and the web dashboard's OTLP card
// without forcing either to scrape the Prometheus bridge.
// StrategyFailureInfo is one configured output that failed to start.
type StrategyFailureInfo struct {
	Strategy string `json:"strategy"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}

// ConfigWatchInfo says why the agent is not watching its configuration.
type ConfigWatchInfo struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

type RemovedOutputInfo struct {
	Output      string `json:"output"`
	File        string `json:"file,omitempty"`
	Probe       string `json:"probe,omitempty"`
	RemovedIn   string `json:"removed_in"`
	Replacement string `json:"replacement"`
	NoLogOutput bool   `json:"no_log_output,omitempty"`
}

type OTLPInfoResponse struct {
	Pipeline       OTLPPipelineInfo       `json:"pipeline"`
	Store          OTLPStoreInfo          `json:"store"`
	ExportDuration OTLPExportDurationInfo `json:"export_duration"`
	Checkpoint     OTLPCheckpointInfo     `json:"checkpoint"`
	LogsQueue      OTLPLogsQueueInfo      `json:"logs_queue"`
	Failover       OTLPFailoverInfo       `json:"failover"`
	Parallel       OTLPParallelInfo       `json:"parallel"`
}

// OTLPFailoverInfo reports endpoint failover state (#217): the index of
// the endpoint currently serving (0 = primary) and the cumulative number
// of switches. Both 0 when no fallback_endpoints are configured.
type OTLPFailoverInfo struct {
	ActiveEndpointIndex int64  `json:"active_endpoint_index"`
	SwitchesTotal       uint64 `json:"switches_total"`
}

// OTLPLogsQueueInfo reports the on-disk dead-letter queue for the logs
// signal (#217): live depth plus cumulative persisted/replayed counts.
type OTLPLogsQueueInfo struct {
	Records       int64  `json:"records"`
	Bytes         int64  `json:"bytes"`
	QueuedTotal   uint64 `json:"queued_total"`
	ReplayedTotal uint64 `json:"replayed_total"`
}

type OTLPPipelineInfo struct {
	MetricsPushedTotal   uint64            `json:"metrics_pushed_total"`
	LogsPushedTotal      uint64            `json:"logs_pushed_total"`
	SpansRelayedTotal    uint64            `json:"spans_relayed_total"`
	LogsRelayedTotal     uint64            `json:"logs_relayed_total"`
	MetricsRelayedTotal  uint64            `json:"metrics_relayed_total"`
	ExportErrorsTotal    uint64            `json:"export_errors_total"`
	ExportErrorsBySignal map[string]uint64 `json:"export_errors_by_signal"`
	DroppedTotal         uint64            `json:"dropped_total"`
	DroppedByReason      map[string]uint64 `json:"dropped_by_reason"`
}

type OTLPStoreInfo struct {
	Size               int64   `json:"size"`
	LogBufferFillRatio float64 `json:"log_buffer_fill_ratio"`
}

type OTLPExportDurationInfo struct {
	LastMs float64 `json:"last_ms"`
	MeanMs float64 `json:"mean_ms"`
}

type OTLPCheckpointInfo struct {
	SizeBytes          int64             `json:"size_bytes"`
	LastSaveAgeSeconds float64           `json:"last_save_age_seconds"`
	RestoredEntries    int64             `json:"restored_entries"`
	ErrorsTotal        uint64            `json:"errors_total"`
	ErrorsByStage      map[string]uint64 `json:"errors_by_stage"`
}

type OTLPParallelInfo struct {
	SubBatches int32 `json:"sub_batches"`
}

// ProbesInfoResponse represents the response for /info/probes
type ProbesInfoResponse struct {
	Probes       []string       `json:"probes"`
	ProbeMetrics map[string]int `json:"probe_metrics"`
	TotalMetrics int            `json:"total_metrics"`
	// Details carries each probe's state next to its name. Probes stays a
	// list of names because the web console reads it as one.
	Details []ProbeDetail `json:"details"`
}

// ProbeDetail is one probe's state in /info/probes.
type ProbeDetail struct {
	Name         string `json:"name"`
	MetricsCount int    `json:"metrics_count"`
	LastUpdate   string `json:"last_update,omitempty"`
	Running      bool   `json:"running"`
	Health       string `json:"health,omitempty"`
	LastError    string `json:"last_error,omitempty"`
}

// TagInfoResponse represents the response for /info/tags/{probe}
type TagInfoResponse struct {
	Probe        string             `json:"probe"`
	Tags         map[string]TagInfo `json:"tags"`
	Metrics      []string           `json:"metrics"`
	TotalMetrics int                `json:"total_metrics"`
	Categories   []CategoryInfo     `json:"categories,omitempty"`
}

// TagInfo contains information about a specific tag
type TagInfo struct {
	Values           []string          `json:"values"`
	Description      string            `json:"description"`
	SampleCount      int               `json:"sample_count"`
	Type             string            `json:"type"`                        // "category" or "resource"
	Label            string            `json:"label,omitempty"`             // Human-readable label
	ValueLabels      map[string]string `json:"value_labels,omitempty"`      // Raw value → human label
	LinkedCategories []string          `json:"linked_categories,omitempty"` // Show only when these categories are selected
}

// CategoryInfo describes a metric category for the UI
type CategoryInfo struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	MetricCount int    `json:"metric_count"`
}

// SchemaInfoResponse represents the response for /info/schema/{probe}
type SchemaInfoResponse struct {
	Probe        string             `json:"probe"`
	Tags         map[string]TagInfo `json:"tags"`
	Metrics      []string           `json:"metrics"`
	TotalMetrics int                `json:"total_metrics"`
	Examples     []MetricExample    `json:"examples"`
}

// MetricExample shows example usage of filters

// handleInfoProbes lists all available probes (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoProbes(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoProbes(w, r)
}

// handleInfoEndpoints provides discovery of available endpoints (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoEndpoints(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoEndpoints(w, r)
}

// handleInfoSystem provides system status and resource information (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoSystem(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoSystem(w, r)
}

// handleInfoOTLP exposes the OTLP self-metric snapshot (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoOTLP(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoOTLP(w, r)
}

// handleInfoTags provides tag discovery for a specific probe (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoTags(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoTags(w, r)
}

// handleInfoSchema provides complete schema information with examples (delegated to APIManager)
func (h *HTTPSyncStrategy) handleInfoSchema(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleInfoSchema(w, r)
}

// handleListEndpoints lists all available API endpoints (delegated to APIManager)
func (h *HTTPSyncStrategy) handleListEndpoints(w http.ResponseWriter, r *http.Request) {
	h.apiManager.HandleListEndpoints(w, r)
}

// handleDebugCache handles GET requests for cache debugging (delegated to DebugManager)
func (h *HTTPSyncStrategy) handleDebugCache(w http.ResponseWriter, r *http.Request) {
	h.debugManager.HandleDebugCache(w, r)
}

// handleDebugLogs handles GET requests for log level debugging (delegated to DebugManager)
func (h *HTTPSyncStrategy) handleDebugLogs(w http.ResponseWriter, r *http.Request) {
	h.debugManager.HandleDebugLogs(w, r)
}

// handleSetLogLevels handles POST requests to set log levels (delegated to DebugManager)
func (h *HTTPSyncStrategy) handleSetLogLevels(w http.ResponseWriter, r *http.Request) {
	h.debugManager.HandleSetLogLevels(w, r)
}

// handleNagiosMetricsGET handles GET requests for Nagios format metrics by probe (delegated to NagiosManager)
func (h *HTTPSyncStrategy) handleNagiosMetricsGET(w http.ResponseWriter, r *http.Request) {
	h.nagiosManager.HandleNagiosMetricsGET(w, r)
}

// Removed: handleNagiosCheck - /nagios/check/{check_name} endpoint not needed

// handleNagiosMetrics handles GET/POST requests for all Nagios metrics (delegated to NagiosManager)
func (h *HTTPSyncStrategy) handleNagiosMetrics(w http.ResponseWriter, r *http.Request) {
	h.nagiosManager.HandleNagiosMetrics(w, r)
}

// handleNagiosChecks lists all available Nagios checks (delegated to NagiosManager)
func (h *HTTPSyncStrategy) handleNagiosChecks(w http.ResponseWriter, r *http.Request) {
	h.nagiosManager.HandleNagiosChecks(w, r)
}

// Nagios helper functions (delegated to NagiosManager)

// handlePrometheusMetricsGET handles GET requests for Prometheus format metrics (delegated to UtilsManager)
func (h *HTTPSyncStrategy) handlePrometheusMetricsGET(w http.ResponseWriter, r *http.Request) {
	h.utilsManager.handlePrometheusMetricsGET(w, r)
}

// handlePrometheusStandardMetricsGET handles GET requests for the standard
// /metrics route (Bearer auth instead of URL-embedded agent key).
func (h *HTTPSyncStrategy) handlePrometheusStandardMetricsGET(w http.ResponseWriter, r *http.Request) {
	h.utilsManager.handlePrometheusStandardMetricsGET(w, r)
}

// Web UI Handlers (delegating to WebInterface module)

func (h *HTTPSyncStrategy) handleWebDashboard(w http.ResponseWriter, r *http.Request) {
	h.webInterface.HandleWebDashboard(r, w)
}

func (h *HTTPSyncStrategy) handleWebExplorer(w http.ResponseWriter, r *http.Request) {
	h.webInterface.HandleWebExplorer(r, w)
}

func (h *HTTPSyncStrategy) handleWebDocs(w http.ResponseWriter, r *http.Request) {
	h.webInterface.HandleWebDocs(r, w)
}

func (h *HTTPSyncStrategy) handleWebAssets(w http.ResponseWriter, r *http.Request) {
	h.webInterface.HandleWebAssets(r, w)
}

// Admin API handlers

func (h *HTTPSyncStrategy) handleStatsCache(w http.ResponseWriter, r *http.Request) {
	h.debugManager.HandleStatsCache(w, r)
}

func (h *HTTPSyncStrategy) handleConfigProbes(w http.ResponseWriter, r *http.Request) {
	h.handleConfiguredProbes(w, r)
}

func (h *HTTPSyncStrategy) handleAdminCacheClear(w http.ResponseWriter, r *http.Request) {
	h.debugManager.HandleAdminCacheClear(w, r)
}

func (h *HTTPSyncStrategy) handleLicenseStatus(w http.ResponseWriter, r *http.Request) {
	// Delegate to API manager (license status is an admin API endpoint)
	h.apiManager.HandleLicenseStatus(w, r)
}

// Universal Configuration handlers (delegated to ConfigurationManager)

func (h *HTTPSyncStrategy) handleUniversalConfigValidation(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	h.configManager.HandleUniversalConfigValidation(w, r)
}

func (h *HTTPSyncStrategy) handleUniversalConfigPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	h.configManager.HandleUniversalConfigPreview(w, r)
}

func (h *HTTPSyncStrategy) handleUniversalConfigTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	h.configManager.HandleUniversalConfigTest(w, r)
}

// Module Access Getters (Encapsulation)
// These methods provide controlled access to internal modules

// GetAuthManager returns the authentication manager (read-only access)
func (h *HTTPSyncStrategy) GetAuthManager() *AuthenticationManager {
	return h.authManager
}

// GetHealthManager returns the health manager (read-only access)
func (h *HTTPSyncStrategy) GetHealthManager() *HealthManager {
	return h.healthManager
}

// GetMetricsProcessor returns the metrics processor (read-only access)
func (h *HTTPSyncStrategy) GetMetricsProcessor() *MetricsProcessor {
	return h.metricsProcessor
}

// GetConfigManager returns the configuration manager (read-only access)
func (h *HTTPSyncStrategy) GetConfigManager() *ConfigurationManager {
	return h.configManager
}

// GetServerManager returns the server manager (read-only access)
func (h *HTTPSyncStrategy) GetServerManager() *ServerManager {
	return h.serverManager
}

// GetDebugManager returns the debug manager (read-only access)
func (h *HTTPSyncStrategy) GetDebugManager() *DebugManager {
	return h.debugManager
}

// GetAPIManager returns the API manager (read-only access)
func (h *HTTPSyncStrategy) GetAPIManager() *APIManager {
	return h.apiManager
}

// GetNagiosManager returns the Nagios manager (read-only access)
func (h *HTTPSyncStrategy) GetNagiosManager() *NagiosManager {
	return h.nagiosManager
}

// GetUtilsManager returns the utilities manager (read-only access)
func (h *HTTPSyncStrategy) GetUtilsManager() *UtilsManager {
	return h.utilsManager
}

// GetWebInterface returns the web interface handler (read-only access)
func (h *HTTPSyncStrategy) GetWebInterface() *WebInterface {
	return h.webInterface
}

// GetCache returns the metric cache (read-only access)
func (h *HTTPSyncStrategy) GetCache() *MetricCache {
	return h.cache
}

// GetTransformerRegistry returns the transformer registry (read-only access)
func (h *HTTPSyncStrategy) GetTransformerRegistry() *transformers.TransformerRegistry {
	return h.transformerRegistry
}

// GetFormatConverter returns the format converter (read-only access)
func (h *HTTPSyncStrategy) GetFormatConverter() *FormatConverter {
	return h.formatConverter
}

// GetAssetHandler returns the asset handler (read-only access)
func (h *HTTPSyncStrategy) GetAssetHandler() *AssetHandler {
	return h.assetHandler
}

// Configuration Access Getters

// GetPort returns the configured port
func (h *HTTPSyncStrategy) GetPort() int {
	return h.port
}

// GetBindAddress returns the configured bind address
func (h *HTTPSyncStrategy) GetBindAddress() string {
	return h.bindAddress
}

// GetAgentKey returns the agent authentication key
func (h *HTTPSyncStrategy) GetAgentKey() string {
	return h.agentKey
}

// GetStartTime returns the strategy start time
func (h *HTTPSyncStrategy) GetStartTime() time.Time {
	return h.startTime
}

// UpdateConfiguration allows updating the HTTP strategy configuration at runtime
func (h *HTTPSyncStrategy) UpdateConfiguration(newParams map[string]interface{}) error {
	h.logger.Info().
		Any("new_params", configuration.SanitizeParamsForLog(newParams)).
		Msg("Updating HTTP strategy configuration")

	// Snapshot the endpoint set before the update: routes are registered
	// once at Start behind IsEndpointEnabled guards, so enabling one at
	// runtime changed the config and nothing else — the new endpoint kept
	// answering 404 until someone restarted the service (#822).
	previousEndpoints := endpointSetSignature(h.configManager.GetEnabledEndpoints())
	previousTLS := h.configManager.tlsSignature()

	// Update the configuration manager
	if err := h.configManager.UpdateConfiguration(newParams); err != nil {
		h.logger.Error().
			Err(err).
			Msg("Failed to update configuration manager")
		return err
	}

	// Update internal parameters
	h.params = newParams

	// The administration routes are registered only while a key exists, so
	// a key appearing or disappearing needs the rebuild an endpoint change
	// gets; a rotated key needs none, requests read the live one.
	wasAdmin := h.authManager.AdminEnabled()
	h.authManager.SetAdminKey(adminKeyFrom(newParams))
	if h.authManager.AdminEnabled() != wasAdmin {
		h.logger.Info().
			Bool("admin_enabled", !wasAdmin).
			Msg("Administration key presence changed, restarting HTTP server to rebuild the routes")
		return h.restartServer()
	}

	// The route table is built at server start, so an endpoint set change
	// needs the same restart a port change gets.
	if current := endpointSetSignature(h.configManager.GetEnabledEndpoints()); current != previousEndpoints {
		h.logger.Info().
			Str("old_endpoints", previousEndpoints).
			Str("new_endpoints", current).
			Msg("Enabled endpoints changed, restarting HTTP server to rebuild the routes")
		return h.restartServer()
	}

	// Restart server if port or bind address changed
	if portParam, exists := newParams["port"]; exists {
		if newPort, ok := portParam.(int); ok && newPort != h.port {
			h.logger.Info().
				Int("old_port", h.port).
				Int("new_port", newPort).
				Msg("Port changed, restarting HTTP server")
			h.port = newPort
			return h.restartServer()
		}
	}

	if bindParam, exists := newParams["bind_address"]; exists {
		if newBind, ok := bindParam.(string); ok && newBind != h.bindAddress {
			h.logger.Info().
				Str("old_bind", h.bindAddress).
				Str("new_bind", newBind).
				Msg("Bind address changed, restarting HTTP server")
			h.bindAddress = newBind
			return h.restartServer()
		}
	}

	// The listener picks plain or TLS serving, and its certificate, when
	// it starts, so a TLS change needs the same rebuild a bind change gets.
	if current := h.configManager.tlsSignature(); current != previousTLS {
		h.logger.Info().
			Str("old_tls", previousTLS).
			Str("new_tls", current).
			Msg("TLS configuration changed, restarting HTTP server")
		return h.restartServer()
	}

	// Update cache configuration if agent config is LocalConfiguration
	if localConfig, ok := h.agentConfig.(*configuration.LocalConfiguration); ok {
		cacheConfig := localConfig.GetCacheConfig()
		newTTL := time.Duration(cacheConfig.RetentionMinutes) * time.Minute
		h.cache.UpdateTTL(newTTL)

		h.logger.Info().
			Int("retention_minutes", cacheConfig.RetentionMinutes).
			Msg("Cache configuration updated")
	}

	// Re-apply the cardinality cap: the config manager re-parses
	// max_cache_size above, and without this the live cache keeps
	// enforcing the old cap while GetMaxCacheSize reports the new one —
	// an operator raising the cap to stop drops would keep dropping
	// until restart (reviewer finding on #281).
	h.cache.SetMaxSeries(h.configManager.GetMaxCacheSize())

	h.logger.Info().Msg("HTTP strategy configuration updated successfully")
	return nil
}

// restartServer restarts the HTTP server with new configuration
func (h *HTTPSyncStrategy) restartServer() error {
	h.logger.Info().Msg("Restarting HTTP server...")

	// Stop the current server
	if h.serverManager != nil {
		if err := h.serverManager.Shutdown(context.Background()); err != nil {
			h.logger.Warn().Err(err).Msg("Error stopping server during restart")
		}
	}

	// Restart with new configuration, under the same lifecycle context
	// the strategy was started with — a live reconfiguration must not
	// quietly promote the server to an uncancellable one.
	runCtx := h.runCtx
	if runCtx == nil {
		runCtx = context.Background()
	}
	if err := h.serverManager.Start(runCtx); err != nil {
		h.logger.Error().Err(err).Msg("Failed to restart HTTP server")
		return err
	}

	h.logger.Info().
		Int("port", h.port).
		Str("bind_address", h.bindAddress).
		Msg("HTTP server restarted successfully")
	return nil
}

// Module Access Getters (Encapsulation)
// These methods provide controlled access to internal modules

// GetStatusService returns the status service (read-only access)
func (h *HTTPSyncStrategy) GetStatusService() *status.StatusService {
	return h.statusService
}

// endpointSetSignature renders an enabled-endpoint set as a stable
// string, so two sets can be compared regardless of map iteration order.
func endpointSetSignature(endpoints map[string]bool) string {
	names := make([]string, 0, len(endpoints))
	for name, enabled := range endpoints {
		if enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// licenseAgentKey is the identity a licence binds to: the agent's own
// key, the one the sensor checks at boot. The key a console request
// authenticated with is not it: the administration key opens the same
// pages, and a licence issued for this agent would fail against it.
func (h *HTTPSyncStrategy) licenseAgentKey() string {
	return h.authManager.GetAgentKey()
}

func (h *HTTPSyncStrategy) newLicenseValidator() (*license.JWTValidator, error) {
	if h.licenseValidatorFn != nil {
		return h.licenseValidatorFn()
	}
	return license.GetDefaultValidator(7)
}
