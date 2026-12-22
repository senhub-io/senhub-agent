package logger

import (
	"sort"
	"strings"
)

type debugWindow struct {
	all      bool
	prefixes []string
}

// debugWindowExclusions lists modules a debug window never raises, because their debug lines carry
// raw external content or secret material that log masking cannot recognise. A module that starts
// logging such content at debug must be added here; a guard test checks the known call sites.
var debugWindowExclusions = []struct{ Prefix, Why string }{
	{Prefix: "configuration", Why: "loads and resolves the configuration: debug lines can carry raw YAML and resolved ${env:}/${file:} values"},
	{Prefix: "opamp", Why: "handles the OpAMP token, sealed secrets and signed overlays"},
	{Prefix: "extension", Why: "bridges extensions to the fleet secret store and licence application"},
	{Prefix: "server", Why: "the local HTTP API: requests, paths and authentication material"},
	{Prefix: "data_store", Why: "logs event bodies (message tag) of stored points"},
	{Prefix: "strategy", Why: "every output: debug lines carry whole outgoing payloads"},
	{Prefix: "transformer", Why: "logs the complete tag map of every point, including points from excluded probes"},
	{Prefix: "probe.exec", Why: "logs the command line and the raw stderr of the executed command"},
	{Prefix: "probe.syslog", Why: "logs received syslog message bodies"},
	{Prefix: "probe.event", Why: "receives events whose bodies are external content"},
	{Prefix: "probe.otlp_receiver", Why: "receives OTLP payloads from other senders"},
	{Prefix: "probe.filetail", Why: "reads arbitrary log files line by line"},
	{Prefix: "probe.linux_logs", Why: "logs raw journal lines and journalctl stderr"},
	{Prefix: "probe.windows_eventlog", Why: "logs raw event XML"},
	{Prefix: "probe.kubernetes_logs", Why: "reads container log lines"},
	{Prefix: "probe.snmp_trap", Why: "the SNMP library debug output dumps received packets"},
	{Prefix: "probe.azure_container_apps", Why: "logs container log lines that do not parse"},
	{Prefix: "probe.azure_container_app_jobs", Why: "same log stream reader as azure_container_apps"},
	{Prefix: "probe.citrix", Why: "logs raw API response bodies"},
	{Prefix: "probe.netscaler", Why: "logs raw API responses"},
	{Prefix: "probe.redfish", Why: "logs raw BMC API responses"},
}

func SetDebugWindow(prefixes []string) {
	cleaned := make([]string, 0, len(prefixes))
	seen := make(map[string]struct{}, len(prefixes))
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		cleaned = append(cleaned, prefix)
	}
	sort.Strings(cleaned)

	window := &debugWindow{all: len(cleaned) == 0}
	if !window.all {
		window.prefixes = cleaned
	}
	mutateLevelState(func(st *levelState) {
		st.window = window
	})
}

func ClearDebugWindow() {
	mutateLevelState(func(st *levelState) {
		st.window = nil
	})
}

func DebugWindowExcludedModules() []string {
	modules := make([]string, len(debugWindowExclusions))
	for i, exclusion := range debugWindowExclusions {
		modules[i] = exclusion.Prefix
	}
	return modules
}

func DebugWindowExcluded(module string) bool {
	for _, exclusion := range debugWindowExclusions {
		if prefixMatches(exclusion.Prefix, module) {
			return true
		}
	}
	return false
}

func debugWindowCovers(st *levelState, module string) bool {
	if st == nil || st.window == nil {
		return false
	}
	if DebugWindowExcluded(module) {
		return false
	}
	if st.window.all {
		return true
	}
	for _, prefix := range st.window.prefixes {
		if prefixMatches(prefix, module) {
			return true
		}
	}
	return false
}

func prefixMatches(prefix, module string) bool {
	return module == prefix || strings.HasPrefix(module, prefix+".")
}
