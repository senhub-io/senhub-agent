package extensionhost

import (
	"fmt"
	"regexp"

	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/logger"
)

var debugWindowProbeTypePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

var _ extension.DebugWindowHost = (*host)(nil)

func (h *host) OpenDebugWindow(probeTypes []string) error {
	if len(probeTypes) > 64 {
		return fmt.Errorf("too many probe types %q: at most 64 are allowed", probeTypes)
	}
	prefixes := make([]string, 0, len(probeTypes))
	for _, probeType := range probeTypes {
		if !debugWindowProbeTypePattern.MatchString(probeType) {
			return fmt.Errorf("invalid probe type %q", probeType)
		}
		if logger.DebugWindowExcluded("probe." + probeType) {
			return fmt.Errorf("probe type %q is never raised by a debug window: its debug lines carry raw content", probeType)
		}
		prefixes = append(prefixes, "probe."+probeType)
	}
	logger.SetDebugWindow(prefixes)
	return nil
}

func (h *host) CloseDebugWindow() {
	logger.ClearDebugWindow()
}

func (h *host) DebugWindowExcludedModules() []string {
	return logger.DebugWindowExcludedModules()
}
