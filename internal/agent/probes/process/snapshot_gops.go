//go:build linux || windows || darwin

package process

import (
	"runtime"
	"sync"

	gops "github.com/shirou/gopsutil/v3/process"

	"senhub-agent.go/internal/agent/services/logger"
)

// kernelThreadNoticeOnce keeps the "kernel threads skipped" notice to one
// line per agent process, whatever the number of process probes, instead
// of one per collection cycle.
var kernelThreadNoticeOnce sync.Once

// listProcesses enumerates the processes through gopsutil and applies the
// name and user filters.
func listProcesses(cfg config, log *logger.ModuleLogger) ([]processSnapshot, error) {
	procs, err := gops.Processes()
	if err != nil {
		return nil, err
	}

	snaps := make([]processSnapshot, 0, len(procs))
	skippedKernelThreads := 0
	for _, p := range procs {
		// Kernel threads are dropped before any roll-up or top_n selection,
		// so they count nowhere: one name per CPU, disk and interrupt line.
		if !cfg.includeKernelThreads && isKernelThread(p.Pid, "/proc") {
			skippedKernelThreads++
			continue
		}
		snap, skip := snapshotProcess(p, cfg, log)
		if skip {
			continue
		}
		snaps = append(snaps, snap)
	}
	if skippedKernelThreads > 0 {
		kernelThreadNoticeOnce.Do(func() {
			log.Info().Int("skipped", skippedKernelThreads).Msg("Kernel threads not reported; set include_kernel_threads: true to report them")
		})
	}
	return snaps, nil
}

// snapshotProcess reads one process and returns (snap, skip).
// skip is true when the process should be excluded by filter or is gone.
func snapshotProcess(p *gops.Process, cfg config, log *logger.ModuleLogger) (processSnapshot, bool) {
	name, err := p.Name()
	if err != nil {
		return processSnapshot{}, true
	}

	if cfg.byName != nil && !cfg.byName.MatchString(name) {
		return processSnapshot{}, true
	}

	owner := ""
	if u, err := p.Username(); err == nil {
		owner = u
	}

	if cfg.byUser != "" && owner != cfg.byUser {
		return processSnapshot{}, true
	}

	var cpuUnread, memoryUnread, threadsUnread bool

	cpuPct, err := p.CPUPercent()
	if err != nil {
		log.Debug().Int32("pid", p.Pid).Err(err).Msg("CPUPercent unavailable")
		cpuPct = 0
		cpuUnread = true
	}

	var rss, vms uint64
	if mem, err := p.MemoryInfo(); err == nil && mem != nil {
		rss = mem.RSS
		vms = mem.VMS
	} else {
		log.Debug().Int32("pid", p.Pid).Err(err).Msg("MemoryInfo unavailable")
		memoryUnread = true
	}

	threads, err := p.NumThreads()
	if err != nil {
		log.Debug().Int32("pid", p.Pid).Err(err).Msg("NumThreads unavailable")
		threadsUnread = true
	}

	fds := int32(-1)
	if runtime.GOOS != "windows" {
		if n, err := p.NumFDs(); err == nil {
			fds = n
		}
	}

	createTime, _ := p.CreateTime()

	return processSnapshot{
		pid:        p.Pid,
		name:       rollUpName(name),
		owner:      owner,
		cpuPct:     cpuPct,
		rss:        rss,
		vms:        vms,
		threads:    threads,
		fds:        fds,
		createTime: createTime,

		cpuUnread:     cpuUnread,
		memoryUnread:  memoryUnread,
		threadsUnread: threadsUnread,
	}, false
}
