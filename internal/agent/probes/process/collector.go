//go:build linux || windows || darwin || aix

package process

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	gops "github.com/shirou/gopsutil/v3/process"
	"senhub-agent.go/internal/agent/probes/dbcommon"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

// processSnapshot holds one cycle of data for a single process.
type processSnapshot struct {
	pid        int32
	name       string
	owner      string
	cpuPct     float64 // 0-100, emitted as-is; OTel mapper derives the 0-1 ratio
	rss        uint64  // bytes
	vms        uint64  // bytes
	threads    int32
	fds        int32 // -1 on Windows / unsupported
	createTime int64 // Unix ms

	// A reading the OS refused is zero in the field above; these flags keep
	// that zero from being published as a measurement.
	cpuUnread     bool
	memoryUnread  bool
	threadsUnread bool
}

// kernelThreadNoticeOnce keeps the "kernel threads skipped" notice to one
// line per agent process, whatever the number of process probes, instead
// of one per collection cycle.
var kernelThreadNoticeOnce sync.Once

// getHostID returns the same host id the entity source uses, or "" when the
// host identity is not available yet.
func getHostID() string {
	if hi, err := common.GetHostIdentity(); err == nil {
		return hi.ID
	}
	return ""
}

// buildHostTags returns the probe's base tags with host.id taken from the same
// identity function the entity source uses.
func buildHostTags(hostID string) ([]tags.Tag, error) {
	baseTags, err := common.GetHostTags()
	if err != nil {
		return nil, fmt.Errorf("host tags: %w", err)
	}
	return addHostIDTag(baseTags, hostID), nil
}

func addHostIDTag(baseTags []tags.Tag, hostID string) []tags.Tag {
	out := make([]tags.Tag, 0, len(baseTags)+1)
	for _, t := range baseTags {
		if t.Key == "host.id" {
			continue
		}
		out = append(out, t)
	}
	if hostID != "" {
		out = append(out, tags.Tag{Key: "host.id", Value: hostID})
	}
	return out
}

func hostIdentityTags(hostID string) []tags.Tag {
	if hostID == "" {
		return nil
	}
	return []tags.Tag{{Key: "host.id", Value: hostID}}
}

func filterOutTag(in []tags.Tag, key string) []tags.Tag {
	out := make([]tags.Tag, 0, len(in))
	for _, t := range in {
		if t.Key != key {
			out = append(out, t)
		}
	}
	return out
}

func newCheckResultPoint(baseTags []tags.Tag, ts time.Time, err error) data_store.DataPoint {
	return data_store.DataPoint{
		Name:      dbcommon.CheckResultMetric,
		Timestamp: ts,
		Value:     float64(dbcommon.ClassifyError(err)),
		Tags:      append(append([]tags.Tag{}, baseTags...), tags.Tag{Key: "metric_type", Value: "status"}),
	}
}

// collect enumerates processes, applies filters, and builds datapoints. It
// also returns the filtered snapshot set so the caller can feed the entity
// rail from the same enumeration (no second pass over the process table).
func collect(ts time.Time, cfg config, log *logger.ModuleLogger) ([]data_store.DataPoint, []processSnapshot, error) {
	hostID := getHostID()
	baseTags, err := buildHostTags(hostID)
	if err != nil {
		return []data_store.DataPoint{newCheckResultPoint(hostIdentityTags(hostID), ts, err)}, nil, fmt.Errorf("host tags: %w", err)
	}
	return collectWithBaseTags(ts, cfg, log, baseTags)
}

