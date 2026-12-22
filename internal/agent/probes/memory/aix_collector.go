package memory

import (
	"context"
	"fmt"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

type aixMemoryCollector struct {
	logger       *logger.Logger
	run          aixstat.Runner
	hostTags     func() ([]tags.Tag, error)
	failing      map[string]bool
	lastFaults   float64
	lastFaultsAt time.Time
	haveFaults   bool
}

func newAIXMemoryCollector(log *logger.Logger, run aixstat.Runner) *aixMemoryCollector {
	return &aixMemoryCollector{
		logger:   log,
		run:      run,
		hostTags: common.GetHostTags,
		failing:  make(map[string]bool),
	}
}

func (c *aixMemoryCollector) Collect(ts time.Time) ([]data_store.DataPoint, error) {
	hostTags, err := c.hostTags()
	if err != nil {
		return nil, fmt.Errorf("error getting host tags: %w", err)
	}

	points := make([]data_store.DataPoint, 0, 12)

	svmonOut, svmonErr := c.runAIXMemoryCommand("svmon", "-G", "-O", "unit=KB")
	var svmon aixstat.Svmon
	if svmonErr == nil {
		svmon, svmonErr = aixstat.ParseSvmonG(svmonOut)
	}

	if svmonErr == nil {
		c.reportAIXMemoryRecovery("svmon", false)

		total := svmon.Size
		free := svmon.Free
		cached := svmon.Pers + svmon.Clnt
		var used uint64
		// AIX retains file pages until memory is needed, so used memory excludes pers and clnt.
		if total >= free && cached <= total-free {
			used = total - free - cached
		}

		points = appendAIXMemoryPoint(points, "memory_total", ts, float64(total), hostTags)
		points = appendAIXMemoryPoint(points, "memory_used", ts, float64(used), hostTags)
		points = appendAIXMemoryPoint(points, "memory_free", ts, float64(free), hostTags)
		points = appendAIXMemoryPoint(points, "memory_cached", ts, float64(cached), hostTags)
		if total > 0 {
			points = appendAIXMemoryPoint(points, "memory_used_percent", ts, float64(used)/float64(total)*100, hostTags)
		}

		swapTotal := svmon.PgSpaceSize
		swapUsed := svmon.PgSpaceInuse
		var swapFree uint64
		if swapTotal >= swapUsed {
			swapFree = swapTotal - swapUsed
		}
		points = appendAIXMemoryPoint(points, "swap_total", ts, float64(swapTotal), hostTags)
		points = appendAIXMemoryPoint(points, "swap_used", ts, float64(swapUsed), hostTags)
		points = appendAIXMemoryPoint(points, "swap_free", ts, float64(swapFree), hostTags)
		if swapTotal > 0 {
			points = appendAIXMemoryPoint(points, "swap_used_percent", ts, float64(swapUsed)/float64(swapTotal)*100, hostTags)
		}
	} else {
		c.reportAIXMemoryFailure(
			"svmon",
			svmonErr,
			"AIX svmon failed; memory figures fall back to vmstat -v",
			true,
		)

		vmstatOut, vmstatErr := c.runAIXMemoryCommand("vmstat", "-v")
		var counts map[string]float64
		if vmstatErr == nil {
			counts, vmstatErr = aixstat.ParseCountList(vmstatOut)
		}
		if vmstatErr != nil {
			return nil, fmt.Errorf(
				"error collecting memory with svmon: %w; error collecting memory with vmstat -v fallback: %w",
				svmonErr,
				vmstatErr,
			)
		}

		total := counts["memory pages"] * aixstat.PageSize
		free := counts["free pages"] * aixstat.PageSize
		cached := counts["file pages"] * aixstat.PageSize
		used := total - free - cached
		if used < 0 {
			used = 0
		}

		points = appendAIXMemoryPoint(points, "memory_total", ts, total, hostTags)
		points = appendAIXMemoryPoint(points, "memory_used", ts, used, hostTags)
		points = appendAIXMemoryPoint(points, "memory_free", ts, free, hostTags)
		points = appendAIXMemoryPoint(points, "memory_cached", ts, cached, hostTags)
		if total > 0 {
			points = appendAIXMemoryPoint(points, "memory_used_percent", ts, used/total*100, hostTags)
		}

		lspsOut, lspsErr := c.runAIXMemoryCommand("lsps", "-s")
		var paging aixstat.PagingSpace
		if lspsErr == nil {
			paging, lspsErr = aixstat.ParseLspsS(lspsOut)
		}
		if lspsErr != nil {
			c.reportAIXMemoryFailure(
				"lsps",
				lspsErr,
				"AIX lsps failed; swap metrics are unavailable",
				true,
			)
		} else {
			c.reportAIXMemoryRecovery("lsps", false)

			swapTotal := float64(paging.TotalBytes)
			swapUsed := swapTotal * paging.UsedPercent / 100
			swapFree := swapTotal - swapUsed
			if swapFree < 0 {
				swapFree = 0
			}
			points = appendAIXMemoryPoint(points, "swap_total", ts, swapTotal, hostTags)
			points = appendAIXMemoryPoint(points, "swap_used", ts, swapUsed, hostTags)
			points = appendAIXMemoryPoint(points, "swap_free", ts, swapFree, hostTags)
			points = appendAIXMemoryPoint(points, "swap_used_percent", ts, paging.UsedPercent, hostTags)
		}
	}

	vmstatOut, vmstatErr := c.runAIXMemoryCommand("vmstat", "-s")
	var kernelCounts map[string]float64
	if vmstatErr == nil {
		kernelCounts, vmstatErr = aixstat.ParseCountList(vmstatOut)
	}
	if vmstatErr != nil {
		c.reportAIXMemoryFailure("vmstat -s", vmstatErr, "", false)
		return points, nil
	}
	c.reportAIXMemoryRecovery("vmstat -s", true)

	faults, ok := kernelCounts["total address trans. faults"]
	if ok {
		if c.haveFaults {
			elapsed := ts.Sub(c.lastFaultsAt).Seconds()
			if elapsed > 0 && faults >= c.lastFaults {
				rate := (faults - c.lastFaults) / elapsed
				points = appendAIXMemoryPoint(points, "memory_page_faults", ts, rate, hostTags)
			}
		}
		c.lastFaults = faults
		c.lastFaultsAt = ts
		c.haveFaults = true
	}

	return points, nil
}

func (c *aixMemoryCollector) Close() error {
	return nil
}

func (c *aixMemoryCollector) runAIXMemoryCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	defer cancel()
	return c.run(ctx, name, args...)
}

func (c *aixMemoryCollector) reportAIXMemoryFailure(source string, err error, warning string, warnOnce bool) {
	if c.failing[source] {
		c.logger.Debug().Str("source", source).Err(err).Msg("AIX metric source is still failing")
		return
	}

	c.failing[source] = true
	if warnOnce {
		c.logger.Warn().Str("source", source).Err(err).Msg(warning)
		return
	}
	c.logger.Debug().Str("source", source).Err(err).Msg("AIX metric source failed")
}

func (c *aixMemoryCollector) reportAIXMemoryRecovery(source string, debugOnly bool) {
	if !c.failing[source] {
		return
	}
	delete(c.failing, source)

	event := c.logger.Info()
	if debugOnly {
		event = c.logger.Debug()
	}
	event.Str("source", source).Msg("AIX metric source available again")
}

func appendAIXMemoryPoint(points []data_store.DataPoint, name string, ts time.Time, value float64, hostTags []tags.Tag) []data_store.DataPoint {
	return append(points, data_store.DataPoint{
		Name:      name,
		Timestamp: ts,
		Value:     value,
		Tags:      hostTags,
	})
}
