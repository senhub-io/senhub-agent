package cpu

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shirou/gopsutil/v3/load"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

// aixCPUCollector reads the CPU of an AIX logical partition (LPAR) from lparstat, vmstat -s and ps.
type aixCPUCollector struct {
	logger   *logger.Logger
	run      aixstat.Runner
	hostTags func() ([]tags.Tag, error)
	loadAvg  func() (*load.AvgStat, error)
	// failing remembers the sources that failed on the previous cycle, so a source that keeps failing
	// is reported at Warn once, then at Debug until it answers again (then one Info line "... available again").
	failing map[string]bool

	lastKernel   map[string]float64
	lastKernelAt time.Time
}

func newAIXCPUCollector(log *logger.Logger, run aixstat.Runner) *aixCPUCollector {
	return &aixCPUCollector{
		logger:     log,
		run:        run,
		hostTags:   common.GetHostTags,
		loadAvg:    load.Avg,
		failing:    make(map[string]bool),
		lastKernel: make(map[string]float64),
	}
}

func (c *aixCPUCollector) Collect(ts time.Time) ([]data_store.DataPoint, error) {
	baseTags, err := c.hostTags()
	if err != nil {
		return nil, fmt.Errorf("error getting host tags: %w", err)
	}

	var points []data_store.DataPoint
	lparTags := cloneAIXCPUTags(baseTags)
	// The partition's type and mode come from the sample; without them the
	// virtual processor count would be sent under another series.
	haveLPARTags := false

	out, err := c.runAIXCommand("lparstat", "1", "1")
	if err != nil {
		c.sourceFailed("lparstat", err)
	} else {
		lpar, parseErr := aixstat.ParseLparstat(out)
		if parseErr != nil {
			c.sourceFailed("lparstat", fmt.Errorf("parse lparstat output: %w", parseErr))
		} else {
			c.sourceRecovered("lparstat")
			haveLPARTags = true
			lparTags = cloneAIXCPUTags(baseTags)
			if lpar.Type != "" {
				lparTags = append(lparTags, tags.Tag{Key: "lpar_type", Value: lpar.Type})
			}
			if lpar.Mode != "" {
				lparTags = append(lparTags, tags.Tag{Key: "lpar_mode", Value: lpar.Mode})
			}

			user, hasUser := lpar.Columns["%user"]
			system, hasSystem := lpar.Columns["%sys"]
			iowait, hasIOWait := lpar.Columns["%wait"]
			idle, hasIdle := lpar.Columns["%idle"]

			if hasUser {
				points = appendAIXCPUPoint(points, "cpu_user", ts, user, baseTags)
			}
			if hasSystem {
				points = appendAIXCPUPoint(points, "cpu_system", ts, system, baseTags)
			}
			if hasIOWait {
				points = appendAIXCPUPoint(points, "cpu_iowait", ts, iowait, baseTags)
			}
			if hasIdle {
				points = appendAIXCPUPoint(points, "cpu_idle", ts, idle, baseTags)
			}
			if hasUser && hasSystem {
				usage := user + system
				if usage < 0 {
					usage = 0
				} else if usage > 100 {
					usage = 100
				}
				points = appendAIXCPUPoint(points, "cpu_usage_total", ts, usage, baseTags)
			}
			if lpar.LCPU > 0 {
				points = appendAIXCPUPoint(points, "cpu_count", ts, float64(lpar.LCPU), baseTags)
			}

			if value, ok := lpar.Columns["physc"]; ok {
				points = appendAIXCPUPoint(points, "cpu_lpar_physc", ts, value, lparTags)
			}
			if value, ok := lpar.Columns["%entc"]; ok {
				points = appendAIXCPUPoint(points, "cpu_lpar_entc", ts, value, lparTags)
			}
			if value, ok := lpar.Columns["lbusy"]; ok {
				points = appendAIXCPUPoint(points, "cpu_lpar_lbusy", ts, value, lparTags)
			}
			if value, ok := lpar.Columns["app"]; ok {
				points = appendAIXCPUPoint(points, "cpu_lpar_pool_idle", ts, value, lparTags)
			}
			if lpar.HasEntitlement {
				points = appendAIXCPUPoint(points, "cpu_lpar_entitlement", ts, lpar.Entitlement, lparTags)
			}
			if lpar.HasPoolSize {
				points = appendAIXCPUPoint(points, "cpu_lpar_pool_size", ts, lpar.PoolSize, lparTags)
			}
			if lpar.SMT > 0 {
				points = appendAIXCPUPoint(points, "cpu_lpar_smt", ts, float64(lpar.SMT), lparTags)
			}
		}
	}

	infoOut, infoErr := c.runAIXCommand("lparstat", "-i")
	if infoErr != nil {
		c.sourceFailed("lparstat -i", infoErr)
	} else {
		info, parseErr := aixstat.ParseLparstatInfo(infoOut)
		if parseErr != nil {
			c.sourceFailed("lparstat -i", fmt.Errorf("parse lparstat -i output: %w", parseErr))
		} else {
			c.sourceRecovered("lparstat -i")
			if info.HasOnlineVirtualCPUs && haveLPARTags {
				points = appendAIXCPUPoint(points, "cpu_lpar_vcpus", ts, float64(info.OnlineVirtualCPUs), lparTags)
			}
		}
	}

	avg, loadErr := c.loadAvg()
	if loadErr != nil {
		c.sourceFailed("load average", fmt.Errorf("get load average: %w", loadErr))
	} else if avg == nil {
		c.sourceFailed("load average", errors.New("load average returned no data"))
	} else {
		c.sourceRecovered("load average")
		points = appendAIXCPUPoint(points, "cpu_load1", ts, avg.Load1, baseTags)
		points = appendAIXCPUPoint(points, "cpu_load5", ts, avg.Load5, baseTags)
		points = appendAIXCPUPoint(points, "cpu_load15", ts, avg.Load15, baseTags)
	}

	psOut, psErr := c.runAIXCommand("ps", "-e", "-o", "pid")
	if psErr != nil {
		c.sourceFailed("ps", psErr)
	} else {
		c.sourceRecovered("ps")
		points = appendAIXCPUPoint(points, "cpu_processes_total", ts, float64(aixstat.CountProcesses(psOut)), baseTags)
	}

	kernelOut, kernelErr := c.runAIXCommand("vmstat", "-s")
	if kernelErr != nil {
		c.sourceFailed("vmstat -s", kernelErr)
	} else {
		current, parseErr := aixstat.ParseCountList(kernelOut)
		if parseErr != nil {
			c.sourceFailed("vmstat -s", fmt.Errorf("parse vmstat -s output: %w", parseErr))
		} else {
			c.sourceRecovered("vmstat -s")
			elapsed := ts.Sub(c.lastKernelAt).Seconds()
			if rate, ok := aixCPUCounterRate(current, c.lastKernel, "cpu context switches", elapsed); ok {
				points = appendAIXCPUPoint(points, "cpu_context_switches", ts, rate, baseTags)
			}
			if rate, ok := aixCPUCounterRate(current, c.lastKernel, "device interrupts", elapsed); ok {
				points = appendAIXCPUPoint(points, "cpu_interrupts", ts, rate, baseTags)
			}
			c.lastKernel = current
			c.lastKernelAt = ts
		}
	}

	if len(points) == 0 {
		return nil, errors.New("failed to collect any CPU metrics")
	}
	return points, nil
}

