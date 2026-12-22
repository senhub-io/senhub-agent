package extensionhost

import (
	"context"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"

	_ "senhub-agent.go/internal/agent/probes/activemq"
	_ "senhub-agent.go/internal/agent/probes/apache"
	_ "senhub-agent.go/internal/agent/probes/cassandra"
	_ "senhub-agent.go/internal/agent/probes/ceph"
	_ "senhub-agent.go/internal/agent/probes/clickhouse"
	_ "senhub-agent.go/internal/agent/probes/consul"
	_ "senhub-agent.go/internal/agent/probes/couchdb"
	_ "senhub-agent.go/internal/agent/probes/dnslatency"
	_ "senhub-agent.go/internal/agent/probes/docker"
	_ "senhub-agent.go/internal/agent/probes/elasticsearch"
	_ "senhub-agent.go/internal/agent/probes/envoy"
	_ "senhub-agent.go/internal/agent/probes/haproxy"
	_ "senhub-agent.go/internal/agent/probes/httpcheck"
	_ "senhub-agent.go/internal/agent/probes/icmpcheck"
	_ "senhub-agent.go/internal/agent/probes/influxdb"
	_ "senhub-agent.go/internal/agent/probes/jenkins"
	_ "senhub-agent.go/internal/agent/probes/kafka"
	_ "senhub-agent.go/internal/agent/probes/kubeletstats"
	_ "senhub-agent.go/internal/agent/probes/kubernetes"
	_ "senhub-agent.go/internal/agent/probes/memcached"
	_ "senhub-agent.go/internal/agent/probes/mongodb"
	_ "senhub-agent.go/internal/agent/probes/mssql"
	_ "senhub-agent.go/internal/agent/probes/mysql"
	_ "senhub-agent.go/internal/agent/probes/nats"
	_ "senhub-agent.go/internal/agent/probes/nginx"
	_ "senhub-agent.go/internal/agent/probes/ntp"
	_ "senhub-agent.go/internal/agent/probes/opensearch"
	_ "senhub-agent.go/internal/agent/probes/oracle"
	_ "senhub-agent.go/internal/agent/probes/phpfpm"
	_ "senhub-agent.go/internal/agent/probes/postgresql"
	_ "senhub-agent.go/internal/agent/probes/promscrape"
	_ "senhub-agent.go/internal/agent/probes/proxmox"
	_ "senhub-agent.go/internal/agent/probes/pulsar"
	_ "senhub-agent.go/internal/agent/probes/rabbitmq"
	_ "senhub-agent.go/internal/agent/probes/redis"
	_ "senhub-agent.go/internal/agent/probes/solr"
	_ "senhub-agent.go/internal/agent/probes/swarm"
	_ "senhub-agent.go/internal/agent/probes/tcpdial"
	_ "senhub-agent.go/internal/agent/probes/tomcat"
	_ "senhub-agent.go/internal/agent/probes/unifi"
	_ "senhub-agent.go/internal/agent/probes/wildfly"
	_ "senhub-agent.go/internal/agent/probes/zookeeper"
)

