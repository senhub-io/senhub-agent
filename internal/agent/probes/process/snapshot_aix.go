//go:build aix

package process

import (
	"context"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/logger"
)

func listProcesses(cfg config, _ *logger.ModuleLogger) ([]processSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	defer cancel()
	return listProcessesFromPS(ctx, aixstat.ExecRunner(aixstat.DefaultTimeout), cfg, time.Now(), func(pid int32) (time.Time, bool) {
		return readPsinfoStart("/proc", pid)
	})
}