func (c *aixCPUCollector) Close() error {
	return nil
}

func (c *aixCPUCollector) runAIXCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	defer cancel()

	out, err := c.run(ctx, name, args...)
	if err != nil {
		return nil, fmt.Errorf("run %s: %w", name, err)
	}
	return out, nil
}

func (c *aixCPUCollector) sourceFailed(source string, err error) {
	if c.failing == nil {
		c.failing = make(map[string]bool)
	}
	if c.failing[source] {
		c.logger.Debug().Str("source", source).Err(err).Msg("CPU metric source still failing")
		return
	}
	c.logger.Warn().Str("source", source).Err(err).Msg("CPU metric source failed")
	c.failing[source] = true
}

func (c *aixCPUCollector) sourceRecovered(source string) {
	if !c.failing[source] {
		return
	}
	c.logger.Info().Str("source", source).Msg("CPU metric source available again")
	c.failing[source] = false
}

func appendAIXCPUPoint(points []data_store.DataPoint, name string, ts time.Time, value float64, pointTags []tags.Tag) []data_store.DataPoint {
	return append(points, data_store.DataPoint{
		Name:      name,
		Timestamp: ts,
		Value:     value,
		Tags:      pointTags,
	})
}

func cloneAIXCPUTags(source []tags.Tag) []tags.Tag {
	return append([]tags.Tag(nil), source...)
}

func aixCPUCounterRate(current, previous map[string]float64, key string, elapsed float64) (float64, bool) {
	currentValue, ok := current[key]
	if !ok {
		return 0, false
	}
	previousValue, ok := previous[key]
	if !ok || elapsed <= 0 || currentValue < previousValue {
		return 0, false
	}
	return (currentValue - previousValue) / elapsed, true
}
