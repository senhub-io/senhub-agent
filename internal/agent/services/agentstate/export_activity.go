package agentstate

import (
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// printable drops the control characters a receiver's binary error body
// can carry (a protobuf status echoed back), so the reason reads as text
// on the console and in the journal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

// Export activity is what the outputs page shows per strategy: when the
// last delivery succeeded, when the last one failed and why. The
// counters next door say how often; this says when, which is what an
// operator reads to decide whether the sink is alive right now.

// ExportActivity is the per-strategy delivery snapshot.
type ExportActivity struct {
	LastSuccess time.Time
	LastFailure time.Time
	LastError   string
	Successes   uint64
	Failures    uint64
	// failing is the delivery state itself rather than a comparison of the
	// two timestamps above: on Windows the clock ticks coarsely enough for
	// a success and a failure to share one instant, which made every
	// failure in a burst read as the first one.
	failing bool
}

var exportActivity = struct {
	mu sync.Mutex
	m  map[string]*ExportActivity
}{m: map[string]*ExportActivity{}}

func activityFor(strategy string) *ExportActivity {
	if strategy == "" {
		strategy = "unknown"
	}
	a, ok := exportActivity.m[strategy]
	if !ok {
		a = &ExportActivity{}
		exportActivity.m[strategy] = a
	}
	return a
}

// RecordExportSuccess notes one delivered batch. The first success after
// a failure is a transition worth an event; repeated successes are not.
func RecordExportSuccess(strategy string) {
	exportActivity.mu.Lock()
	a := activityFor(strategy)
	recovered := a.failing
	a.failing = false
	a.LastSuccess = time.Now()
	a.Successes++
	exportActivity.mu.Unlock()
	if recovered {
		RecordEvent(EventInfo, EventKindOutput, strategy, "export recovered")
	}
}

// RecordExportFailure notes one failed delivery with its (already
// redacted) reason. The first failure after a success is an event.
func RecordExportFailure(strategy, reason string) {
	reason = printable(reason)
	exportActivity.mu.Lock()
	a := activityFor(strategy)
	first := !a.failing
	a.failing = true
	a.LastFailure = time.Now()
	a.LastError = reason
	a.Failures++
	exportActivity.mu.Unlock()
	if first {
		RecordEvent(EventError, EventKindOutput, strategy, "export failed: "+reason)
	}
}

// PruneExportActivity drops the activity of strategies that are no
// longer configured. Without it, deleting a failing output would leave
// the console header saying "output failing" until the agent restarts.
func PruneExportActivity(configured []string) {
	keep := make(map[string]bool, len(configured))
	for _, name := range configured {
		keep[name] = true
	}
	exportActivity.mu.Lock()
	for key := range exportActivity.m {
		if !keep[strings.SplitN(key, "/", 2)[0]] {
			delete(exportActivity.m, key)
		}
	}
	exportActivity.mu.Unlock()
}

// FailingExports lists the strategies whose last delivery failed after
// their last success, sorted. A signal recorded as "<strategy>/<signal>"
// counts for its strategy.
func FailingExports() []string {
	exportActivity.mu.Lock()
	defer exportActivity.mu.Unlock()
	seen := map[string]bool{}
	for name, a := range exportActivity.m {
		if a.failing {
			seen[strings.SplitN(name, "/", 2)[0]] = true
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// GetExportActivities returns the snapshots recorded for a strategy and
// its signals ("<strategy>" and "<strategy>/<signal>"), keyed as stored.
func GetExportActivities(strategy string) map[string]ExportActivity {
	exportActivity.mu.Lock()
	defer exportActivity.mu.Unlock()
	out := map[string]ExportActivity{}
	for name, a := range exportActivity.m {
		if name == strategy || strings.HasPrefix(name, strategy+"/") {
			out[name] = *a
		}
	}
	return out
}

// GetExportActivity returns a copy of the snapshot for one strategy; the
// zero value when it never exported.
func GetExportActivity(strategy string) ExportActivity {
	exportActivity.mu.Lock()
	defer exportActivity.mu.Unlock()
	if a, ok := exportActivity.m[strategy]; ok {
		return *a
	}
	return ExportActivity{}
}

// ExportSuccess is the per-strategy (or per-signal) success count, with
// the signal split out of its "<strategy>/<signal>" key.
type ExportSuccess struct {
	Strategy string
	Signal   string
	Count    uint64
}

// GetExportSuccesses lists the keys that delivered at least one batch,
// sorted by strategy then signal.
func GetExportSuccesses() []ExportSuccess {
	exportActivity.mu.Lock()
	defer exportActivity.mu.Unlock()
	out := make([]ExportSuccess, 0, len(exportActivity.m))
	for key, a := range exportActivity.m {
		if a.Successes == 0 {
			continue
		}
		strategy, signal, _ := strings.Cut(key, "/")
		out = append(out, ExportSuccess{Strategy: strategy, Signal: signal, Count: a.Successes})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Strategy != out[j].Strategy {
			return out[i].Strategy < out[j].Strategy
		}
		return out[i].Signal < out[j].Signal
	})
	return out
}

// ResetExportActivityForTest clears the snapshots.
func ResetExportActivityForTest() {
	exportActivity.mu.Lock()
	exportActivity.m = map[string]*ExportActivity{}
	exportActivity.mu.Unlock()
}