// ordinaryProbeTestParams contains operator-written configurations for every testable probe type.
var ordinaryProbeTestParams = map[string]map[string]interface{}{
	"activemq": {
		"jolokia_url":  "http://127.0.0.1:1/api/jolokia",
		"broker_name":  "broker",
		"username":     "monitor",
		"password":     "example",
		"queue_filter": []interface{}{"orders.*"},
		"timeout":      1,
	},
	"apache": {
		"endpoint": "http://127.0.0.1:1/server-status?auto",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"cassandra": {
		"jolokia_url": "http://127.0.0.1:1/jolokia",
		"timeout":     1,
	},
	"ceph": {
		"endpoint":   "http://127.0.0.1:1",
		"username":   "monitor",
		"password":   "example",
		"verify_tls": true,
	},
	"clickhouse": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"database": "system",
		"timeout":  1,
	},
	"consul": {
		"endpoint": "http://127.0.0.1:1",
		"token":    "example",
		"timeout":  1,
	},
	"couchdb": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"dns_latency": {
		"names":     []interface{}{"localhost"},
		"resolvers": []interface{}{"127.0.0.1:1"},
		"timeout":   1,
	},
	"docker": {
		"timeout": 1,
		"include": []interface{}{"web-*"},
		"exclude": []interface{}{"web-helper-*"},
	},
	"elasticsearch": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"envoy": {
		"endpoint": "http://127.0.0.1:1/stats",
		"timeout":  1,
	},
	"haproxy": {
		"endpoint": "http://127.0.0.1:1/stats;csv",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"http_check": {
		"targets":              []interface{}{"http://127.0.0.1:1/health"},
		"method":               "GET",
		"timeout":              1,
		"expected_status":      200,
		"content_match":        `"status":"ok"`,
		"insecure_skip_verify": false,
	},
	"icmp_check": {
		"targets":     []interface{}{"127.0.0.1"},
		"count":       1,
		"timeout":     1,
		"packet_size": 56,
	},
	"influxdb": {
		"endpoint": "http://127.0.0.1:1",
		"token":    "example",
		"org":      "example",
		"timeout":  1,
	},
	"jenkins": {
		"endpoint":  "http://127.0.0.1:1",
		"username":  "monitor",
		"api_token": "example",
		"timeout":   1,
	},
	"kafka": {
		"brokers":          []interface{}{"127.0.0.1:1"},
		"protocol_version": "2.0.0",
		"tls":              false,
		"sasl_mechanism":   "PLAIN",
		"sasl_username":    "monitor",
		"sasl_password":    "example",
		"topic_filter":     []interface{}{"orders-*"},
		"group_filter":     []interface{}{"monitor-*"},
		"timeout":          1,
	},
	"kubelet_stats": {
		"endpoint":             "http://127.0.0.1:1",
		"insecure_skip_verify": true,
		"include_namespaces":   []interface{}{"default"},
		"exclude_namespaces":   []interface{}{"kube-system"},
	},
	"kubernetes": {
		"namespaces": map[string]interface{}{
			"include": []interface{}{"default"},
		},
		"collect": map[string]interface{}{
			"nodes":  true,
			"events": false,
		},
	},
	"memcached": {
		"host":    "127.0.0.1",
		"port":    1,
		"timeout": 1,
	},
	"mongodb": {
		"uri":               "mongodb://127.0.0.1:1/admin",
		"direct_connection": true,
		"timeout":           1,
	},
	"mssql": {
		"host":     "127.0.0.1",
		"port":     1,
		"username": "monitor",
		"password": "example",
		"encrypt":  "true",
	},
	"mysql": {
		"host":     "127.0.0.1",
		"port":     1,
		"username": "monitor",
		"password": "example",
		"database": "app",
		"tls": map[string]interface{}{
			"enabled":     true,
			"skip_verify": true,
		},
		"timeout":      "1s",
		"per_database": true,
		"per_table":    false,
		"top_n_tables": 1,
	},
	"nats": {
		"endpoint": "http://127.0.0.1:1",
	},
	"nginx": {
		"endpoint": "http://127.0.0.1:1/nginx_status",
		"timeout":  1,
	},
	"ntp": {
		"servers": []interface{}{"127.0.0.1:1"},
		"samples": 1,
		"timeout": 1,
	},
	"opensearch": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"oracle": {
		"host":         "127.0.0.1",
		"port":         1,
		"service_name": "ORCL",
		"username":     "monitor",
		"password":     "example",
	},
	"phpfpm": {
		"endpoint": "http://127.0.0.1:1/fpm-status",
		"timeout":  1,
	},
	"postgresql": {
		"host":     "127.0.0.1",
		"port":     1,
		"username": "monitor",
		"password": "example",
		"database": "postgres",
		"timeout":  "1s",
		"sslmode":  "disable",
	},
	"prometheus_scrape": {
		"targets":              []interface{}{"http://127.0.0.1:1/metrics"},
		"timeout":              1,
		"metric_match":         "up",
		"bearer_token":         "example",
		"insecure_skip_verify": false,
	},
	"proxmox": {
		"endpoint":     "http://127.0.0.1:1",
		"token_id":     "monitor@pve!agent",
		"token_secret": "example",
		"verify_tls":   true,
		"node":         "node1",
		"enable_pbs":   true,
		"enable_ceph":  true,
		"timeout":      1,
	},
	"pulsar": {
		"endpoint": "http://127.0.0.1:1",
		"timeout":  1,
	},
	"rabbitmq": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"redis": {
		"host":     "127.0.0.1",
		"port":     1,
		"password": "example",
		"username": "monitor",
		"tls":      false,
		"timeout":  1,
	},
	"solr": {
		"endpoint": "http://127.0.0.1:1/solr",
		"timeout":  1,
	},
	"swarm": {
		"timeout": 1,
	},
	"tcp_dial": {
		"targets": []interface{}{"127.0.0.1:1"},
		"timeout": 1,
		"mode":    "auto",
	},
	"tomcat": {
		"jolokia_url": "http://127.0.0.1:1/jolokia",
		"username":    "monitor",
		"password":    "example",
		"timeout":     1,
	},
	"unifi": {
		"endpoint":   "http://127.0.0.1:1",
		"username":   "monitor",
		"password":   "example",
		"site":       "default",
		"verify_tls": true,
		"timeout":    1,
	},
	"wildfly": {
		"endpoint": "http://127.0.0.1:1",
		"username": "monitor",
		"password": "example",
		"timeout":  1,
	},
	"zookeeper": {
		"host":    "127.0.0.1",
		"port":    1,
		"timeout": 1,
	},
}

// TestEveryTestableProbeTypeAcceptsOrdinaryParams checks ordinary parameter validation and test execution.
func TestEveryTestableProbeTypeAcceptsOrdinaryParams(t *testing.T) {
	setProbeTestAuthorizer(t, true)
	host := newProbeTestHost(&fakeConfig{})
	registeredTestable := make(map[string]bool)

	for _, p := range spec.Registered() {
		if !p.Testable {
			continue
		}

		typ := p.Type
		registeredTestable[typ] = true
		if len(typ) >= len("probetest_") && typ[:len("probetest_")] == "probetest_" {
			continue
		}

		params, ok := ordinaryProbeTestParams[typ]
		if !ok {
			t.Errorf("no ordinary parameters for testable probe type %q", typ)
			continue
		}

		t.Run(typ, func(t *testing.T) {
			if problems := p.CheckParams(params); len(problems) != 0 {
				t.Fatalf("CheckParams() returned problems: %v", problems)
			}
			if !p.TestParamsAllowed(params) {
				t.Fatal("TestParamsAllowed() rejected ordinary parameters")
			}

			result := host.TestProbe(context.Background(), extension.ProbeTest{
				Name:     "ordinary",
				Type:     typ,
				Params:   params,
				Deadline: 2 * time.Second,
			})

			if p.UsesAmbientCredentials() {
				if result.Status != probes.RunOnceRefused || result.Reason != probeTestAmbientCredentials {
					t.Fatalf("TestProbe() returned status %v and reason %q; want status %v and reason %q", result.Status, result.Reason, probes.RunOnceRefused, probeTestAmbientCredentials)
				}
			} else if result.Status == probes.RunOnceRefused {
				t.Fatalf("TestProbe() refused ordinary parameters: %s", result.Reason)
			}
		})
	}

	for typ := range ordinaryProbeTestParams {
		if !registeredTestable[typ] {
			t.Errorf("ordinary parameters name unregistered or non-testable probe type %q", typ)
		}
	}
}
