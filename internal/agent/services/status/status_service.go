// Package status provides centralized system status and health monitoring
// This module centralizes status calculations that can be used by:
// - HTTP strategy dashboard endpoints
// - CLI status command
// - Health checks and monitoring
package status

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

// StatusService provides centralized system status calculations
type StatusService struct {
	logger        *logger.ModuleLogger
	startTime     time.Time
	cacheProvider CacheStatisticsProvider // For accessing cache statistics
	version       string
	commit        string
	process       *processSampler
}

// SystemStatus represents the complete system status
type SystemStatus struct {
	Health     HealthInfo     `json:"health"`
	Connection ConnectionInfo `json:"connection"`
	Probes     []ProbeStatus  `json:"probes"`
	// ProbesError is why the probe list could not be read from the
	// running agent; empty when it was read.
	ProbesError string          `json:"probes_error,omitempty"`
	Performance PerformanceInfo `json:"performance"`
	Agent       AgentInfo       `json:"agent"`
	// StrategyFailures are the configured outputs that are not running.
	// It comes from the DAEMON over HTTP: the CLI runs in its own
	// process, so reading the in-memory state locally would always show
	// none while the agent has a dead output (#826).
	StrategyFailures []StrategyFailure `json:"strategy_failures,omitempty"`
	// ConfigWatch is set only when the agent runs WITHOUT a
	// configuration watch, in which case an edit needs a restart to
	// apply. Same reason as above: the daemon knows, the CLI does not.
	ConfigWatch *ConfigWatch `json:"config_watch,omitempty"`
	// RemovedOutputs are ignored by the daemon but remain in the configuration the CLI reads.
	RemovedOutputs []RemovedOutput `json:"removed_outputs,omitempty"`
	// Extensions is what each running extension published, keyed by
	// extension name; doctor hands it back to the extension.
	Extensions map[string]map[string]any `json:"extensions,omitempty"`
	// Update is the auto-update setting in force, published by the
	// running updater; nil before the updater has published once.
	Update *UpdateInfo `json:"update,omitempty"`
}

// UpdateInfo is the auto-update configuration in force: what the updater is
// actually doing, which a server directive can override entirely.
type UpdateInfo struct {
	Enabled     bool   `json:"enabled"`
	IncludeBeta bool   `json:"include_beta"`
	Target      string `json:"target"`
	Source      string `json:"source"`
	Paused      bool   `json:"paused"`
}

// ConfigWatch says why the running agent is not watching its
// configuration.
type ConfigWatch struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

type RemovedOutput struct {
	Output      string `json:"output"`
	File        string `json:"file,omitempty"`
	Probe       string `json:"probe,omitempty"`
	RemovedIn   string `json:"removed_in"`
	Replacement string `json:"replacement"`
	NoLogOutput bool   `json:"no_log_output,omitempty"`
}

// StrategyFailure is one configured output that failed to start, as
// reported by the running agent.
type StrategyFailure struct {
	Strategy string `json:"strategy"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}

// HealthInfo represents system health status
type HealthInfo struct {
	Status    string    `json:"status"` // "healthy", "unhealthy", "degraded"
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message,omitempty"`
}

// ConnectionInfo represents connection and configuration mode
type ConnectionInfo struct {
	Source       string `json:"source"`                  // "remote_server", "local_config"
	Status       string `json:"status"`                  // "connected", "disconnected", "local"
	DashboardURL string `json:"dashboard_url,omitempty"` // URL to the agent dashboard
}

// ProbeStatus represents individual probe status
type ProbeStatus struct {
	Name         string    `json:"name"`
	Status       string    `json:"status"` // "active", "inactive", "error", "target_down"
	MetricsCount int       `json:"metrics_count"`
	LastUpdate   time.Time `json:"last_update,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
}

// PerformanceInfo represents system performance metrics
type PerformanceInfo struct {
	Uptime        string  `json:"uptime"`
	MemoryUsageMB float64 `json:"memory_usage_mb"`
	HeapMB        float64 `json:"heap_mb"`
	CPUPercent    float64 `json:"cpu_percent"`
	// Measured is false when the operating system could not be asked
	// about the process: memory is then the Go heap and CPU is unknown.
	Measured     bool `json:"measured"`
	Goroutines   int  `json:"goroutines"`
	CacheEntries int  `json:"cache_entries"`
}

// AgentInfo represents agent build and version information
type AgentInfo struct {
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	CoreCommit string `json:"core_commit,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	GoVersion  string `json:"go_version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	BuildTime  string `json:"build_time,omitempty"`
}

// NewStatusService creates a new status service instance
func NewStatusService(baseLogger *logger.Logger, version, commit string) *StatusService {
	moduleLogger := logger.NewModuleLogger(baseLogger, "status.service")

	return &StatusService{
		logger:    moduleLogger,
		startTime: time.Now(),
		version:   version,
		commit:    commit,
		process:   newProcessSampler(),
	}
}

// SetCacheProvider sets the cache statistics provider
func (s *StatusService) SetCacheProvider(provider CacheStatisticsProvider) {
	s.cacheProvider = provider
	s.logger.Debug().Msg("Cache provider configured for status service")
}

// GetSystemStatus returns complete system status
func (s *StatusService) GetSystemStatus() SystemStatus {
	s.logger.Debug().Msg("Calculating complete system status")

	return SystemStatus{
		Health:      s.calculateHealthInfo(),
		Connection:  s.calculateConnectionInfo(),
		Probes:      s.calculateProbeStatuses(),
		Performance: s.calculatePerformanceInfo(),
		Agent:       s.calculateAgentInfo(),
	}
}

