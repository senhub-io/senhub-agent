package otlp

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
)

// oldest returns the queued unit count and oldest batch timestamp.
func (q *diskQueue) oldest() (int, time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.records == 0 {
		return 0, time.Time{}
	}
	return q.records, q.oldestAt
}

// queuePending summarizes the queues currently held by the strategy.
func (s *OTLPSyncStrategy) queuePending() (int, time.Time) {
	var items int
	var oldest time.Time

	add := func(count int, at time.Time) {
		items += count
		if !at.IsZero() && (oldest.IsZero() || at.Before(oldest)) {
			oldest = at
		}
	}

	if s.logsQueue != nil {
		count, at := s.logsQueue.oldest()
		add(count, at)
	}

	for _, channel := range []*wireChannel{s.metricsChan, s.tracesChan, s.logsRelayChan} {
		if channel == nil || channel.queue == nil {
			continue
		}
		count, at := channel.queue.oldest()
		add(count, at)
	}

	return items, oldest
}

const queueScanTTL = time.Minute

type queueScan struct {
	at     time.Time
	items  int
	oldest time.Time
}

var (
	queueScanMu    sync.Mutex
	queueScanCache = map[string]queueScan{}
)

// ScanQueuedOnDisk reports queued units and the oldest timestamp from disk.
func ScanQueuedOnDisk(params map[string]any) (int, time.Time, bool) {
	cfg, err := ParseConfig(configuration.StorageConfigParams(params))
	if err != nil || !cfg.Persistence.anyQueue() {
		return 0, time.Time{}, false
	}

	type scanSpec struct {
		dir     string
		prefix  string
		ext     string
		maxAge  time.Duration
		inspect func(string) (time.Time, int, error)
	}

	var specs []scanSpec

	if path := cfg.Persistence.logsQueuePath(); path != "" {
		specs = append(specs,
			scanSpec{
				dir:    filepath.Join(path, logsQueueDirName),
				prefix: "log",
				ext:    ".json",
				maxAge: cfg.Persistence.LogsQueueMaxAge,
				inspect: func(path string) (time.Time, int, error) {
					batch, err := (&logsQueue{}).readBatchFile(path)
					if err != nil {
						return time.Time{}, 0, err
					}
					return batch.SavedAt, len(batch.Records), nil
				},
			},
			scanSpec{
				dir:     filepath.Join(path, logsRelayQueueDirName),
				prefix:  "logrelay",
				ext:     wireQueueExt,
				maxAge:  cfg.Persistence.LogsQueueMaxAge,
				inspect: readWireHeader,
			},
		)
	}

	if path := cfg.Persistence.metricsQueuePath(); path != "" {
		specs = append(specs, scanSpec{
			dir:     filepath.Join(path, metricsQueueDirName),
			prefix:  "metric",
			ext:     wireQueueExt,
			maxAge:  cfg.Persistence.MetricsQueueMaxAge,
			inspect: readWireHeader,
		})
	}

	if path := cfg.Persistence.tracesQueuePath(); path != "" {
		specs = append(specs, scanSpec{
			dir:     filepath.Join(path, tracesQueueDirName),
			prefix:  "trace",
			ext:     wireQueueExt,
			maxAge:  cfg.Persistence.TracesQueueMaxAge,
			inspect: readWireHeader,
		})
	}

	dirs := make([]string, 0, len(specs))
	for _, spec := range specs {
		dirs = append(dirs, spec.dir)
	}
	cacheKey := strings.Join(dirs, "\n")

	queueScanMu.Lock()
	if cached, ok := queueScanCache[cacheKey]; ok && time.Since(cached.at) < queueScanTTL {
		queueScanMu.Unlock()
		return cached.items, cached.oldest, true
	}
	queueScanMu.Unlock()

	var items int
	var oldest time.Time

	for _, spec := range specs {
		entries, err := os.ReadDir(spec.dir)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() ||
				!strings.HasPrefix(name, spec.prefix+"-") ||
				!strings.HasSuffix(name, spec.ext) {
				continue
			}

			savedAt, units, err := spec.inspect(filepath.Join(spec.dir, name))
			if err != nil {
				continue
			}
			if spec.maxAge > 0 && !savedAt.IsZero() && time.Since(savedAt) > spec.maxAge {
				continue
			}

			items += units
			if !savedAt.IsZero() && (oldest.IsZero() || savedAt.Before(oldest)) {
				oldest = savedAt
			}
		}
	}

	queueScanMu.Lock()
	queueScanCache[cacheKey] = queueScan{
		at:     time.Now(),
		items:  items,
		oldest: oldest,
	}
	queueScanMu.Unlock()

	return items, oldest, true
}

// resetQueueScanCacheForTest clears all cached queue scans.
func resetQueueScanCacheForTest() {
	queueScanMu.Lock()
	queueScanCache = map[string]queueScan{}
	queueScanMu.Unlock()
}
