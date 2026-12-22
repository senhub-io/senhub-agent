package configuration

import (
	"path/filepath"
	"sync"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

// RemovedOutputInfo describes an output no longer accepted by the agent.
type RemovedOutputInfo struct {
	Name        string
	RemovedIn   string
	Replacement string
}

var removedOutputTable = map[string]RemovedOutputInfo{
	"senhub": {
		Name:        "senhub",
		RemovedIn:   "0.7.5",
		Replacement: "an otlp output (metrics signal) to your OpenTelemetry backend",
	},
	"event": {
		Name:        "event",
		RemovedIn:   "0.7.5",
		Replacement: "an otlp output with the logs signal; the event probe publishes its records there",
	},
}

// LookupRemovedOutput returns the removal details for name.
func LookupRemovedOutput(name string) (RemovedOutputInfo, bool) {
	info, ok := removedOutputTable[name]
	return info, ok
}

// RemovedOutputNotice reports one removed storage or log_strategy entry.
type RemovedOutputNotice struct {
	Output      string
	File        string
	Probe       string
	RemovedIn   string
	Replacement string
	NoLogOutput bool
}

// The loader runs repeatedly during start and reload; each distinct removal
// is logged once so those repeats do not hide unrelated warnings.
var removedOutputWarned sync.Map

func firstRemovedOutputWarning(kind, file, probe, output string) bool {
	key := kind + "\x00" + file + "\x00" + probe + "\x00" + output
	_, seen := removedOutputWarned.LoadOrStore(key, struct{}{})
	return !seen
}

func removedOutputAbsolutePath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return absolute
}

func dropRemovedOutputs(list []StorageConfig, file string, log *logger.ModuleLogger) ([]StorageConfig, []RemovedOutputNotice) {
	file = removedOutputAbsolutePath(file)
	out := list
	var notices []RemovedOutputNotice

	for i, cfg := range list {
		info, removed := LookupRemovedOutput(cfg.Name)
		if !removed {
			if len(notices) > 0 {
				out = append(out, cfg)
			}
			continue
		}

		if len(notices) == 0 {
			out = make([]StorageConfig, 0, len(list))
			out = append(out, list[:i]...)
		}
		notices = append(notices, RemovedOutputNotice{
			Output:      cfg.Name,
			File:        file,
			RemovedIn:   info.RemovedIn,
			Replacement: info.Replacement,
		})

		if log != nil && firstRemovedOutputWarning("storage", file, "", cfg.Name) {
			log.Warn().
				Str("output", cfg.Name).
				Str("file", file).
				Str("removed_in", info.RemovedIn).
				Str("replacement", info.Replacement).
				Msg("Output removed from this agent version; this entry is ignored and the other outputs keep running. Delete it from the configuration.")
		}
	}

	return out, notices
}

func dropRemovedLogStrategies(probes []ProbeConfig, log *logger.ModuleLogger) []RemovedOutputNotice {
	var notices []RemovedOutputNotice

	for i := range probes {
		strategies := probes[i].LogStrategies
		if len(strategies) == 0 {
			continue
		}

		noLogOutput := true
		for _, name := range strategies {
			if _, removed := LookupRemovedOutput(name); !removed {
				noLogOutput = false
				break
			}
		}

		filtered := make([]string, 0, len(strategies))
		seenRemoved := map[string]struct{}{}
		changed := false

		for _, name := range strategies {
			info, removed := LookupRemovedOutput(name)
			if !removed {
				filtered = append(filtered, name)
				continue
			}
			changed = true

			if _, seen := seenRemoved[name]; seen {
				continue
			}
			seenRemoved[name] = struct{}{}
			notices = append(notices, RemovedOutputNotice{
				Output:      name,
				Probe:       probes[i].Name,
				RemovedIn:   info.RemovedIn,
				Replacement: info.Replacement,
				NoLogOutput: noLogOutput,
			})

			if log != nil && firstRemovedOutputWarning("probe", "", probes[i].Name, name) {
				warning := log.Warn().
					Str("probe", probes[i].Name).
					Str("output", name).
					Str("removed_in", info.RemovedIn).
					Str("replacement", info.Replacement)
				if noLogOutput {
					warning.Msg("log_strategies names only outputs removed from this agent version; this probe's logs now go to no output until you set log_strategies.")
				} else {
					warning.Msg("log_strategies names an output removed from this agent version; the name is ignored.")
				}
			}
		}

		if !changed || len(filtered) == 0 {
			continue
		}
		probes[i].LogStrategies = filtered
	}

	return notices
}

// ToAgentState converts loader notices to the health hint representation.
func ToAgentState(notices []RemovedOutputNotice) []agentstate.RemovedOutput {
	if len(notices) == 0 {
		return nil
	}
	out := make([]agentstate.RemovedOutput, len(notices))
	for i, notice := range notices {
		out[i] = agentstate.RemovedOutput{
			Output:      notice.Output,
			File:        notice.File,
			Probe:       notice.Probe,
			RemovedIn:   notice.RemovedIn,
			Replacement: notice.Replacement,
			NoLogOutput: notice.NoLogOutput,
		}
	}
	return out
}
