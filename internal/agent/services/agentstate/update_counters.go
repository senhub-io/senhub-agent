package agentstate

import "sync"

// updateRejected counts self-update attempts refused by the artifact
// verification layer, labelled by reason (signature, version or edition
// of the file). A nonzero value on a fleet host is either a
// mis-published release or an attempted supply-chain tamper — both
// need eyes (#266).
var updateRejected = struct {
	mu sync.Mutex
	m  map[string]uint64
}{m: map[string]uint64{}}

// IncrementUpdateRejected records one refused self-update attempt.
func IncrementUpdateRejected(reason string) {
	updateRejected.mu.Lock()
	updateRejected.m[reason]++
	updateRejected.mu.Unlock()
}

// GetUpdateRejectedByReason returns a copy of the per-reason counts.
func GetUpdateRejectedByReason() map[string]uint64 {
	updateRejected.mu.Lock()
	defer updateRejected.mu.Unlock()
	out := make(map[string]uint64, len(updateRejected.m))
	for k, v := range updateRejected.m {
		out[k] = v
	}
	return out
}

// ResetUpdateRejectedForTest clears the counters. Test-only.
func ResetUpdateRejectedForTest() {
	updateRejected.mu.Lock()
	updateRejected.m = map[string]uint64{}
	updateRejected.mu.Unlock()
}

// updateAvailability remembers the outcome of the last completed update
// check: the version the release server offers and whether it is newer
// than the running one. On Linux the daemon does not install itself, so
// this is what lets an operator alert on a fleet falling behind.
var updateAvailability = struct {
	mu      sync.Mutex
	offered string
	newer   bool
	known   bool
}{}

// SetUpdateAvailability records the result of a completed update check.
// An empty offered version leaves the previous state untouched, so a
// failed or disabled check never clears a known result.
func SetUpdateAvailability(offered string, newer bool) {
	if offered == "" {
		return
	}
	updateAvailability.mu.Lock()
	updateAvailability.offered = offered
	updateAvailability.newer = newer
	updateAvailability.known = true
	updateAvailability.mu.Unlock()
}

// GetUpdateAvailability returns the last recorded check. known is false
// until the first successful check.
func GetUpdateAvailability() (offered string, newer bool, known bool) {
	updateAvailability.mu.Lock()
	defer updateAvailability.mu.Unlock()
	return updateAvailability.offered, updateAvailability.newer, updateAvailability.known
}

// ClearUpdateAvailability forgets the last check, so the gauge disappears
// instead of repeating a result the agent no longer checks.
func ClearUpdateAvailability() {
	updateAvailability.mu.Lock()
	updateAvailability.offered = ""
	updateAvailability.newer = false
	updateAvailability.known = false
	updateAvailability.mu.Unlock()
}

// ResetUpdateAvailabilityForTest clears the recorded check. Test-only.
func ResetUpdateAvailabilityForTest() { ClearUpdateAvailability() }