// GetHealthStatus returns basic health information
func (s *StatusService) GetHealthStatus() HealthInfo {
	return s.calculateHealthInfo()
}

// GetProbeStatuses returns probe status information
func (s *StatusService) GetProbeStatuses() []ProbeStatus {
	return s.calculateProbeStatuses()
}

// GetPerformanceMetrics returns performance metrics
func (s *StatusService) GetPerformanceMetrics() PerformanceInfo {
	return s.calculatePerformanceInfo()
}

// calculateHealthInfo determines overall system health
func (s *StatusService) calculateHealthInfo() HealthInfo {
	status := "healthy"
	message := ""

	// Check various health indicators
	probeStatuses := s.calculateProbeStatuses()
	errorCount := 0

	for _, probe := range probeStatuses {
		if probe.Status == "error" {
			errorCount++
		}
	}

	// Determine health based on probe errors
	if errorCount > 0 {
		if errorCount >= len(probeStatuses)/2 {
			status = "unhealthy"
			message = fmt.Sprintf("%d of %d probes have errors", errorCount, len(probeStatuses))
		} else {
			status = "degraded"
			message = fmt.Sprintf("%d probe(s) have errors", errorCount)
		}
	}

	// Check memory usage
	perf := s.calculatePerformanceInfo()
	if perf.MemoryUsageMB > 1000 { // 1GB threshold
		if status == "healthy" {
			status = "degraded"
			message = "High memory usage"
		}
	}

	return HealthInfo{
		Status:    status,
		Timestamp: time.Now(),
		Message:   message,
	}
}

// calculateConnectionInfo reports how the agent is configured. The agent
// loads from local YAML files, so this is always a local source.
func (s *StatusService) calculateConnectionInfo() ConnectionInfo {
	return ConnectionInfo{
		Source: "local_config",
		Status: "local",
	}
}

// calculateProbeStatuses gets status for all probes
func (s *StatusService) calculateProbeStatuses() []ProbeStatus {
	var probeStatuses []ProbeStatus

	if s.cacheProvider == nil {
		s.logger.Debug().Msg("Cache provider not available, returning empty probe list")
		return probeStatuses
	}

	// Get probe statistics from cache provider
	probeStats := s.cacheProvider.GetProbeStatistics()

	for _, stats := range probeStats {
		status := "active"
		if !stats.IsActive {
			status = "inactive"
		}
		if stats.LastError != "" {
			status = "error"
		}

		probeStatus := ProbeStatus{
			Name:         stats.Name,
			Status:       status,
			MetricsCount: stats.MetricsCount,
			LastUpdate:   stats.LastUpdate,
			LastError:    stats.LastError,
		}

		probeStatuses = append(probeStatuses, probeStatus)
	}

	s.logger.Debug().Int("probe_count", len(probeStatuses)).Msg("Calculated probe statuses")
	return probeStatuses
}

// calculatePerformanceInfo gathers system performance metrics
func (s *StatusService) calculatePerformanceInfo() PerformanceInfo {
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	proc := s.process.sample()
	started := s.startTime
	if !proc.Started.IsZero() {
		started = proc.Started
	}
	uptimeStr := s.formatUptime(time.Since(started))

	// Memory is the process's resident set, what the operating system
	// charges to the agent. The Go heap alone is a fraction of it (the
	// binary's mapped pages, stacks and runtime overhead are not in it)
	// and read as the agent's memory, it understated it about tenfold.
	// When the OS cannot be asked, the heap is still reported, labelled
	// as such.
	heapMB := float64(memStats.Alloc) / 1024 / 1024
	memoryMB := heapMB
	if proc.OK {
		memoryMB = proc.RSSMB
	}

	goroutines := runtime.NumGoroutine()

	// Cache entries count
	cacheEntries := 0
	if s.cacheProvider != nil {
		cacheEntries = s.cacheProvider.GetTotalEntries()
	}

	return PerformanceInfo{
		Uptime:        uptimeStr,
		MemoryUsageMB: memoryMB,
		HeapMB:        heapMB,
		CPUPercent:    proc.CPUPercent,
		Measured:      proc.OK,
		Goroutines:    goroutines,
		CacheEntries:  cacheEntries,
	}
}

// calculateAgentInfo returns agent build and version information
func (s *StatusService) calculateAgentInfo() AgentInfo {
	return AgentInfo{
		Version:    s.formatVersion(s.version),
		Commit:     s.formatCommitHash(s.commit),
		CoreCommit: cliArgs.CoreCommit,
		GoVersion:  runtime.Version(),
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
	}
}

// formatUptime formats duration into human-readable uptime
func (s *StatusService) formatUptime(uptime time.Duration) string {
	days := int(uptime.Hours()) / 24
	hours := int(uptime.Hours()) % 24
	minutes := int(uptime.Minutes()) % 60
	seconds := int(uptime.Seconds()) % 60

	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm %ds", days, hours, minutes, seconds)
	} else if hours > 0 {
		return fmt.Sprintf("%dh %dm %ds", hours, minutes, seconds)
	} else if minutes > 0 {
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	} else {
		return fmt.Sprintf("%ds", seconds)
	}
}

// formatVersion formats version string
func (s *StatusService) formatVersion(version string) string {
	if version == "" {
		return "unknown"
	}
	return version
}

// formatCommitHash formats git commit hash
func (s *StatusService) formatCommitHash(commit string) string {
	if commit == "" {
		return "unknown"
	}
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}

// Shutdown gracefully shuts down the status service
func (s *StatusService) Shutdown(ctx context.Context) error {
	s.logger.Info().Msg("Status service shutting down")
	return nil
}
