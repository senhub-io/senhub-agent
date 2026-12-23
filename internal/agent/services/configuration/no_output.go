package configuration

import (
	"fmt"

	"senhub-agent.go/internal/agent/services/extension"
)

// KeptReachableBy returns the name of the first registered extension that
// keeps the agent reachable without an output, or "" when there is none.
func KeptReachableBy(data LocalConfigurationData) string {
	for _, e := range extension.Registered() {
		if e.RunsWithoutOutput == nil {
			continue
		}
		block, present := ExtensionBlockOf(data, e.ConfigBlock)
		if e.RunsWithoutOutput(block, present) {
			return e.Name
		}
	}
	return ""
}

func (lc *LocalConfiguration) checkOutputKept(data *LocalConfigurationData, restoring bool) error {
	// A running agent keeps its last output on an ordinary reload.
	if len(data.Storage) > 0 || !lc.started.Load() || restoring || len(lc.snapshot().Storage) == 0 {
		return nil
	}
	return fmt.Errorf("%w: the configuration in force stays; send an output from the server or put the local file back", extension.ErrNoOutput)
}

func (lc *LocalConfiguration) announceOutputs() {
	if !lc.started.Load() {
		return
	}
	none := len(lc.snapshot().Storage) == 0
	if lc.withoutOutput.Swap(none) == none {
		return
	}
	if none {
		lc.logger.Warn().
			Str("extension", KeptReachableBy(*lc.snapshot())).
			Msg("No output is configured: no probe runs until the server or a local file gives one")
		return
	}
	lc.logger.Info().Msg("An output is configured again; the probes start")
}
