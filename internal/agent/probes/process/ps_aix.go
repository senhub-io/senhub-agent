//go:build linux || windows || darwin || aix

package process

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
)

// psinfoStartOffset is where pr_start (a 64-bit seconds field followed by a 32-bit nanoseconds field,
// big-endian) sits in the AIX 64-bit psinfo_t of /proc/<pid>/psinfo (sys/procfs.h).
const psinfoStartOffset = 112

func psinfoStart(data []byte) (time.Time, bool) {
	if len(data) < psinfoStartOffset+12 {
		return time.Time{}, false
	}

	seconds := int64(binary.BigEndian.Uint64(data[psinfoStartOffset : psinfoStartOffset+8]))
	if seconds <= 0 {
		return time.Time{}, false
	}
	nanoseconds := int64(binary.BigEndian.Uint32(data[psinfoStartOffset+8 : psinfoStartOffset+12]))

	return time.Unix(seconds, nanoseconds), true
}

func readPsinfoStart(procRoot string, pid int32) (time.Time, bool) {
	path := filepath.Join(procRoot, strconv.FormatInt(int64(pid), 10), "psinfo")
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	return psinfoStart(data)
}

// startTolerance is how far the psinfo start time may sit from now-minus-elapsed before it is distrusted.
const startTolerance = 2 * time.Minute

// processStart prefers the exact psinfo value because an elapsed-derived start moves when ps rounds it.
func processStart(now time.Time, elapsed time.Duration, fromPsinfo time.Time, havePsinfo bool) int64 {
	estimated := now.Add(-elapsed)
	if havePsinfo {
		delta := fromPsinfo.Sub(estimated)
		if delta >= -startTolerance && delta <= startTolerance {
			return fromPsinfo.UnixMilli()
		}
	}
	return estimated.Truncate(time.Second).UnixMilli()
}

func listProcessesFromPS(ctx context.Context, run aixstat.Runner, cfg config, now time.Time, startOf func(pid int32) (time.Time, bool)) ([]processSnapshot, error) {
	out, err := run(ctx, "ps", aixstat.PsArgs()...)
	if err != nil {
		return nil, fmt.Errorf("running ps: %w", err)
	}

	processes := aixstat.ParsePs(out)
	snapshots := make([]processSnapshot, 0, len(processes))
	for _, p := range processes {
		if cfg.byName != nil && !cfg.byName.MatchString(p.Command) {
			continue
		}
		if cfg.byUser != "" && cfg.byUser != p.User {
			continue
		}

		var fromPsinfo time.Time
		var havePsinfo bool
		if startOf != nil {
			fromPsinfo, havePsinfo = startOf(p.PID)
		}

		snapshots = append(snapshots, processSnapshot{
			pid:        p.PID,
			name:       rollUpName(p.Command),
			owner:      p.User,
			cpuPct:     p.CPUPercent,
			rss:        p.RSSBytes,
			vms:        p.VSZBytes,
			threads:    p.Threads,
			fds:        -1,
			createTime: processStart(now, p.Elapsed, fromPsinfo, havePsinfo),
		})
	}

	return snapshots, nil
}
