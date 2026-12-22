package probes_test

import (
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
)

// TestTestableProbeTypesAreTheReviewedList guards the closed set of probes
// allowed to run once on demand. Testability is refused by default: a probe
// type becomes testable only after review and explicit addition to the list.
func TestTestableProbeTypesAreTheReviewedList(t *testing.T) {
	reviewed := []string{
		"activemq",
		"apache",
		"cassandra",
		"ceph",
		"clickhouse",
		"consul",
		"couchdb",
		"dns_latency",
		"docker",
		"elasticsearch",
		"envoy",
		"haproxy",
		"http_check",
		"icmp_check",
		"influxdb",
		"jenkins",
		"kafka",
		"kubelet_stats",
		"kubernetes",
		"memcached",
		"mongodb",
		"mssql",
		"mysql",
		"nats",
		"nginx",
		"ntp",
		"opensearch",
		"oracle",
		"phpfpm",
		"postgresql",
		"prometheus_scrape",
		"proxmox",
		"pulsar",
		"rabbitmq",
		"redis",
		"solr",
		"swarm",
		"tcp_dial",
		"tomcat",
		"unifi",
		"wildfly",
		"zookeeper",
	}

	reviewedSet := make(map[string]struct{}, len(reviewed))
	for _, probeType := range reviewed {
		reviewedSet[probeType] = struct{}{}
	}

	registered := spec.Registered()
	registeredTestability := make(map[string]bool, len(registered))
	for _, probe := range registered {
		registeredTestability[probe.Type] = probe.Testable
		if _, ok := reviewedSet[probe.Type]; probe.Testable && !ok {
			t.Errorf("%s is testable but not in the reviewed list", probe.Type)
		}
	}

	for _, probeType := range reviewed {
		if testable, ok := registeredTestability[probeType]; ok && !testable {
			t.Errorf("%s is in the reviewed list but not testable", probeType)
		}
	}
}

// TestProbeTypesThatMustNeverBeTestable keeps the on-demand set closed by
// refusing testability by default. These types have side effects or depend on
// running-instance state, so they become testable only if a future review
// explicitly removes them from this exclusion list and adds them to the
// reviewed list.
func TestProbeTypesThatMustNeverBeTestable(t *testing.T) {
	neverTestable := map[string]string{
		"exec":             "runs a command the definition names",
		"script":           "runs a script",
		"syslog":           "listens on a port the running instance holds",
		"snmp_trap":        "listens on a port the running instance holds",
		"otlp_receiver":    "listens on a port the running instance holds",
		"event":            "receives events through a callback",
		"filetail":         "keeps a read position on disk",
		"linux_logs":       "keeps a read position on disk",
		"windows_eventlog": "keeps a read position on disk",
		"kubernetes_logs":  "keeps a read position on disk",
		"snmp_poll":        "shares an identity registry with the running instance and starts a discovery",
		"cpu":              "measures a difference between two cycles",
		"network":          "measures a difference between two cycles",
		"varnish":          "runs a local command",
		"modbus":           "may hold a serial port the running instance needs",
	}

	for _, probe := range spec.Registered() {
		reason, ok := neverTestable[probe.Type]
		if ok && probe.Testable {
			t.Errorf("%s must not be testable: %s", probe.Type, reason)
		}
	}
}
