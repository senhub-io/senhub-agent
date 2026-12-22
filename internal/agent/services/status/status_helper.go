package status

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/kardianos/service"

	"senhub-agent.go/internal/agent/services/logger"
)

// StatusHelper provides utilities for getting status information from CLI
type StatusHelper struct {
	logger *logger.ModuleLogger
	// scheme and host of the running agent's HTTP output; http and
	// localhost unless SetEndpoint says otherwise.
	scheme string
	host   string
}

// SetEndpoint points the helper at the address the HTTP output actually
// listens on. An output bound to one interface does not answer on
// localhost, and one serving TLS does not answer plain HTTP: both read as
// "the agent did not answer" while it ran (#969).
func (h *StatusHelper) SetEndpoint(scheme, host string) {
	if scheme != "" {
		h.scheme = scheme
	}
	if host != "" {
		h.host = host
	}
}

func (h *StatusHelper) baseURL(port int) string {
	scheme, host := h.scheme, h.host
	if scheme == "" {
		scheme = "http"
	}
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// client reads the agent's own endpoint. Its certificate is often
// self-signed and issued for a name, not for the address dialled, so it
// is not verified: the connection goes to this machine's own listener.
func (h *StatusHelper) client() *http.Client {
	c := &http.Client{Timeout: 5 * time.Second}
	if h.scheme == "https" {
		c.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // #nosec G402 - the agent's own local listener
	}
	return c
}

// NewStatusHelper creates a new status helper
func NewStatusHelper(baseLogger *logger.Logger) *StatusHelper {
	moduleLogger := logger.NewModuleLogger(baseLogger, "status.helper")

	return &StatusHelper{
		logger: moduleLogger,
	}
}

// GetServiceStatus gets the basic service status using kardianos/service
func (h *StatusHelper) GetServiceStatus(svc service.Service) (string, error) {
	status, err := svc.Status()
	if err != nil {
		return "unknown", err
	}

	switch status {
	case service.StatusUnknown:
		return "unknown", nil
	case service.StatusRunning:
		return "running", nil
	case service.StatusStopped:
		return "stopped", nil
	default:
		return fmt.Sprintf("status_%d", int(status)), nil
	}
}

// GetDetailedStatusFromHTTP attempts to get detailed status from running HTTP strategy
func (h *StatusHelper) GetDetailedStatusFromHTTP(agentKey string, port int) (*SystemStatus, error) {
	if agentKey == "" {
		return nil, fmt.Errorf("agent key required for detailed status")
	}

	// Try to connect to local HTTP endpoint
	url := fmt.Sprintf("%s/api/%s/info/system", h.baseURL(port), agentKey)

	h.logger.Debug().
		Str("url", url).
		Msg("Attempting to get detailed status from HTTP endpoint")

	client := h.client()

	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to HTTP endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Parse the HTTP strategy's system info response and convert to our format
	var httpResponse HTTPSystemInfoResponse
	if err := json.Unmarshal(body, &httpResponse); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// Convert to our SystemStatus format
	systemStatus := h.convertHTTPResponseToSystemStatus(httpResponse)

	// Enrich with individual probe status
	probes, err := h.GetDetailedProbeStatusFromHTTP(agentKey, port)
	if err != nil {
		h.logger.Warn().Err(err).Msg("Could not get detailed probe status, the probe list is empty")
		systemStatus.ProbesError = err.Error()
	} else {
		systemStatus.Probes = probes
	}

	h.logger.Debug().
		Int("probe_count", len(systemStatus.Probes)).
		Str("health", systemStatus.Health.Status).
		Msg("Successfully retrieved detailed status from HTTP endpoint")

	return &systemStatus, nil
}

// HTTPSystemInfoResponse matches the HTTP strategy's system info response
// This is a simplified version - in practice, we'd import the actual types
type HTTPSystemInfoResponse struct {
	Status     string `json:"status"`
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	CoreCommit string `json:"core_commit"`
	InstanceID string `json:"instance_id"`
	GoVersion  string `json:"go_version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	Port       int    `json:"port"`
	Uptime     string `json:"uptime"`
	Health     struct {
		Status    string            `json:"status"`
		Timestamp int64             `json:"timestamp"`
		Version   string            `json:"version"`
		Services  map[string]string `json:"services"`
	} `json:"health"`
	Cache struct {
		TotalMetrics int    `json:"total_metrics"`
		ProbeCount   int    `json:"probe_count"`
		TTL          string `json:"ttl"`
	} `json:"cache"`
	StrategyFailures []StrategyFailure `json:"strategy_failures"`
	ConfigWatch      *ConfigWatch      `json:"config_watch"`
	RemovedOutputs   []RemovedOutput   `json:"removed_outputs"`
	Resources        struct {
		MemoryUsageMB float64 `json:"memory_usage_mb"`
		HeapMB        float64 `json:"heap_mb"`
		CPUPercent    float64 `json:"cpu_percent"`
		Measured      bool    `json:"measured"`
		Goroutines    int     `json:"goroutines"`
	} `json:"resources"`
}

// convertHTTPResponseToSystemStatus converts HTTP strategy response to our format
func (h *StatusHelper) convertHTTPResponseToSystemStatus(httpResp HTTPSystemInfoResponse) SystemStatus {
	return SystemStatus{
		Health: HealthInfo{
			Status:    httpResp.Health.Status,
			Timestamp: time.Unix(httpResp.Health.Timestamp, 0),
		},
		Connection: ConnectionInfo{
			Source: "local_config",
			Status: "local",
		},
		StrategyFailures: httpResp.StrategyFailures,
		ConfigWatch:      httpResp.ConfigWatch,
		RemovedOutputs:   httpResp.RemovedOutputs,
		Probes:           nil, // Will be populated by caller via GetDetailedProbeStatusFromHTTP
		Performance: PerformanceInfo{
			Uptime:        httpResp.Uptime,
			MemoryUsageMB: httpResp.Resources.MemoryUsageMB,
			HeapMB:        httpResp.Resources.HeapMB,
			CPUPercent:    httpResp.Resources.CPUPercent,
			Measured:      httpResp.Resources.Measured,
			Goroutines:    httpResp.Resources.Goroutines,
			CacheEntries:  httpResp.Cache.TotalMetrics,
		},
		Agent: AgentInfo{
			Version:    httpResp.Version,
			Commit:     httpResp.Commit,
			CoreCommit: httpResp.CoreCommit,
			InstanceID: httpResp.InstanceID,
			GoVersion:  httpResp.GoVersion,
			OS:         httpResp.OS,
			Arch:       httpResp.Arch,
		},
	}
}

// OTLPInfo mirrors the JSON shape returned by /api/{agentkey}/info/otlp.
// Defined here (rather than importing from the http strategy) so the
// CLI doesn't pull in the entire HTTP-server package graph.
type OTLPInfo struct {
	Pipeline struct {
		MetricsPushedTotal   uint64            `json:"metrics_pushed_total"`
		LogsPushedTotal      uint64            `json:"logs_pushed_total"`
		SpansRelayedTotal    uint64            `json:"spans_relayed_total"`
		LogsRelayedTotal     uint64            `json:"logs_relayed_total"`
		MetricsRelayedTotal  uint64            `json:"metrics_relayed_total"`
		ExportErrorsTotal    uint64            `json:"export_errors_total"`
		ExportErrorsBySignal map[string]uint64 `json:"export_errors_by_signal"`
		DroppedTotal         uint64            `json:"dropped_total"`
		DroppedByReason      map[string]uint64 `json:"dropped_by_reason"`
	} `json:"pipeline"`
	Store struct {
		Size               int64   `json:"size"`
		LogBufferFillRatio float64 `json:"log_buffer_fill_ratio"`
	} `json:"store"`
	ExportDuration struct {
		LastMs float64 `json:"last_ms"`
		MeanMs float64 `json:"mean_ms"`
	} `json:"export_duration"`
	Checkpoint struct {
		SizeBytes          int64             `json:"size_bytes"`
		LastSaveAgeSeconds float64           `json:"last_save_age_seconds"`
		RestoredEntries    int64             `json:"restored_entries"`
		ErrorsTotal        uint64            `json:"errors_total"`
		ErrorsByStage      map[string]uint64 `json:"errors_by_stage"`
	} `json:"checkpoint"`
	Parallel struct {
		SubBatches int32 `json:"sub_batches"`
	} `json:"parallel"`
}

// GetOTLPInfoFromHTTP fetches the OTLP self-metric snapshot from the
// running agent's HTTP strategy. Returns an error if the agent is not
// reachable or the HTTP strategy is disabled.
func (h *StatusHelper) GetOTLPInfoFromHTTP(agentKey string, port int) (*OTLPInfo, error) {
	if agentKey == "" {
		return nil, fmt.Errorf("agent key required for OTLP info")
	}

	url := fmt.Sprintf("%s/api/%s/info/otlp", h.baseURL(port), agentKey)

	client := h.client()
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to HTTP endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var info OTLPInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("failed to parse OTLP info response: %w", err)
	}
	return &info, nil
}

// GetDetailedProbeStatusFromHTTP gets detailed probe information
func (h *StatusHelper) GetDetailedProbeStatusFromHTTP(agentKey string, port int) ([]ProbeStatus, error) {
	if agentKey == "" {
		return nil, fmt.Errorf("agent key required for probe status")
	}

	// Try to get probe information from HTTP endpoint
	url := fmt.Sprintf("%s/api/%s/info/probes", h.baseURL(port), agentKey)

	h.logger.Debug().
		Str("url", url).
		Msg("Attempting to get probe status from HTTP endpoint")

	client := h.client()

	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to HTTP endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP endpoint returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// /info/probes lists names in "probes" (the web console reads that)
	// and each probe's state in "details".
	var probeResponse struct {
		Probes       []string       `json:"probes"`
		ProbeMetrics map[string]int `json:"probe_metrics"`
		Details      []struct {
			Name         string `json:"name"`
			MetricsCount int    `json:"metrics_count"`
			LastUpdate   string `json:"last_update,omitempty"`
			Health       string `json:"health,omitempty"`
			LastError    string `json:"last_error,omitempty"`
		} `json:"details"`
	}

	if err := json.Unmarshal(body, &probeResponse); err != nil {
		return nil, fmt.Errorf("failed to parse probe response: %w", err)
	}

	probeStatuses := make([]ProbeStatus, 0, len(probeResponse.Probes))
	described := make(map[string]struct{}, len(probeResponse.Details))
	for _, probe := range probeResponse.Details {
		described[probe.Name] = struct{}{}
		status := "active"
		switch {
		case probe.LastError != "" || probe.Health == "failed":
			status = "error"
		case probe.MetricsCount == 0:
			status = "inactive"
		}

		var lastUpdate time.Time
		if probe.LastUpdate != "" {
			parsed, err := time.Parse(time.RFC3339, probe.LastUpdate)
			if err != nil {
				h.logger.Debug().Err(err).Str("probe", probe.Name).Str("value", probe.LastUpdate).Msg("Ignoring unparseable probe last_update")
			} else {
				lastUpdate = parsed
			}
		}

		probeStatuses = append(probeStatuses, ProbeStatus{
			Name:         probe.Name,
			Status:       status,
			MetricsCount: probe.MetricsCount,
			LastUpdate:   lastUpdate,
			LastError:    probe.LastError,
		})
	}
	// An agent that predates "details" only sends names and counts.
	for _, name := range probeResponse.Probes {
		if _, ok := described[name]; ok {
			continue
		}
		count := probeResponse.ProbeMetrics[name]
		status := "active"
		if count == 0 {
			status = "inactive"
		}
		probeStatuses = append(probeStatuses, ProbeStatus{Name: name, Status: status, MetricsCount: count})
	}

	h.logger.Debug().
		Int("probe_count", len(probeStatuses)).
		Msg("Successfully retrieved probe status from HTTP endpoint")

	return probeStatuses, nil
}