func collectWithBaseTags(ts time.Time, cfg config, log *logger.ModuleLogger, baseTags []tags.Tag) ([]data_store.DataPoint, []processSnapshot, error) {
	hostname, _ := os.Hostname()

	procs, err := gops.Processes()
	if err != nil {
		return []data_store.DataPoint{newCheckResultPoint(baseTags, ts, err)}, nil, fmt.Errorf("listing processes: %w", err)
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

	if cfg.topByName() {
		snaps = topProcessNames(snaps, cfg.topN, cfg.topBy)
	} else if cfg.topN > 0 && len(snaps) > cfg.topN {
		snaps = topProcesses(snaps, cfg.topN, cfg.topBy)
	}

	points := make([]data_store.DataPoint, 0, len(snaps)*7+1)

	if cfg.detailed() {
		processEntityMode := cfg.byName != nil || cfg.byUser != ""
		for _, snap := range snaps {
			// Only processes the entity source would emit may carry the full
			// process identity keys {host.id, process.pid, process.creation.time}.
			includeHostID := processEntityMode && snap.createTime > 0
			processTags := buildProcessTags(baseTags, snap, hostname, includeHostID)
			points = appendProcessPoints(points, ts, snap, processTags)
		}
	}

	// The roll-up over the processes sharing a name. It is what an
	// unfiltered view reports instead of the per-process detail, and it
	// is what the native Zabbix agent reports in every case: a name is
	// stable where a process id is not.
	if cfg.aggregate || cfg.topByName() {
		points = appendRollUpPoints(points, ts, snaps, baseTags)
	}

	// The kernel's ceilings on what was just counted. Absent outside
	// Linux, and a failure here does not fail the collection.
	if maxFiles, maxProcs, kerr := kernelLimits(); kerr == nil {
		for _, m := range []struct {
			name  string
			value float64
		}{
			{"kernel_max_files", maxFiles},
			{"kernel_max_processes", maxProcs},
		} {
			points = append(points, data_store.DataPoint{
				Name:      m.name,
				Timestamp: ts,
				Value:     m.value,
				Tags:      baseTags,
			})
		}
	} else {
		log.Debug().Err(kerr).Msg("Kernel limits not available on this OS")
	}

	// Open login sessions. Not available everywhere, and a machine
	// where nobody is logged in reports zero, which is a fact — so the
	// value is sent whenever it could be read.
	if sessions, serr := loggedInSessions(); serr == nil {
		points = append(points, data_store.DataPoint{
			Name:      "users_logged_in",
			Timestamp: ts,
			Value:     sessions,
			Tags:      baseTags,
		})
	} else {
		log.Debug().Err(serr).Msg("Open login sessions not available")
	}

	// The handle table and the account database. Linux only; a fact
	// that cannot be read is logged and left out.
	signals, serrs := hostSecuritySignals()
	for _, sig := range signals {
		points = append(points, data_store.DataPoint{
			Name:      sig.name,
			Timestamp: ts,
			Value:     sig.value,
			Tags:      baseTags,
		})
	}
	for _, e := range serrs {
		log.Debug().Err(e).Msg("Host security signal not available")
	}

	points = append(points, newCheckResultPoint(baseTags, ts, nil))
	return points, snaps, nil
}

// hostSignal is one machine-wide reading, sent under the internal name
// its definition declares.
type hostSignal struct {
	name  string
	value float64
}

// rollUpName is the stable name a process is reported under. Linux kernel
// workqueue threads rename themselves as they pick up work
// ("kworker/1:1-ata_sff", "kworker/u4:0-writeback" then
// "kworker/u4:0-ext4-rsv-conversion" under the same pid), and the pool
// spawns and retires them. Reported as is, each name became a roll-up
// series, and in the per-process detail each renaming a new Zabbix item
// that got no second value. They are reported as "kworker"; a by_name
// filter still sees the real name.
func rollUpName(name string) string {
	if strings.HasPrefix(name, "kworker/") {
		return "kworker"
	}
	return name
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

// buildProcessTags constructs the per-process tag set.
func buildProcessTags(baseTags []tags.Tag, snap processSnapshot, hostname string, includeHostID bool) []tags.Tag {
	pt := append([]tags.Tag{}, baseTags...)
	if !includeHostID {
		pt = filterOutTag(pt, "host.id")
	}
	pt = append(pt,
		tags.Tag{Key: "process.pid", Value: strconv.Itoa(int(snap.pid))},
		tags.Tag{Key: "process.name", Value: snap.name},
	)
	// The second half of the entity's identity (#741). A pid alone is ambiguous
	// across reuse: the process that held pid 4242 this morning and the one
	// holding it now are different entities, and the creation instant is what
	// separates them — which is why it sits in the identity rather than in the
	// attributes. Stamping only the pid would ship a key that is right until a
	// process restarts, which is the worst moment to be wrong.
	if snap.createTime > 0 {
		pt = append(pt, tags.Tag{Key: "process.creation.time", Value: strconv.FormatInt(snap.createTime, 10)})
	}
	if snap.owner != "" {
		pt = append(pt, tags.Tag{Key: "process.owner", Value: snap.owner})
	}

	// OTel service.instance.id — identifies the running process uniquely
	// across the host without needing Toise or a custom entity type.
	serviceInstanceID := "process://" + hostname + "/" + snap.name + "/" + strconv.Itoa(int(snap.pid))
	pt = append(pt, tags.Tag{Key: "service.instance.id", Value: serviceInstanceID})

	return pt
}

// appendProcessPoints emits the per-process metric datapoints.
func appendProcessPoints(
	points []data_store.DataPoint,
	ts time.Time,
	snap processSnapshot,
	pt []tags.Tag,
) []data_store.DataPoint {
	// process.cpu.utilization — 0-100 percent; the OTel mapper derives
	// the 0-1 ratio from the "%" unit declared in process.yaml
	if !snap.cpuUnread {
		points = append(points, data_store.DataPoint{
			Name:      "process.cpu.utilization",
			Timestamp: ts,
			Value:     float64(snap.cpuPct),
			Tags:      pt,
		})
	}

	// process.memory.usage — RSS bytes, process.memory.virtual_memory_usage — VMS bytes
	if !snap.memoryUnread {
		points = append(points,
			data_store.DataPoint{
				Name:      "process.memory.usage",
				Timestamp: ts,
				Value:     float64(snap.rss),
				Tags:      pt,
			},
			data_store.DataPoint{
				Name:      "process.memory.virtual_memory_usage",
				Timestamp: ts,
				Value:     float64(snap.vms),
				Tags:      pt,
			})
	}

	// process.threads
	if !snap.threadsUnread {
		points = append(points, data_store.DataPoint{
			Name:      "process.threads",
			Timestamp: ts,
			Value:     float64(snap.threads),
			Tags:      pt,
		})
	}

	// process.open_file_descriptors — Linux only; skip on Windows (fds == -1)
	if snap.fds >= 0 {
		points = append(points, data_store.DataPoint{
			Name:      "process.open_file_descriptors",
			Timestamp: ts,
			Value:     float64(snap.fds),
			Tags:      pt,
		})
	}

	// process.uptime — seconds since creation
	if snap.createTime > 0 {
		uptimeS := ts.UnixMilli() - snap.createTime
		if uptimeS < 0 {
			uptimeS = 0
		}
		points = append(points, data_store.DataPoint{
			Name:      "process.uptime",
			Timestamp: ts,
			Value:     float64(uptimeS) / 1000.0,
			Tags:      pt,
		})
	}

	return points
}

// topProcesses keeps the n processes ranking highest on by: resident memory
// (the working set on Windows) for "memory", CPU otherwise.
func topProcesses(snaps []processSnapshot, n int, by string) []processSnapshot {
	sort.SliceStable(snaps, func(i, j int) bool {
		if by == topByMemory {
			return snaps[i].rss > snaps[j].rss
		}
		return snaps[i].cpuPct > snaps[j].cpuPct
	})
	return snaps[:n]
}

// topProcessNames keeps every process of the n process names ranking
// highest on by, the measure being summed over the processes sharing a
// name. Ties break on the name so the kept set does not depend on the
// order the operating system lists processes in.
func topProcessNames(snaps []processSnapshot, n int, by string) []processSnapshot {
	score := map[string]float64{}
	for _, s := range snaps {
		if by == topByMemory {
			score[s.name] += float64(s.rss)
		} else {
			score[s.name] += float64(s.cpuPct)
		}
	}
	names := make([]string, 0, len(score))
	for name := range score {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if score[names[i]] != score[names[j]] {
			return score[names[i]] > score[names[j]]
		}
		return names[i] < names[j]
	})
	if len(names) > n {
		names = names[:n]
	}
	keep := make(map[string]bool, len(names))
	for _, name := range names {
		keep[name] = true
	}
	kept := make([]processSnapshot, 0, len(snaps))
	for _, s := range snaps {
		if keep[s.name] {
			kept = append(kept, s)
		}
	}
	return kept
}

// appendRollUpPoints emits the per-name roll-up: a count, the summed CPU
// and the summed resident memory of the processes sharing a name. The
// series identity is the name alone.
func appendRollUpPoints(points []data_store.DataPoint, ts time.Time, snaps []processSnapshot, baseTags []tags.Tag) []data_store.DataPoint {
	type rollUp struct {
		count  int
		cpu    float64
		memory uint64
	}
	byName := map[string]*rollUp{}
	for _, snap := range snaps {
		r, ok := byName[snap.name]
		if !ok {
			r = &rollUp{}
			byName[snap.name] = r
		}
		r.count++
		r.cpu += snap.cpuPct
		r.memory += snap.rss
	}
	for name, r := range byName {
		aggTags := append([]tags.Tag{}, baseTags...)
		aggTags = append(aggTags, tags.Tag{Key: "process.name", Value: name})
		for _, m := range []struct {
			name  string
			value float64
		}{
			{"process.count", float64(r.count)},
			{"process.group.cpu.utilization", r.cpu},
			{"process.group.memory.usage", float64(r.memory)},
		} {
			points = append(points, data_store.DataPoint{
				Name:      m.name,
				Timestamp: ts,
				Value:     m.value,
				Tags:      aggTags,
			})
		}
	}
	return points
}
