//go:build aix

package memory

import (
	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/probes/hostpoll"
	"senhub-agent.go/internal/agent/services/logger"
)

func newMemoryCollector(config map[string]interface{}, logger *logger.Logger) (hostpoll.Collector, error) {
	return newAIXMemoryCollector(logger, aixstat.ExecRunner(aixstat.DefaultTimeout)), nil
}
