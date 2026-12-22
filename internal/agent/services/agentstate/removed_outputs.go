package agentstate

import (
	"sort"
	"sync"
)

// RemovedOutput is one configuration entry ignored because its output was
// removed from the agent.
type RemovedOutput struct {
	Output      string
	File        string
	Probe       string
	RemovedIn   string
	Replacement string
	NoLogOutput bool
}

var removedOutputsState = struct {
	mu   sync.RWMutex
	list []RemovedOutput
}{}

// SetRemovedOutputs replaces the current removals and records an event only
// for entries that were not present in the previous list.
func SetRemovedOutputs(list []RemovedOutput) {
	sorted := append([]RemovedOutput(nil), list...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Output != sorted[j].Output {
			return sorted[i].Output < sorted[j].Output
		}
		if sorted[i].File != sorted[j].File {
			return sorted[i].File < sorted[j].File
		}
		return sorted[i].Probe < sorted[j].Probe
	})

	type removalKey struct {
		output string
		file   string
		probe  string
	}

	removedOutputsState.mu.Lock()
	defer removedOutputsState.mu.Unlock()

	previous := make(map[removalKey]struct{}, len(removedOutputsState.list))
	for _, entry := range removedOutputsState.list {
		previous[removalKey{output: entry.Output, file: entry.File, probe: entry.Probe}] = struct{}{}
	}
	removedOutputsState.list = sorted

	reported := map[removalKey]struct{}{}
	for _, entry := range sorted {
		key := removalKey{output: entry.Output, file: entry.File, probe: entry.Probe}
		if _, ok := previous[key]; ok {
			continue
		}
		if _, ok := reported[key]; ok {
			continue
		}
		reported[key] = struct{}{}

		location := entry.File
		if location == "" {
			location = "probe " + entry.Probe
		}
		message := "removed in " + entry.RemovedIn + ", ignored (" + location + "); use " + entry.Replacement
		if entry.NoLogOutput {
			message = "removed in " + entry.RemovedIn + "; probe " + entry.Probe + " now sends its logs to no output until log_strategies is set; use " + entry.Replacement
		}
		RecordEvent(EventWarn, EventKindOutput, entry.Output, message)
	}
}

// GetRemovedOutputs returns a snapshot of the current removals.
func GetRemovedOutputs() []RemovedOutput {
	removedOutputsState.mu.RLock()
	defer removedOutputsState.mu.RUnlock()
	if len(removedOutputsState.list) == 0 {
		return nil
	}
	return append([]RemovedOutput(nil), removedOutputsState.list...)
}

// ResetRemovedOutputsForTest clears the process-wide removal history.
func ResetRemovedOutputsForTest() {
	removedOutputsState.mu.Lock()
	removedOutputsState.list = nil
	removedOutputsState.mu.Unlock()
}
