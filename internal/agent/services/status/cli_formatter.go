package status

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// CLIFormatter formats status information for command line display
type CLIFormatter struct {
	titleCaser cases.Caser
}

// NewCLIFormatter creates a new CLI formatter
func NewCLIFormatter() *CLIFormatter {
	return &CLIFormatter{
		titleCaser: cases.Title(language.English),
	}
}

// FormatSystemStatus formats complete system status for CLI display
func (f *CLIFormatter) FormatSystemStatus(status SystemStatus) string {
	var output strings.Builder

	// Header
	if runtime.GOOS == "windows" {
		output.WriteString("SenHub Agent Status\n")
	} else {
		output.WriteString("📊 SenHub Agent Status\n")
	}
	output.WriteString(strings.Repeat("=", 50) + "\n\n")

	// Agent Information
	output.WriteString(f.formatAgentInfo(status.Agent))
	output.WriteString("\n")

	// Health Status
	output.WriteString(f.formatHealthInfo(status.Health))
	output.WriteString("\n")

	// Connection Information
	output.WriteString(f.formatConnectionInfo(status.Connection))
	output.WriteString("\n")

	// Performance Metrics
	output.WriteString(f.formatPerformanceInfo(status.Performance))

	// Outputs that are configured but not running. Printed even though
	// the agent is otherwise healthy: it is the failure operators miss
	// (#826).
	if block := f.formatStrategyFailures(status.StrategyFailures); block != "" {
		output.WriteString("\n")
		output.WriteString(block)
	}

	// Running without a configuration watch. The agent collects and
	// exports normally, so nothing else in this view would say that an
	// edit will not be picked up (#850).
	if block := f.formatConfigWatch(status.ConfigWatch); block != "" {
		output.WriteString("\n")
		output.WriteString(block)
	}

	if block := f.formatRemovedOutputs(status.RemovedOutputs); block != "" {
		output.WriteString("\n")
		output.WriteString(block)
	}

	// The auto-update setting in force, which a server directive may have
	// overridden entirely; the operator would otherwise reason from the
	// local file alone.
	if block := f.formatUpdate(status.Update); block != "" {
		output.WriteString("\n")
		output.WriteString(block)
	}

	// Probe Status (only if we have probes)
	if len(status.Probes) > 0 {
		output.WriteString("\n")
		output.WriteString(f.FormatProbeStatuses(status.Probes))
	}

	return output.String()
}

// FormatBasicStatus formats basic status information for CLI display
func (f *CLIFormatter) FormatBasicStatus(health HealthInfo, agent AgentInfo) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("SenHub Agent Status\n")
	} else {
		output.WriteString("📊 SenHub Agent Status\n")
	}
	output.WriteString(strings.Repeat("=", 30) + "\n\n")

	// Basic health
	statusIcon := f.getHealthIcon(health.Status)
	output.WriteString(fmt.Sprintf("Status: %s %s\n", statusIcon, f.titleCaser.String(health.Status)))

	if health.Message != "" {
		output.WriteString(fmt.Sprintf("       %s\n", health.Message))
	}

	// Basic agent info
	output.WriteString(fmt.Sprintf("Version: %s (%s)\n", agent.Version, agent.Commit))
	output.WriteString(fmt.Sprintf("Platform: %s/%s\n", agent.OS, agent.Arch))

	return output.String()
}

