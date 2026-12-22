//go:build aix

package cpu

import (
	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/probes/hostpoll"
	"senhub-agent.go/internal/agent/services/logger"
)

func newCPUCollector(config map[string]interface{}, logger *logger.Logger) (hostpoll.Collector, error) {
	return newAIXCPUCollector(logger, aixstat.ExecRunner(aixstat.DefaultTimeout)), nil
}
