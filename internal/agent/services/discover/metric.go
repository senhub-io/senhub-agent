package discover

import (
	"sync"
	"time"
)

// UncoveredMetric caches, in a non-blocking and race-free way, the counters
// produced by Classify: how many listeners are uncovered by probes, and how
// many are of unknown classification. Refreshes happen in the background
// (single-flight) so readers never block on slow I/O.
type UncoveredMetric struct {
	readListeners func() ([]Listener, error)
	appliedProbes func() []ProbeTarget
	cat           Catalog
	// localHost is re-read on every recompute, not frozen at construction, so
	// an address the host gains later is judged against the current identity.
	localHost func() LocalHost
	warn      func(error) // may be nil: no logging at all

	ttl    time.Duration // refresh a stale value in the background
	maxAge time.Duration // beyond this, report the value as unavailable
	now    func() time.Time

	mu         sync.Mutex
	uncovered  int
	unknown    int
	computedAt time.Time
	hasValue   bool
	computing  bool   // single-flight guard: at most one recompute goroutine
	lastErr    string // dedup key so a persistent error is logged only once
}

func NewUncoveredMetric(
	readListeners func() ([]Listener, error),
	appliedProbes func() []ProbeTarget,
	cat Catalog,
	warn func(error),
) *UncoveredMetric {
	return &UncoveredMetric{
		readListeners: readListeners,
		appliedProbes: appliedProbes,
		cat:           cat,
		localHost:     CurrentLocalHost,
		warn:          warn,
		ttl:           60 * time.Second,
		maxAge:        5 * time.Minute,
		now:           time.Now,
	}
}

// Uncovered returns the cached count of uncovered listeners. The second
// return value is false when no value fresher than maxAge is available.
func (m *UncoveredMetric) Uncovered() (int, bool) {
	uncovered, _, ok := m.snapshot()
	return uncovered, ok
}

// Unknown returns the cached count of listeners with unknown classification.
// The second return value is false when no value fresher than maxAge is
// available.
func (m *UncoveredMetric) Unknown() (int, bool) {
	_, unknown, ok := m.snapshot()
	return unknown, ok
}

// snapshot is the shared non-blocking read path for Uncovered and Unknown.
// It triggers a background refresh when the cached value is stale (older
// than ttl), but only if no refresh is already running (single-flight), so
// a slow Classify cannot pile up goroutines under read pressure. The
// returned ok flag reflects the maxAge policy: readers keep getting the
// last known counters while they age, up to maxAge, beyond which the
// metric is reported as unavailable rather than misleadingly fresh.
func (m *UncoveredMetric) snapshot() (uncovered int, unknown int, ok bool) {
	m.mu.Lock()
	t := m.now()
	stale := !m.hasValue || t.Sub(m.computedAt) >= m.ttl
	if stale && !m.computing {
		m.computing = true
		go m.recompute()
	}
	uncovered = m.uncovered
	unknown = m.unknown
	expired := !m.hasValue || t.Sub(m.computedAt) >= m.maxAge
	m.mu.Unlock()

	if expired {
		return 0, 0, false
	}
	return uncovered, unknown, true
}

// recompute refreshes the cached counters. It never holds the mutex while
// calling the injected functions, so readers stay non-blocking even when
// readListeners or Classify is slow. On error, the previous counters are
// kept and computedAt is left untouched, so the maxAge policy eventually
// flags the metric as unavailable instead of serving stale data forever.
func (m *UncoveredMetric) recompute() {
	defer func() {
		m.mu.Lock()
		m.computing = false
		m.mu.Unlock()
	}()

	listeners, err := m.readListeners()
	if err != nil {
		m.mu.Lock()
		// Log each distinct failure only once: a persistent error would
		// otherwise spam the log on every refresh cycle. lastErr is reset
		// on success so a recurring error after recovery is logged again.
		if m.warn != nil && err.Error() != m.lastErr {
			m.warn(err)
			m.lastErr = err.Error()
		}
		m.mu.Unlock()
		return
	}

	report := Classify(listeners, m.appliedProbes(), m.cat, m.localHost())

	m.mu.Lock()
	m.uncovered = report.UncoveredCount
	m.unknown = report.UnknownCount
	m.computedAt = m.now()
	m.hasValue = true
	m.lastErr = ""
	m.mu.Unlock()
}