// formatAgentInfo formats agent information section
func (f *CLIFormatter) formatAgentInfo(agent AgentInfo) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("Agent Information\n")
	} else {
		output.WriteString("🔧 Agent Information\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	output.WriteString(fmt.Sprintf("Version:    %s\n", agent.Version))
	output.WriteString(fmt.Sprintf("Commit:     %s\n", agent.Commit))
	if agent.CoreCommit != "" {
		output.WriteString(fmt.Sprintf("Core:       %s\n", agent.CoreCommit))
	}
	if agent.InstanceID != "" {
		output.WriteString(fmt.Sprintf("Instance:   %s\n", agent.InstanceID))
	}
	// Go version hidden for security reasons
	output.WriteString(fmt.Sprintf("Platform:   %s/%s\n", agent.OS, agent.Arch))

	if agent.BuildTime != "" {
		output.WriteString(fmt.Sprintf("Built:      %s\n", agent.BuildTime))
	}

	return output.String()
}

// formatStrategyFailures renders the configured strategies that are not
// running. Returns an empty string when every output started, so the
// nominal status view is unchanged.
func (f *CLIFormatter) formatStrategyFailures(failures []StrategyFailure) string {
	if len(failures) == 0 {
		return ""
	}

	var output strings.Builder
	if runtime.GOOS == "windows" {
		output.WriteString("Outputs NOT running\n")
	} else {
		output.WriteString("⚠️  Outputs NOT running\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")

	for _, failure := range failures {
		output.WriteString(fmt.Sprintf("%-12s %s\n", failure.Strategy+":", failure.Reason))
		if failure.Detail != "" {
			output.WriteString(fmt.Sprintf("             %s\n", failure.Detail))
		}
	}
	output.WriteString("\nThe agent is running; these outputs are not. Fix the configuration and restart.\n")
	return output.String()
}

// formatConfigWatch renders the degraded configuration watch. Returns
// an empty string when the configuration is watched, so the nominal
// status view is unchanged.
func (f *CLIFormatter) formatConfigWatch(watch *ConfigWatch) string {
	if watch == nil {
		return ""
	}

	var output strings.Builder
	if runtime.GOOS == "windows" {
		output.WriteString("Configuration NOT watched\n")
	} else {
		output.WriteString("⚠️  Configuration NOT watched\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	output.WriteString(fmt.Sprintf("%-12s %s\n", "reason:", watch.Reason))
	if watch.Detail != "" {
		output.WriteString(fmt.Sprintf("             %s\n", watch.Detail))
	}
	output.WriteString("\nCollection and export are unaffected. A configuration change will not be\npicked up on its own: restart the agent to apply one.\n")
	return output.String()
}

func (f *CLIFormatter) formatRemovedOutputs(removed []RemovedOutput) string {
	if len(removed) == 0 {
		return ""
	}

	var output strings.Builder
	if runtime.GOOS == "windows" {
		output.WriteString("Removed outputs still configured\n")
	} else {
		output.WriteString("⚠️  Removed outputs still configured\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	for _, entry := range removed {
		if entry.File != "" {
			output.WriteString(fmt.Sprintf("%-8s %s (removed in %s)\n", entry.Output, entry.File, entry.RemovedIn))
		} else if entry.NoLogOutput {
			output.WriteString(fmt.Sprintf("%-8s log_strategies of probe %q (removed in %s): its logs go to no output\n", entry.Output, entry.Probe, entry.RemovedIn))
		} else {
			output.WriteString(fmt.Sprintf("%-8s log_strategies of probe %q (removed in %s)\n", entry.Output, entry.Probe, entry.RemovedIn))
		}
		output.WriteString(fmt.Sprintf("         use %s\n", entry.Replacement))
	}
	output.WriteString("\nThese entries are ignored; every other output runs. Delete them from the configuration.\n")
	return output.String()
}

// formatUpdate renders the auto-update setting in force, nothing when the
// updater has not published once.
func (f *CLIFormatter) formatUpdate(u *UpdateInfo) string {
	if u == nil {
		return ""
	}
	source := "local file"
	if u.Source == "server" {
		source = "set by a server"
	}
	var output strings.Builder
	if u.Enabled {
		output.WriteString(fmt.Sprintf("Auto-update: enabled, target %s", u.Target))
		if u.IncludeBeta {
			output.WriteString(", beta channel")
		}
		output.WriteString(fmt.Sprintf(" (%s)\n", source))
	} else {
		output.WriteString(fmt.Sprintf("Auto-update: disabled (%s)\n", source))
	}
	if u.Paused {
		output.WriteString("  Paused by an extension: the periodic check does not run until it is resumed\n")
	}
	return output.String()
}

// formatHealthInfo formats health information section
func (f *CLIFormatter) formatHealthInfo(health HealthInfo) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("System Health\n")
	} else {
		output.WriteString("💚 System Health\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")

	statusIcon := f.getHealthIcon(health.Status)
	output.WriteString(fmt.Sprintf("Status:     %s %s\n", statusIcon, f.titleCaser.String(health.Status)))
	output.WriteString(fmt.Sprintf("Checked:    %s\n", health.Timestamp.Format("2006-01-02 15:04:05")))

	if health.Message != "" {
		output.WriteString(fmt.Sprintf("Message:    %s\n", health.Message))
	}

	return output.String()
}

// formatConnectionInfo formats connection information section
func (f *CLIFormatter) formatConnectionInfo(conn ConnectionInfo) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("Connection\n")
	} else {
		output.WriteString("🌐 Connection\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	output.WriteString(fmt.Sprintf("Source:     %s\n", f.formatSource(conn.Source)))
	output.WriteString(fmt.Sprintf("Status:     %s\n", f.formatConnectionStatus(conn.Status)))

	if conn.DashboardURL != "" {
		output.WriteString(fmt.Sprintf("Dashboard:  %s\n", conn.DashboardURL))
	}

	return output.String()
}

// formatPerformanceInfo formats performance metrics section
func (f *CLIFormatter) formatPerformanceInfo(perf PerformanceInfo) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("Performance\n")
	} else {
		output.WriteString("⚡ Performance\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	output.WriteString(fmt.Sprintf("Uptime:     %s\n", perf.Uptime))
	if perf.Measured {
		output.WriteString(fmt.Sprintf("Memory:     %.1f MB resident (Go heap %.1f MB)\n", perf.MemoryUsageMB, perf.HeapMB))
		output.WriteString(fmt.Sprintf("CPU:        %.1f%% of the machine\n", perf.CPUPercent))
	} else {
		output.WriteString(fmt.Sprintf("Memory:     %.1f MB Go heap (resident size unavailable)\n", perf.MemoryUsageMB))
	}
	output.WriteString(fmt.Sprintf("Goroutines: %d\n", perf.Goroutines))

	if perf.CacheEntries > 0 {
		output.WriteString(fmt.Sprintf("Cache:      %d entries\n", perf.CacheEntries))
	}

	return output.String()
}

// FormatProbeStatuses formats probe status section
func (f *CLIFormatter) FormatProbeStatuses(probes []ProbeStatus) string {
	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("Probes\n")
	} else {
		output.WriteString("🔍 Probes\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")

	if len(probes) == 0 {
		output.WriteString("No probes configured\n")
		return output.String()
	}

	// Summary line
	activeCount := 0
	errorCount := 0
	targetDownCount := 0
	totalMetrics := 0

	for _, probe := range probes {
		if probe.Status == "active" {
			activeCount++
		} else if probe.Status == "error" {
			errorCount++
		} else if probe.Status == "target_down" {
			targetDownCount++
		}
		totalMetrics += probe.MetricsCount
	}

	output.WriteString(fmt.Sprintf("Total: %d probes (%d active, %d errors, %d target down)\n",
		len(probes), activeCount, errorCount, targetDownCount))

	output.WriteString(fmt.Sprintf("Metrics: %d total\n\n", totalMetrics))

	// Individual probe details
	for _, probe := range probes {
		statusIcon := f.getProbeIcon(probe.Status)
		if statusIcon != "" {
			output.WriteString(fmt.Sprintf("  %s %s\n", statusIcon, probe.Name))
		} else {
			output.WriteString(fmt.Sprintf("  %s\n", probe.Name))
		}
		output.WriteString(fmt.Sprintf("     Status: %s\n", f.titleCaser.String(probe.Status)))
		output.WriteString(fmt.Sprintf("     Metrics: %d\n", probe.MetricsCount))

		if !probe.LastUpdate.IsZero() {
			timeSince := time.Since(probe.LastUpdate)
			output.WriteString(fmt.Sprintf("     Updated: %s ago\n", f.formatDuration(timeSince)))
		}

		if probe.LastError != "" {
			output.WriteString(fmt.Sprintf("     Error: %s\n", probe.LastError))
		}

		output.WriteString("\n")
	}

	return output.String()
}

// FormatOTLPInfo renders the OTLP self-metric snapshot for the CLI
// `agent status --otlp` view. Layout mirrors the dashboard card:
// Pipeline (counters), Store (size + log fill), Export (last/mean),
// Checkpoint (file + restore), Parallel (sub-batches).
//
// Returns an empty string when info is nil so callers can chain it
// unconditionally after FormatSystemStatus.
func (f *CLIFormatter) FormatOTLPInfo(info *OTLPInfo) string {
	if info == nil {
		return ""
	}

	var output strings.Builder

	if runtime.GOOS == "windows" {
		output.WriteString("OTLP Pipeline\n")
	} else {
		output.WriteString("📡 OTLP Pipeline\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")

	output.WriteString(fmt.Sprintf("Metrics pushed:    %d\n", info.Pipeline.MetricsPushedTotal))
	output.WriteString(fmt.Sprintf("Logs pushed:       %d\n", info.Pipeline.LogsPushedTotal))
	output.WriteString(fmt.Sprintf("Spans relayed:     %d\n", info.Pipeline.SpansRelayedTotal))
	output.WriteString(fmt.Sprintf("Logs relayed:      %d\n", info.Pipeline.LogsRelayedTotal))
	output.WriteString(fmt.Sprintf("Metrics relayed:   %d\n", info.Pipeline.MetricsRelayedTotal))
	output.WriteString(fmt.Sprintf("Export errors:     %d\n", info.Pipeline.ExportErrorsTotal))
	if len(info.Pipeline.ExportErrorsBySignal) > 0 {
		for _, signal := range sortedKeys(info.Pipeline.ExportErrorsBySignal) {
			output.WriteString(fmt.Sprintf("  by %-14s %d\n", signal+":", info.Pipeline.ExportErrorsBySignal[signal]))
		}
	}
	output.WriteString(fmt.Sprintf("Dropped:           %d\n", info.Pipeline.DroppedTotal))
	if len(info.Pipeline.DroppedByReason) > 0 {
		for _, reason := range sortedKeys(info.Pipeline.DroppedByReason) {
			output.WriteString(fmt.Sprintf("  by %-14s %d\n", reason+":", info.Pipeline.DroppedByReason[reason]))
		}
	}

	output.WriteString("\n")
	output.WriteString("Store size:        " + fmt.Sprintf("%d series", info.Store.Size) + "\n")
	output.WriteString(fmt.Sprintf("Log buffer fill:   %.1f%%\n", info.Store.LogBufferFillRatio*100))
	output.WriteString(fmt.Sprintf("Export last:       %s\n", formatMsDuration(info.ExportDuration.LastMs)))
	output.WriteString(fmt.Sprintf("Export mean:       %s\n", formatMsDuration(info.ExportDuration.MeanMs)))

	output.WriteString("\n")
	if runtime.GOOS == "windows" {
		output.WriteString("Checkpoint\n")
	} else {
		output.WriteString("💾 Checkpoint\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	if info.Checkpoint.SizeBytes == 0 && info.Checkpoint.LastSaveAgeSeconds == 0 && info.Checkpoint.RestoredEntries == 0 {
		output.WriteString("Disabled (no save observed)\n")
	} else {
		output.WriteString(fmt.Sprintf("Size:              %s\n", formatBytes(info.Checkpoint.SizeBytes)))
		if info.Checkpoint.LastSaveAgeSeconds > 0 {
			output.WriteString(fmt.Sprintf("Last save:         %s ago\n", formatSecDuration(info.Checkpoint.LastSaveAgeSeconds)))
		} else {
			output.WriteString("Last save:         never\n")
		}
		output.WriteString(fmt.Sprintf("Restored at boot:  %d entries\n", info.Checkpoint.RestoredEntries))
	}
	if info.Checkpoint.ErrorsTotal > 0 {
		output.WriteString(fmt.Sprintf("Errors:            %d\n", info.Checkpoint.ErrorsTotal))
		for _, stage := range sortedKeys(info.Checkpoint.ErrorsByStage) {
			output.WriteString(fmt.Sprintf("  at %-14s %d\n", stage+":", info.Checkpoint.ErrorsByStage[stage]))
		}
	}

	output.WriteString("\n")
	if runtime.GOOS == "windows" {
		output.WriteString("Parallel export\n")
	} else {
		output.WriteString("🔀 Parallel export\n")
	}
	output.WriteString(strings.Repeat("-", 30) + "\n")
	if info.Parallel.SubBatches <= 1 {
		output.WriteString(fmt.Sprintf("Sub-batches:       %d (single-batch path)\n", info.Parallel.SubBatches))
	} else {
		output.WriteString(fmt.Sprintf("Sub-batches:       %d (fan-out by probe)\n", info.Parallel.SubBatches))
	}

	return output.String()
}

func sortedKeys(m map[string]uint64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatBytes(b int64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatMsDuration(ms float64) string {
	if ms <= 0 {
		return "—"
	}
	if ms < 1000 {
		return fmt.Sprintf("%.0f ms", ms)
	}
	return fmt.Sprintf("%.2f s", ms/1000)
}

func formatSecDuration(secs float64) string {
	d := time.Duration(secs * float64(time.Second))
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
}

// Helper functions for icons and formatting

func (f *CLIFormatter) getHealthIcon(status string) string {
	// No icons on Windows due to compatibility issues
	if runtime.GOOS == "windows" {
		return ""
	}

	switch status {
	case "healthy":
		return "✅"
	case "degraded":
		return "⚠️"
	case "unhealthy":
		return "❌"
	default:
		return "❓"
	}
}

func (f *CLIFormatter) getProbeIcon(status string) string {
	// No icons on Windows due to compatibility issues
	if runtime.GOOS == "windows" {
		return ""
	}

	switch status {
	case "active":
		return "✅"
	case "inactive":
		return "⏸️"
	case "error":
		return "❌"
	case "target_down":
		return "⚠️"

	default:
		return "❓"
	}
}

func (f *CLIFormatter) formatSource(source string) string {
	switch source {
	case "remote_server":
		return "Remote server"
	case "local_config":
		return "Local configuration"
	case "unknown":
		return "Unknown"
	default:
		return source
	}
}

func (f *CLIFormatter) formatConnectionStatus(status string) string {
	switch status {
	case "connected":
		if runtime.GOOS == "windows" {
			return "Connected"
		}
		return "✅ Connected"
	case "disconnected":
		if runtime.GOOS == "windows" {
			return "Disconnected"
		}
		return "❌ Disconnected"
	case "local":
		if runtime.GOOS == "windows" {
			return "Local mode"
		}
		return "📁 Local mode"
	default:
		return status
	}
}

func (f *CLIFormatter) formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	} else if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	} else if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	} else {
		days := int(d.Hours()) / 24
		return fmt.Sprintf("%dd", days)
	}
}
