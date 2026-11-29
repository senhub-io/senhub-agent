package snmppoll

import "sync"

// walkTables are the topology tables whose failed walks are counted.
var walkTables = []string{"lldp", "cdp", "routes", "ifmib", "ipaddr", "fdb", "arp"}

// walkFailures counts failed topology walks per table since the start.
// Safe for concurrent use.
type walkFailures struct {
	mu     sync.Mutex
	counts map[string]uint64
}

// add increments the failure count for the given table by one,
// initializing the counts map on demand.
func (w *walkFailures) add(table string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.counts == nil {
		w.counts = make(map[string]uint64)
	}
	w.counts[table]++
}

// snapshot returns a copy of the current counts. Every table in
// walkTables is present, with 0 if it was never counted.
func (w *walkFailures) snapshot() map[string]uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap := make(map[string]uint64, len(walkTables))
	for _, t := range walkTables {
		snap[t] = w.counts[t]
	}
	return snap
}
