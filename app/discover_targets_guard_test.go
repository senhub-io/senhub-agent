package app

import (
	"reflect"
	"sort"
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

// connectTargetPaths walks ALL schema parameters (secrets included) and
// returns the dotted paths of leaf parameters that name a connection address:
// the key is recognised by spec.IsConnectTargetKey, or the schema marks the
// parameter Destination. It does not go through spec.DestinationPaths, which
// excludes secrets.
func connectTargetPaths(params []spec.ParamSpec) []string {
	var paths []string
	var walk func(fields []spec.ParamSpec, prefix string)
	walk = func(fields []spec.ParamSpec, prefix string) {
		for _, p := range fields {
			path := prefix + p.Key
			isLeaf := p.Kind != spec.KindBlock && p.Kind != spec.KindBlockList
			if isLeaf {
				if spec.IsConnectTargetKey(p.Key) || p.Destination {
					paths = append(paths, path)
				}
				continue
			}
			walk(p.Fields, path+".")
		}
	}
	walk(params, "")
	return paths
}

// TestDiscoverReadsEveryProbeDestinationParam guards against a future probe
// adding a connect-target parameter that `agent discover` would not read, which
// would make a local service look "covered" by a probe aimed elsewhere (or hide
// it). It walks every registered probe's connect-target parameters, secrets
// included — the authoritative "where the agent connects" set — and checks that
// discover.TargetsFromConfig surfaces the host of each. Listener and socket
// parameters are deliberately excluded, matching discover's own rule.
func TestDiscoverReadsEveryProbeDestinationParam(t *testing.T) {
	const sentinel = "sentinelhost.example"
	cat := discover.CatalogFromRegistry()

	for _, s := range probes.RegisteredProbeSpecs() {
		for _, path := range connectTargetPaths(s.Params) {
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

// TestMongoDBLocalProbeIsCovered is a regression test: MongoDB's only address
// parameter, uri, is marked Secret, so a walk based on spec.DestinationPaths
// missed it and a local MongoDB looked uncovered by its own probe.
func TestMongoDBLocalProbeIsCovered(t *testing.T) {
	if _, ok := probes.ProbeSpecFor("mongodb"); !ok {
		t.Skip("mongodb not registered")
	}
	cat := discover.CatalogFromRegistry()
	tgs := discover.TargetsFromConfig(
		[]configuration.ProbeConfig{{Type: "mongodb",
			Params: configuration.ProbeConfigParams{"uri": "mongodb://localhost:27017"}}}, cat)
	// MongoDB's only address parameter, uri, is Secret; it must still be read.
	if !hostsContain(tgs, "localhost") {
		t.Errorf("mongodb uri (a secret connect-target parameter) was not read by discover.TargetsFromConfig")
	}
}

// TestMongoDBCatalogDefaultPortFromURI is a regression test: the mongodb catalog
// entry must carry the default port extracted from its URI parameter.
func TestMongoDBCatalogDefaultPortFromURI(t *testing.T) {
	if _, ok := probes.ProbeSpecFor("mongodb"); !ok {
		t.Skip("mongodb not registered")
	}
	e, ok := discover.CatalogFromRegistry().Entry("mongodb")
	if !ok || !reflect.DeepEqual(e.DefaultPorts, []uint32{27017}) {
		t.Errorf("mongodb catalog entry: default port from URI missing: ok=%v DefaultPorts=%v, want [27017]", ok, e.DefaultPorts)
	}
}

// TestProbesWithoutKnownPort pins, in clear, the list of probes that have no
// known port, so that forgetting one is visible in review.
func TestProbesWithoutKnownPort(t *testing.T) {
	want := []string{"apache", "chrony", "cpu", "dns_latency", "docker", "errpt", "exec", "filetail",
		"http_check", "hyperv", "icmp_check", "ipmi", "jenkins", "kafka", "kubelet_stats", "kubernetes",
		"kubernetes_logs", "linux_logs", "logicaldisk", "memory", "network", "nginx", "ntp", "nvidia",
		"os_updates", "otlp_receiver", "phpfpm", "process", "prometheus_scrape", "proxmox", "smart",
		"snmp_trap", "swarm", "systemd", "tcp_dial", "varnish", "wifi_signal_strength",
		"windows_eventlog", "winservices"}

	cat := discover.CatalogFromRegistry()
	var got []string
	for _, s := range probes.RegisteredProbeSpecs() {
		if s.Type == "" {
			continue
		}
		// Skip test-fixture probe types (conventionally "zz-" prefixed) that
		// other tests register globally; they are not real probes and their
		// presence would depend on test execution order.
		if strings.HasPrefix(s.Type, "zz-") {
			continue
		}
		if e, ok := cat.Entry(s.Type); ok && len(e.DefaultPorts) == 0 {
			got = append(got, s.Type)
		}
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("probes without known port: got %v, want %v; "+
			"a new probe must be added here, with its port if it has one", got, want)
	}
}
