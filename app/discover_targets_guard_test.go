package app

import (
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/discover"
)

// isListenOrSocketDest mirrors discover's own exclusion: a listen/bind address
// of a receiver or a local unix socket is not a remote connect target. Kept in
// step with discover.isListenOrSocketKey by TestDiscoverSkipsListenSocketParam.
func isListenOrSocketDest(key string) bool {
	switch strings.ToLower(key) {
	case "bind_address", "listen_address", "socket", "socket_path":
		return true
	}
	return false
}

func lastSegment(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 {
		return path[i+1:]
	}
	return path
}

// nestedParams builds a parameter map that sets the dotted path to value,
// creating a nested block map for every intermediate segment.
func nestedParams(path, value string) configuration.ProbeConfigParams {
	root := configuration.ProbeConfigParams{}
	m := map[string]interface{}(root)
	segs := strings.Split(path, ".")
	for _, s := range segs[:len(segs)-1] {
		next := map[string]interface{}{}
		m[s] = next
		m = next
	}
	m[segs[len(segs)-1]] = value
	return root
}

func hostsContain(targets []discover.ProbeTarget, host string) bool {
	for _, t := range targets {
		for _, h := range t.Hosts {
			if h == host {
				return true
			}
		}
	}
	return false
}

// TestDiscoverReadsEveryProbeDestinationParam guards against a future probe
// adding a connect-target parameter that `agent discover` would not read, which
// would make a local service look "covered" by a probe aimed elsewhere (or hide
// it). It walks every registered probe's destination parameters — the authoritative
// "where the agent connects" set (spec.DestinationPaths) — and checks that
// discover.TargetsFromConfig surfaces the host of each. Listener and socket
// parameters are deliberately excluded, matching discover's own rule.
func TestDiscoverReadsEveryProbeDestinationParam(t *testing.T) {
	const sentinel = "sentinelhost.example"
	cat := discover.CatalogFromRegistry()

	for _, s := range probes.RegisteredProbeSpecs() {
		for _, path := range spec.DestinationPaths(s.Params) {
			if isListenOrSocketDest(lastSegment(path)) {
				continue
			}
			params := nestedParams(path, sentinel)
			targets := discover.TargetsFromConfig(
				[]configuration.ProbeConfig{{Type: s.Type, Params: params}}, cat)
			if !hostsContain(targets, sentinel) {
				t.Errorf("probe %q: destination parameter %q is not read by discover.TargetsFromConfig; "+
					"teach targetHostPort to read it, or treat it as a listener/socket", s.Type, path)
			}
		}
	}
}

// TestDiscoverSkipsListenSocketParam pins the exclusion: a listener bind address
// is not a connect target, so it must not surface as a probe host. syslog's only
// destination parameter is its bind_address.
func TestDiscoverSkipsListenSocketParam(t *testing.T) {
	const sentinel = "sentinelhost.example"
	cat := discover.CatalogFromRegistry()
	if _, ok := probes.ProbeSpecFor("syslog"); !ok {
		t.Skip("syslog probe not registered in this build")
	}
	targets := discover.TargetsFromConfig(
		[]configuration.ProbeConfig{{Type: "syslog", Params: configuration.ProbeConfigParams{"bind_address": sentinel}}}, cat)
	if hostsContain(targets, sentinel) {
		t.Errorf("syslog bind_address was read as a connect target, but a listen address is not one")
	}
}
