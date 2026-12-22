//go:build aix

package logicaldisk

import (
	"context"
	"fmt"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/tags"
)

func (c *unixLogicalDiskCollector) collectDiskIO(ts time.Time, base []tags.Tag) ([]data_store.DataPoint, error) {
	run := c.runAIX
	if run == nil {
		run = aixstat.ExecRunner(aixstat.DefaultTimeout)
	}

	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	defer cancel()

	out, err := run(ctx, "iostat", "-d")
	if err != nil {
		return nil, fmt.Errorf("reading iostat: %w", err)
	}
	disks, err := aixstat.ParseIostatD(out)
	if err != nil {
		return nil, fmt.Errorf("reading iostat: %w", err)
	}
	return aixDiskIOPoints(disks, base, ts), nil
}
