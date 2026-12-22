package app

// Blank-import every probe package the open-source agent binary ships.
// Each package's init() calls probes.RegisterProbe(...) and populates
// the runtime catalogue. Without these imports the registry is empty
// and `config check` reports `unknown type "<probe>"` for everything.
//
// This file is the canonical catalogue for the OSS build: the
// host-local probes whose source lives in this public repository.
//
//   - Add a line here when you create a new public probe package.
//   - Remove a line here to ship a build without a given probe.
//
// The paid probes (deep vendor integrations and active checks) are NOT
// imported here — they live in the
// senhub-agent-enterprise module and are blank-imported by that repo's
// own cmd/agent entrypoint, which reuses app.Main(). Keeping them out of
// this file is what makes the default build the OSS edition; it also
// prevents a duplicate-registration panic when the enterprise entrypoint
// adds them on top of this set.
import (
	_ "senhub-agent.go/internal/agent/probes/activemq"
	_ "senhub-agent.go/internal/agent/probes/apache"
	_ "senhub-agent.go/internal/agent/probes/cassandra"
	_ "senhub-agent.go/internal/agent/probes/ceph"
	_ "senhub-agent.go/internal/agent/probes/chrony"
	_ "senhub-agent.go/internal/agent/probes/clickhouse"
	_ "senhub-agent.go/internal/agent/probes/consul"
	_ "senhub-agent.go/internal/agent/probes/couchdb"
	_ "senhub-agent.go/internal/agent/probes/cpu"
	_ "senhub-agent.go/internal/agent/probes/dnslatency"
	_ "senhub-agent.go/internal/agent/probes/docker"
	_ "senhub-agent.go/internal/agent/probes/elasticsearch"
	_ "senhub-agent.go/internal/agent/probes/envoy"
	_ "senhub-agent.go/internal/agent/probes/errpt"
	_ "senhub-agent.go/internal/agent/probes/event"
	_ "senhub-agent.go/internal/agent/probes/execprobe"
	_ "senhub-agent.go/internal/agent/probes/filetail"
	_ "senhub-agent.go/internal/agent/probes/haproxy"
	_ "senhub-agent.go/internal/agent/probes/host"
	_ "senhub-agent.go/internal/agent/probes/httpcheck"
	_ "senhub-agent.go/internal/agent/probes/hyperv"
	_ "senhub-agent.go/internal/agent/probes/icmpcheck"
	_ "senhub-agent.go/internal/agent/probes/influxdb"
	_ "senhub-agent.go/internal/agent/probes/ipmi"
	_ "senhub-agent.go/internal/agent/probes/jenkins"
	_ "senhub-agent.go/internal/agent/probes/kafka"
	_ "senhub-agent.go/internal/agent/probes/kubeletstats"
	_ "senhub-agent.go/internal/agent/probes/kubernetes"
	_ "senhub-agent.go/internal/agent/probes/kuberneteslogs"
	_ "senhub-agent.go/internal/agent/probes/linuxlogs"
	_ "senhub-agent.go/internal/agent/probes/logicaldisk"
	_ "senhub-agent.go/internal/agent/probes/memcached"
	_ "senhub-agent.go/internal/agent/probes/memory"
	_ "senhub-agent.go/internal/agent/probes/modbus"
	_ "senhub-agent.go/internal/agent/probes/mongodb"
	_ "senhub-agent.go/internal/agent/probes/mssql"
	_ "senhub-agent.go/internal/agent/probes/mysql"
	_ "senhub-agent.go/internal/agent/probes/nats"
	_ "senhub-agent.go/internal/agent/probes/network"
	_ "senhub-agent.go/internal/agent/probes/nginx"
	_ "senhub-agent.go/internal/agent/probes/ntp"
	_ "senhub-agent.go/internal/agent/probes/nvidia"
	_ "senhub-agent.go/internal/agent/probes/opensearch"
	_ "senhub-agent.go/internal/agent/probes/oracle"
	_ "senhub-agent.go/internal/agent/probes/osupdates"
	_ "senhub-agent.go/internal/agent/probes/otlpreceiver"
	_ "senhub-agent.go/internal/agent/probes/phpfpm"
	_ "senhub-agent.go/internal/agent/probes/postgresql"
	_ "senhub-agent.go/internal/agent/probes/process"
	_ "senhub-agent.go/internal/agent/probes/promscrape"
	_ "senhub-agent.go/internal/agent/probes/proxmox"
	_ "senhub-agent.go/internal/agent/probes/pulsar"
	_ "senhub-agent.go/internal/agent/probes/rabbitmq"
	_ "senhub-agent.go/internal/agent/probes/redis"
	_ "senhub-agent.go/internal/agent/probes/smart"
	_ "senhub-agent.go/internal/agent/probes/snmppoll"
	_ "senhub-agent.go/internal/agent/probes/snmptrap"
	_ "senhub-agent.go/internal/agent/probes/solr"
	_ "senhub-agent.go/internal/agent/probes/swarm"
	_ "senhub-agent.go/internal/agent/probes/syslog"
	_ "senhub-agent.go/internal/agent/probes/systemd"
	_ "senhub-agent.go/internal/agent/probes/tcpdial"
	_ "senhub-agent.go/internal/agent/probes/tomcat"
	_ "senhub-agent.go/internal/agent/probes/unifi"
	_ "senhub-agent.go/internal/agent/probes/varnish"
	_ "senhub-agent.go/internal/agent/probes/wildfly"
	_ "senhub-agent.go/internal/agent/probes/windowseventlog"
	_ "senhub-agent.go/internal/agent/probes/winservices"
	_ "senhub-agent.go/internal/agent/probes/zookeeper"
)
