// senhub-agent/internal/agent/services/data_store/http_cache.go
package http

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store/transformers"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/types/datapoint"
)

// DefaultMaxCacheSeries caps the MetricCache cardinality, mirroring the
// OTLP strategy's DefaultMaxStoreSize. The cache is fed by every probe
// including otlp_receiver and prometheus_scrape, whose series sets are
// controlled by EXTERNAL senders — without a cap a remote producer can
// inflate the cache without bound (memory ceiling asymmetry with the
// capped OTLP store, audit finding P2 / #281). Operators expecting more
// distinct series raise `max_cache_size` on the http strategy params;
// 0 means unbounded.
const DefaultMaxCacheSeries = 50000

// dropReasonCacheCap labels datapoints refused because the cache holds
// maxSeries distinct series. Surfaces as the `reason` attribute on the
// `senhub.agent.cache.dropped` counter.
const dropReasonCacheCap = "http_cache_cap"

// DiscriminantTagsRegistry defines which tags are discriminant (identify unique instances)
// vs contextual (provide metadata) for each probe type.
//
// Discriminant tags MUST be included in the time series key because metrics with different
// discriminant tag values represent DIFFERENT physical/logical instances that can have
// different metric values at the same timestamp.
//
// Contextual tags should NOT be included in the key - they provide additional metadata
// but don't identify distinct metric sources. Including them would break time series
// continuity when metadata changes (e.g., endpoint URL change, platform info update).
//
// DiscriminantTagsRegistry defines which tags are discriminant (identify unique instances)
// vs contextual (provide metadata) for each probe type.
//
// Based on TIME_SERIES_KEY_DESIGN.md - Universal Uniqueness Rule (RUU):
// "Une clé de série temporelle DOIT être unique SI ET SEULEMENT SI
// les valeurs des métriques collectées à cet instant peuvent être DIFFÉRENTES"
//
// See docs/engineering/TIME_SERIES_KEY_DESIGN.md for:
// - Complete design rationale and test scenarios
// - Rules for classifying tags as discriminant vs contextual
// - Step-by-step guide for adding new probe types
// - Troubleshooting cache key issues
var DiscriminantTagsRegistry = map[string][]string{
	// Application server probes
	"apache": {"state", "metric_type"}, // apache.workers{state=busy|idle}

	// System probes - multi-instance metrics
	"cpu":    {"core"}, // Different CPU cores have independent values
	"memory": {},       // System-level only, no instances
	// process: one series per running process identified by pid+name;
	// aggregate (process.count) is discriminated by name only.
	"process": {"process.pid", "process.name"},
	// Interfaces; state splits the host TCP connection counts; the rest is the
	// identity of an outbound dependency edge (per-edge connection metrics).
	"network":     {"interface", "adapter", "state", "service.instance.id", "server.address", "server.port", "network.transport", "host.id"},
	"logicaldisk": {"drive", "mount_point", "device"}, // Different drives/volumes
	"os_updates":  {},                                 // System-level; one series per metric, no instances

	// Application probes
	"phpfpm":  {"pool"},                            // One series per PHP-FPM pool
	"citrix":  {"metric_type", "failure_category"}, // Citrix aggregation types
	"webapp":  {"url", "endpoint"},                 // Different web endpoints
	"gateway": {"destination", "target"},           // Different gateway targets
	"envoy":   {"cluster"},                         // Per-cluster upstream metrics (envoy.cluster.*)
	"netscaler": {
		"vserver", "service", "servicegroup", // Load Balancing
		"interface",   // Network interfaces
		"partition",   // Disk partitions
		"certname",    // SSL certificates
		"csvserver",   // Content Switching vServers
		"cspolicy",    // Content Switching policies
		"gslbvserver", // GSLB vServers
		"gslbsite",    // GSLB sites
		"gslbservice", // GSLB services
		"authvserver", // AAA authentication vServers
		"vpnvserver",  // VPN vServers
		"ha_node_id",  // High Availability nodes (ID and IP both discriminant)
		"ha_node_ip",  // HA node IP address (for ShowTags=false support)
	},

	// Hardware sensor probes — one series per sensor instance (hardware.component
	// carries the sensor name: "CPU Temp", "FAN1", "12V", …).
	// Sensors sharing a name (Dell: every CPU is "Temp") carry the entity and
	// sensor number as well, so no output collapses them.
	"ipmi": {"hardware.component", "hardware.entity", "hardware.sensor_number"},

	// Infrastructure probes
	"redfish": {
		// Storage components
		"controller", "controller_id", "controller_name", "controller_slot",
		"drive_id", "drive_name",
		"volume_id", "volume_name",
		"pool_name", "pool_id",
		// Other hardware components
		"psu_name", "psu_id",
		"processor_id",
		"memory_module_id",
		// The probe tags a DIMM memory_id, not memory_module_id: without
		// it every module of a machine landed on one slot. A cache level
		// splits one processor's cache series; adapter and port names
		// split a machine's network series; a chassis, a storage
		// subsystem and an event-log service each carry their own
		// readings, under a manager the log service belongs to.
		"memory_id", "cache_level",
		"adapter_name", "port_name",
		"chassis_id", "storage_id",
		"manager_id", "log_service_id",
		"fan_name", "sensor_name",
		// The machine a series came from. One agent polls several
		// service processors, and every one of them numbers its drives
		// from the same small set of slots.
		"host", "system_name",
		// Where a component sits on the chassis. A slot identifies a
		// drive and an enclosure identifies the shelf holding it, on a
		// machine that carries many of both.
		"enclosure_id", "slot", "psu_location",
		// A redundancy set is something a controller belongs to rather
		// than owns, and a machine carries several.
		"redundancy_set", "redundancy_group", "redundancy_mode",
		// Properties of a component that its identifier already picks
		// out: a drive's type and interface, a volume's RAID level, the
		// machine's model and serial number. They create no series,
		// since their value is fixed for the instance the identifier
		// names, and leaving one out costs a whole family if that
		// reading is ever wrong. The key is internal and never shown,
		// so registering them is free.
		"drive_type", "drive_interface", "raid_type",
		"model", "serial_number",
	},

	// Storage-array probes — powerstore emits cluster aggregates plus per-resource
	// series: one per alert severity, per volume, per appliance, per node, per
	// drive and per replication session.
	"powerstore": {
		"metric_type", "severity",
		"cluster",   // per-cluster: every metric carries it, and one agent can poll several
		"volume",    // per-volume state/capacity
		"appliance", // per-appliance perf/capacity/state
		"node",      // per-node performance
		"drive",     // per-drive lifecycle state
		"session",   // per-replication-session state
	},

	// Backup probes
	"veeam": {
		"metric_type",          // Category filtering
		"job_name", "job_type", // Backup jobs
		"repo_name",                  // Repositories
		"proxy_name",                 // Proxies
		"object_id",                  // What makes a protected object unique: several share a name
		"object_name", "object_type", // Protected objects
		"platform",                   // Objects grouped by platform when they get no status channel
		"server_name", "server_type", // Managed servers
	},

	// Identity / cloud probes
	"ad_hybrid": {
		"service_name", // per sync-service health and agent counts
		"agent_server", // per sync-agent liveness
		"error_bucket", // per directory-sync export-error bucket
	},
	"exchange_online": {"service_display_name"}, // per Exchange service-health entry
	// azure_container_apps used to report one application per instance.
	// Since subscription discovery it follows every application a
	// credential can read, so its state metrics are split by application
	// and its scan failures by cause; without these the cache keeps one
	// application's state and one failure reason, whichever arrived last.
	"azure_container_apps": {
		"metric_type", // per collection-state series
		"azure_app",   // per followed application
		"reason",      // per scan-failure cause
	},

	// azure_container_app_jobs watches one job per instance, and an
	// agent may watch several. The job name is what tells their series
	// apart; the resource group is what tells two jobs of the same name
	// in two groups apart; the reason splits its read failures by cause.
	// One rows count per instance; the azure.log_query.<channel> series it
	// publishes are named by the query and carry their own attributes.
	"azure_log_query": {},
	"azure_container_app_jobs": {
		"metric_type",
		"azure_job",
		"azure_resource_group",
		"reason",
	},

	// High-availability probes
	"hyperv_ha": {
		"vm_name", // per-VM replica health/state/lag
		"node",    // per cluster node
		"group",   // per cluster resource group
	},
	"mssql_ha": {
		"ag_name",  // availability group (on every replica and database series)
		"replica",  // per availability-group replica
		"database", // per availability database
	},
	"oracle_enterprise": {
		"wait_class",      // ASH and sampled active sessions per wait class
		"inst_id",         // per RAC instance
		"event",           // sampled active sessions per wait event
		"sql_id",          // sampled active sessions and top SQL per statement
		"plan_hash_value", // top SQL per execution plan
		"con_id",          // per container (CDB/PDB)
		"service_name",    // sampled active sessions per database service
		"module",          // sampled active sessions per client module
		"machine",         // sampled active sessions per client machine
		"query",           // collector self-measurement per query
	},
	"oracle_adr": {
		"log.file.path", "oracle.adr.source", "oracle.adr.home", "oracle.adr.severity",
		"oracle.error.code", "oracle.listener.rc", "oracle.audit.dest",
		"oracle.audit.anomaly",
	},
	"vsphere_ha": {
		"metric_type",     // category filtering
		"cluster",         // per-vSAN-cluster health / objects / resync
		"edge_cluster_id", // per-NSX-edge-cluster health
	},

	// Conduit probes (#701/#703). These publish their records straight to
	// the log rail; the only datapoints they hand to the cache are their own
	// throughput/health counters, one per probe instance, carrying nothing
	// but the systematic identity tags. The probe name is already part of
	// every cache key, so two instances stay two series without any
	// discriminant tag — an empty set is the correct declaration here, not a
	// gap. Declaring it also silences the "not in DiscriminantTagsRegistry"
	// warning these probes raised on every push (#724).
	"filetail":         {"log.file.path"},
	"linux_logs":       {},
	"kubernetes_logs":  {},
	"windows_eventlog": {},
	"errpt":            {"errpt_class", "errpt_type"},
	"snmp_trap":        {},

	// Active checks (Pro): one URL per instance, split by url like their
	// definitions' multi_instance_labels; the gateway probe has none.
	"load_webapp":  {"url"},
	"ping_webapp":  {"url"},
	"ping_gateway": {},

	// One series per metric: their definitions declare no
	// multi_instance_labels, so an empty set is the declaration.
	"event":     {},
	"influxdb":  {},
	"nats":      {},
	"nginx":     {},
	"zookeeper": {},

	// Event probes
	"winevents": {"event_id", "source"}, // Windows Event Log events
	// syslog: the event counter is reported per sender, per facility and
	// per tag, so all three split it. Without them one machine's events
	// overwrote every other machine's on the pull sinks.
	"syslog": {
		"event_id", "source",
		"hostname", "tag",
		"facility", "facility_name",
	},
	// systemd: one series per supervised unit; systemd.unit is the sole
	// discriminant declared in multi_instance_labels.
	"systemd": {"systemd.unit"},
	// wifi_signal_strength: one series per associated network (ssid+bssid).
	"wifi_signal_strength": {"ssid", "bssid"},

	// Application / middleware probes
	"wildfly": {"datasource"}, // Per-datasource JDBC pool metrics (wildfly.datasource.connections.*)
	// Observability / messaging probes — one series per broker endpoint
	"pulsar": {"endpoint"}, // Apache Pulsar: one broker per endpoint URL
	// Storage probes — one series per physical device.
	"smart": {"smart.device", "reason"}, // S.M.A.R.T.: one series per disk (sata/nvme)

	// SNMP polling — one series per (target, interface row); metric_type
	// separates interface / system / status families.
	// consul: health.checks emits one series per state (critical/warning/passing).
	"consul":      {"metric_type", "state"},
	"dns_latency": {"name", "resolver", "metric_type"},
	"docker":      {"container_id", "container_name", "metric_type", "core", "source"},
	"http_check":  {"target", "metric_type"},
	"icmp_check":  {"target", "metric_type"},
	"tcp_dial":    {"target", "metric_type"},
	"snmp_poll":   {"instance", "if_index", "metric_type", "reason", "source", "state", "table"}, // reason: discovery failures; source: discovery seeds; state: topology sweep state
	// haproxy: one series per (proxy, component) pair; metric_type
	// separates sessions / throughput / error / request families.
	"haproxy": {"proxy", "component", "metric_type"},
	// elasticsearch: GC collectors, indexing/search operations, and thread
	// pools each emit multiple datapoints under the same metric name.
	"elasticsearch": {
		"metric_type",
		"collector",   // elasticsearch.jvm.gc.collections.* — young|old
		"operation",   // elasticsearch.indexing/search.operations.* — index|query|fetch
		"thread_pool", // elasticsearch.thread_pool.tasks.* — per thread pool name
	},
	// hyperv: per-VM series are discriminated by vm name; vm.count by state bucket.
	"hyperv": {"hyperv.vm.name", "state", "metric_type"},
	// modbus: register.name and register.address identify the register;
	// host and modbus.unit_id distinguish probe instances.
	"modbus": {"register.name", "register.address", "host", "modbus.unit_id", "metric_type"},
	// otlp_receiver and prometheus_scrape are NOT listed here: their label
	// sets are arbitrary and externally controlled, so they key on the full
	// tag set instead (see fullTagKeyProbes) — no series collapses on any
	// sink, bounded by the cache cardinality cap.
	//
	// exec: dynamic perfdata/JSON metric names carry identity in the
	// metric name itself (senhub.exec.<label>); no per-series labels to
	// discriminate beyond the probe instance.
	"exec": {"metric_type"},
	// varnish: cache.operations collapsed via result tag; thread.operations
	// via operation tag; all other metrics are single-instance per probe.
	"varnish": {"result", "operation", "metric_type"},

	// Messaging probes
	"kafka": {
		"topic",       // per-topic metrics (kafka.topic.partitions, lag_sum, …)
		"partition",   // per-partition metrics (offsets, replicas, consumer offsets/lag)
		"group",       // per-consumer-group metrics (members, offset, lag, lag_sum)
		"metric_type", // separates broker / topic / partition / consumer_group families
	},
	// jenkins: job/node/executor counts collapse onto one metric name per
	// family, discriminated by status (success/failure/…), state (busy/free)
	// or job name; metric_type separates the jobs/nodes/queue families.
	"jenkins": {"job", "status", "state", "metric_type"},

	// Cassandra — operation (read|write) discriminates request metrics;
	// collector discriminates GC metrics. metric_type separates families.
	"cassandra": {"operation", "collector", "metric_type"},
	// opensearch: GC collectors, indexing/search operations, and thread
	// pools are the three axes that produce distinct per-series values.
	"opensearch": {
		"collector",   // opensearch.jvm.gc.collections.* — young|old
		"operation",   // opensearch.indexing/search.operations.* — index|query|fetch
		"thread_pool", // opensearch.thread_pool.tasks.* — per thread pool name
	},

	// Application monitoring probes
	"solr": {"core"}, // per-core metrics (solr.document.count, solr.index.size)
	// memcached: network by direction (transmit/receive), operations by result
	// (hit/miss), commands by command (get/set/flush), cpu.usage by state (user/system).
	// memcached: one series per polled server beside the per-command and
	// per-state breakdowns; instance is what tells two servers apart.
	"memcached": {"instance", "result", "command", "state", "direction", "metric_type"},
	// nvidia: one series per GPU card; gpu.index + gpu.name uniquely
	// identify a card within the host, gpu.uuid is added for stable joins.
	"nvidia": {"gpu.index", "gpu.name", "gpu.uuid", "metric_type"},
	// unifi: per-type inventory (device_type), per-device health
	// (device_name+device_type), per-AP stats (device_name), WAN
	// throughput (direction=transmit|receive via network.io.direction) —
	// all distinct time series that can coexist in a single cycle.
	"unifi": {"device_type", "device_name", "direction"},
	// winservices: per-service metrics (windows.service.state /
	// windows.service.status) are discriminated by service name; without
	// this tag in the key all services collapse to one cache slot.
	"winservices": {"windows.service.name", "metric_type"},

	// mongodb: per-operation (insert/query/…), per-type (resident/virtual,
	// read/write cache), per-database series discriminated by tag.
	"mongodb": {
		"operation", // opcounters and document ops: insert/query/update/delete/getmore/command
		"type",      // memory type: resident/virtual; cache type: read/write
		"database",  // per-database dbStats metrics
	},

	// Database probes — the probes emit multiple datapoints per OTel metric
	// name discriminated by attribute tags (see docs/developer-guide/otel/
	// senhub-semantic-conventions.md §4.13 for the full collapse list).
	"clickhouse": {"instance"}, // multi-instance: one series per scraped endpoint
	"redis": {
		"instance",    // one probe per Redis server (host:port)
		"db",          // redis.db.keys{db=0|1|...} / redis.db.expires / redis.db.avg_ttl — per-logical-db
		"state",       // redis.cpu.time{state=sys|user|sys_children|user_children}
		"cmd",         // redis.cmd.calls{cmd=get|set|...} / redis.cmd.usec — per-command
		"master",      // redis.sentinel.master.{status,slaves,sentinels}{master=<name>} — per monitored master
		"metric_type", // separates overview / connections / memory / throughput / cache / keyspace / replication / persistence / cpu / commands families
	},
	"mssql": {
		"database",  // sqlserver.database.io{database=…} + sqlserver.database.status{database=…}
		"direction", // sqlserver.database.io{direction=read|write}
	},
	"mysql": {
		"kind",         // mysql.threads{kind=running|connected}
		"command",      // mysql.commands{command=select|insert|...}
		"error",        // mysql.connection.errors{error=aborted_clients|...}
		"status",       // mysql.buffer_pool.data_pages{status=dirty}
		"state",        // senhub.db.mysql.transaction.count{state=committed|rolled_back}
		"io.direction", // senhub.db.mysql.io{io.direction=read|write}
		"role",         // senhub.db.replication.role/health (per-instance, role tag carries semantic)
		"database",     // per-database opt-in metrics
		"table",        // per-table opt-in metrics
	},
	"postgresql": {
		"state",     // postgresql.backends{state=active|idle|idle_in_transaction}
		"operation", // postgresql.wal.lag{operation=replay}
		"role",      // senhub.db.replication.role/health
		"schema",    // bloat per-table
		"table",     // bloat per-table + size per-table
		"database",  // per-database opt-in metrics
	},
	"oracle": {
		"instance",   // one series per monitored db (oracle://host:port/service)
		"status",     // oracle.sessions.count{status=active|inactive}
		"tablespace", // oracle.tablespace.used/total{tablespace=...}
		"wait_class", // oracle.wait_class.total{wait_class=...}
		"metric_type",
	},

	// Message broker probes
	"rabbitmq": {"node", "vhost", "queue"}, // per-node (node) and per-queue (vhost+queue) metrics
	// ActiveMQ — per-destination metrics use destination + destination_type
	// to distinguish queues from topics and individual destination instances.
	"activemq": {"destination", "destination_type", "metric_type"},
	// Ceph — cluster-level metrics are single-instance on "instance"
	// (the REST API endpoint); pool metrics add "pool" to disambiguate
	// per-pool series (ceph.pool.*).
	"ceph": {"instance", "pool"},
	// Proxmox VE — one series per node, per VM/container (vmid), and per
	// storage pool. proxmox.vm.type (qemu/lxc) is contextual: two VMs with
	// the same vmid but different types cannot coexist, so it does not add
	// discriminating power and is intentionally omitted.
	"proxmox": {
		"proxmox.node",      // Proxmox cluster node name
		"proxmox.vmid",      // VM/LXC numeric ID (unique per cluster)
		"proxmox.vm.name",   // VM/LXC display name (redundant with vmid but declared in multi_instance_labels)
		"proxmox.storage",   // Storage pool name
		"proxmox.task.type", // Failed task type (vzdump, qmstart, ...)
		// Disks and ZFS pools follow the hw.* convention: hw.id is the disk
		// serial or the pool name, and each hw.state / *.state value is its
		// own series. hw.name (device path) is contextual but a declared label.
		"hw.id",
		"hw.name",
		"hw.state",
		"hw.physical_disk.state",
		"hw.logical_disk.state",
		"proxmox.vm.backup.state",
		"proxmox.storage.state",
		"proxmox.task.state",
		"proxmox.ha.resource",
		"proxmox.ha.resource.state",
		"proxmox.ha.quorum.state",
		"proxmox.replication.job",
		"proxmox.replication.job.state",
	},

	// Kubernetes — one series per resource instance; the discriminant
	// tag identifies the node, pod, container, or deployment.
	"kubelet_stats": {"k8s.node.name", "k8s.namespace.name", "k8s.pod.name", "k8s.container.name", "direction", "reason"},
	"kubernetes": {
		"k8s.node.name",       // per-node metrics (k8s.node.*)
		"k8s.pod.name",        // per-pod metrics (k8s.pod.*)
		"k8s.namespace.name",  // namespace scopes pods, containers, deployments
		"k8s.container.name",  // per-container metrics (k8s.container.*)
		"k8s.deployment.name", // per-deployment metrics (k8s.deployment.*)
		// Workload kinds beyond Deployment share one tag pair rather than one
		// tag per kind, so a dashboard can group across kinds without knowing
		// the list. Both are needed: two kinds may carry the same name in the
		// same namespace (a Job and the CronJob that created it, commonly).
		"k8s.workload.name", // statefulset/daemonset/replicaset/job/cronjob
		"k8s.workload.kind",
		// Without this, a container flipping between ImagePullBackOff and
		// CrashLoopBackOff overwrites its own cache slot and the reason a
		// dashboard shows is whichever arrived last.
		"k8s.container.waiting.reason",
		// Storage, quota and autoscaling scopes. `phase` in particular: the
		// one-hot phase series share a metric name and differ only by it, so
		// without this every phase of a volume overwrites the previous one and
		// the cache reports whichever arrived last.
		"k8s.persistentvolume.name",
		"k8s.persistentvolumeclaim.name",
		"phase",
		"k8s.resourcequota.name",
		"k8s.resourcequota.resource",
		"k8s.hpa.name",
	},

	// Docker Swarm — cluster-scoped series. Every one-hot family here shares a
	// metric name and differs only by its state tag, so without those tags each
	// state overwrites the previous and the cache reports whichever arrived
	// last: a node would appear to be in exactly one of ready/down/unknown at
	// random.
	// chrony — the one-hot state series share a metric name and differ only by
	// their reason, so without this each reason would overwrite the previous in
	// the cache and the endpoint would report whichever arrived last.
	"chrony": {
		"reason",
	},

	// ntp — same one-hot reason series as chrony, plus the server tag: a host
	// measured against two references produces two of every series, and
	// without the discriminant the second would overwrite the first, hiding
	// the disagreement that is the whole point of naming more than one.
	"ntp": {
		"reason",
		"server",
	},

	"swarm": {
		"swarm.cluster.name", // per-cluster, declared on every series of the probe
		"swarm.node.name",
		"swarm.node.id", // per-node task placement, which carries no hostname
		"swarm.node.role",
		"swarm.service.name",
		"swarm.service.mode",
		"state",        // node state, task lifecycle, service update state
		"availability", // active / pause / drain
		"reachability", // manager reachability
		// The overlay map: one series per (service, segment) pair, so both
		// sides of the pair must split. Without the network tag a service on
		// three overlays would report one attachment.
		"swarm.network.name",
		"swarm.network.subnet",
		// Published ports: a service publishing 80 and 443 is two series, and
		// the same port number can be published by tcp and udp at once.
		"swarm.port.published",
		"swarm.port.target",
		"swarm.port.mode",
		"network.transport",
	},

	// Application server probes
	"tomcat": {
		"connector", // HTTP/AJP connector (requests, bytes, threads, errors, processing_time)
		"collector", // JVM GC collector (gc count + elapsed)
		"context",   // Servlet context (sessions)
	},

	// IBM i / Power Systems — collectors emit multiple rows per metric
	// name, one per resource instance. These tags identify the instance.
	"ibmi": {
		// Job identity (active_job, msgw_job, scheduled_job top-N,
		// query_supervisor). job_name is fully-qualified NUMBER/USER/PROG.
		"job_name", "job_user", "subsystem", "internal_job_id",
		// Work queues & spool backlog (job_queue, output_queue,
		// message_queue multi-instance, spooled_file).
		"queue_name", "queue_library",
		// Storage pools & ASPs (asp, memory_pool, disk_status). The asp
		// collector names the pool asp_number and the user_storage one
		// names it asp: one user holds storage in several pools, so the
		// second identifies as much as the first. asp_type describes
		// the pool the number already names.
		"asp_number", "asp", "asp_type", "pool_name", "pool_id",
		"unit_number", "device_name",
		// DB & journaling (sys_table_stats, index_advisor, journal_*).
		"table_schema", "table_name", "key_columns",
		"journal", "journal_library",
		"receiver", "receiver_library",
		// Identity, security, config (user_profile, user_storage,
		// system_value, library_list, license).
		"user", "user_name", "schema",
		// The class a profile belongs to, which is the whole of what
		// user_profile.count_by_class reports: without it the classes
		// landed on one slot and every one but the last was dropped.
		"user_class",
		"sysval",
		// special_auth is what user_profile.count_by_special_auth splits
		// on; query_type separates the queries one job runs.
		"special_auth", "query_type",
		"library",
		"product_id", "feature_id",
		// Network (netstat_listener, netstat_interface,
		// netstat_connection, http_server, jvm).
		"address", "local_port", "port_name", "protocol",
		"tcp_state", "interface",
		// The line an interface binds to. The address identifies it;
		// the line describes which physical line carries it.
		"line_description",
		"server_name",
		// Compliance & hardware (ptf_group, watch_info,
		// hardware_resource, authority_collection).
		// program describes the object a watch session watches, which
		// session_id identifies.
		"group", "session_id", "program", "category",
		// Dimensions on count_by_* aggregates.
		"status", "state", "job_type", "type",
		// Event discriminants (history_log, message_queue,
		// audit_journal, msgw_job events).
		"message_id", "message_type", "entry_type",
		"from_job", "from_user", "from_program",
		// Probe self-observability (per-collector health metrics).
		"collector",
	},

	// CouchDB — method and status collapse one OTel name onto N series.
	"couchdb": {"method", "status"},
}

// MetricCache stores the latest metrics in memory with TTL, organized like a TSDB
type MetricCache struct {
	mu sync.RWMutex
	// TSDB-like structure: unique key -> latest metric
	// Key format: probe_name:metric_name:discriminant_tags
	// Example: "cpu:usage_percent:core=0" or "redfish:storage.drive.temperature:drive_id=disk.bay.0"
	// Only discriminant tags are in the key - contextual tags are in CachedMetric.Tags
	timeSeries map[string]CachedMetric
	// unregisteredTypes remembers the probe types already reported as
	// missing from DiscriminantTagsRegistry: the warning is for the
	// developer, once, not one line per datapoint for the process lifetime.
	unregisteredTypes sync.Map
	// Index by probe for fast probe-specific queries
	probeIndex map[string]map[string]bool // probe_name -> set of ts_keys
	ttl        time.Duration
	// maxSeries caps the number of distinct time series. Once reached,
	// NEW series are dropped (counted under reason "http_cache_cap")
	// while existing series keep updating — continuity of known series
	// is preferred over admitting unbounded new cardinality. TTL
	// eviction frees slots, so a dropped-then-expired series can be
	// re-admitted later. 0 = unbounded.
	maxSeries int
	// cadences holds how often each probe collects, keyed by the
	// case-folded probe name. A probe slower than the TTL vouches for its
	// last value until its next run is due; without it an hourly probe
	// was served for five minutes an hour and absent the other
	// fifty-five, on PRTG, Nagios and Prometheus alike.
	cadences map[string]time.Duration
	// firstData holds, per case-folded probe name, a channel closed when
	// the probe's first points land; a pull handler waits on it instead
	// of polling. One entry per probe name asked about, removed on close.
	firstData map[string]chan struct{}
	stopChan  chan struct{}
	logger    *logger.ModuleLogger
}

// CachedMetric represents a stored metric with metadata
type CachedMetric struct {
	Value      interface{}
	Timestamp  time.Time
	Unit       string
	ProbeName  string
	MetricName string
	Tags       map[string]string

	// PRTGChannel is the exact name a probe pins with the private
	// prtg_channel_exact tag; prtg_metric_id stays a push-only override.
	PRTGChannel string

	// Histogram is the native distribution payload for OTLP-ingested
	// explicit-bucket histograms. Nil for every scalar metric.
	Histogram *datapoint.HistogramValue

	// Typed passthrough data (e.g. a MIB DESCRIPTION) destined only for the
	// OTLP description and the Prometheus HELP line. PRTG/Nagios outputs read
	// this struct directly and ignore this field, so it alters no channel name
	// or key.
	Description string
}

// NewMetricCache creates a new metric cache with the specified TTL and
// the default cardinality cap (override via SetMaxSeries).
func NewMetricCache(ttl time.Duration, logger *logger.ModuleLogger) *MetricCache {
	return &MetricCache{
		timeSeries: make(map[string]CachedMetric),
		probeIndex: make(map[string]map[string]bool),
		ttl:        ttl,
		maxSeries:  DefaultMaxCacheSeries,
		cadences:   make(map[string]time.Duration),
		firstData:  make(map[string]chan struct{}),
		logger:     logger,
	}
}

// HasProbeData reports whether the cache holds data for the probe. Unlike
// FirstDataSignal it records nothing, so it is safe on names taken from a
// request.
func (c *MetricCache) HasProbeData(probeName string) bool {
	key := strings.ToLower(probeName)
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.probeIndex[key]) > 0
}

// FirstDataSignal returns a channel that is closed once the cache holds
// data for the probe: already closed if it does.
func (c *MetricCache) FirstDataSignal(probeName string) <-chan struct{} {
	key := strings.ToLower(probeName)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.probeIndex[key]) > 0 {
		done := make(chan struct{})
		close(done)
		return done
	}
	ch, ok := c.firstData[key]
	if !ok {
		ch = make(chan struct{})
		c.firstData[key] = ch
	}
	return ch
}

// NoteProbeCadence records how often the named probe collects.
func (c *MetricCache) NoteProbeCadence(probeName string, interval time.Duration) {
	if probeName == "" || interval <= 0 {
		return
	}
	c.mu.Lock()
	c.cadences[strings.ToLower(probeName)] = interval
	c.mu.Unlock()
}

// liveWindowLocked is how long a value of the probe stays current: the
// TTL, plus one and a half cadences for a probe whose cadence is known.
// The caller holds c.mu.
func (c *MetricCache) liveWindowLocked(probeName string) time.Duration {
	return c.ttl + c.cadences[strings.ToLower(probeName)]*3/2
}

// retireSupersededLocked drops, for each probe (case-folded name) that
// just delivered a batch, the series its previous runs reported and this
// one did not: a series stored more than half a cadence before the batch.
// A probe whose target went down reports only that; its other values were
// served as current until the live window closed, on PRTG, Nagios and
// Prometheus alike (#951). Batches of one run arrive seconds apart and
// are kept together; a probe with no known cadence is left alone. The
// caller holds c.mu.
func (c *MetricCache) retireSupersededLocked(probes map[string]bool, arrival time.Time) {
	for idxKey := range probes {
		interval := c.cadences[idxKey]
		if interval <= 0 {
			continue
		}
		for tsKey := range c.probeIndex[idxKey] {
			m, ok := c.timeSeries[tsKey]
			if !ok || arrival.Sub(m.Timestamp) <= interval/2 {
				continue
			}
			delete(c.timeSeries, tsKey)
			delete(c.probeIndex[idxKey], tsKey)
		}
		if len(c.probeIndex[idxKey]) == 0 {
			delete(c.probeIndex, idxKey)
		}
	}
}

// ForgetProbes drops every series of the named probes and their
// cadence. Names are matched case-folded, like the index.
func (c *MetricCache) ForgetProbes(probeNames []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range probeNames {
		idxKey := strings.ToLower(name)
		for tsKey := range c.probeIndex[idxKey] {
			delete(c.timeSeries, tsKey)
		}
		delete(c.probeIndex, idxKey)
		delete(c.cadences, idxKey)
	}
}

// IsLive reports whether a cached value is still current at now.
func (c *MetricCache) IsLive(metric CachedMetric, now time.Time) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return now.Sub(metric.Timestamp) <= c.liveWindowLocked(metric.ProbeName)
}

// SetMaxSeries overrides the cardinality cap. 0 disables it. Existing
// entries above a lowered cap are not evicted — the cap only governs
// admission of new series.
func (c *MetricCache) SetMaxSeries(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxSeries = n
}

// generateTimeSeriesKey creates a unique key for a time series based on probe, metric name,
// and ONLY discriminant tags (tags that identify unique metric instances).
//
// This implements the Universal Uniqueness Rule (RUU) from TIME_SERIES_KEY_DESIGN.md:
// Keys are unique IF AND ONLY IF the metric values can be different.
//
// Example:
//   - CPU probe with core=0 and core=1 → different keys (different CPU cores)
//   - Same CPU core with different "platform" tags → SAME key (contextual metadata)
//   - Redfish with different drive_id → different keys (different physical drives)
//   - Same drive with different "endpoint" URL → SAME key (same physical drive, DNS changed)
//
// This ensures:
//   - Time series continuity when metadata changes (endpoint, hostname, etc.)
//   - Proper cardinality (only multi-instance metrics create multiple series)
//   - Filtering still works (all tags preserved in CachedMetric.Tags)
//
// fullTagKeyProbes are the probes whose incoming label set is arbitrary and
// externally controlled: the OTLP receiver ingests whatever attributes a
// remote sender attaches, and prometheus_scrape re-emits whatever label sets a
// scraped target exposes. A fixed DiscriminantTagsRegistry list cannot
// enumerate those, so the cache keys them on their FULL tag set (identical to
// the OTLP strategy's own store, metric_store.go storeKey) — every distinct
// series stays distinct instead of collapsing onto one slot per metric name.
// The cache cardinality cap (DefaultMaxCacheSeries) bounds the memory a remote
// producer can drive; that cap exists precisely for these two probes.
var fullTagKeyProbes = map[string]bool{
	"otlp_receiver":     true,
	"prometheus_scrape": true,
}

func (c *MetricCache) generateTimeSeriesKey(probeName, probeType, metricName string, tags map[string]string) string {
	// External-origin probes with arbitrary label sets key on the full tag
	// set so no series collapses (see fullTagKeyProbes).
	if fullTagKeyProbes[probeType] {
		return fullTagKey(probeName, metricName, tags)
	}

	// Get discriminant tags for this probe type from registry
	// Use probeType (technical identifier: "redfish", "cpu", etc.) for lookup
	// NOT probeName (unique instance name: "redfish", "redfish2", etc.)
	discriminantTagNames, exists := DiscriminantTagsRegistry[probeType]
	if !exists {
		// Unknown probe type - log warning and use no discriminant tags
		// This is safe: creates single time series per metric (like system-level probes)
		if _, warned := c.unregisteredTypes.LoadOrStore(probeType, true); !warned {
			c.logger.Warn().
				Str("probe_name", probeName).
				Str("probe_type", probeType).
				Str("metric_name", metricName).
				Msg("Probe type not in DiscriminantTagsRegistry - using no discriminant tags")
		}
		discriminantTagNames = []string{}
	}

	// Extract only discriminant tag values that are present
	var tagParts []string
	discriminantTagKeys := make([]string, 0, len(discriminantTagNames))

	for _, tagName := range discriminantTagNames {
		if _, exists := tags[tagName]; exists {
			discriminantTagKeys = append(discriminantTagKeys, tagName)
		}
	}

	// Sort discriminant tag keys for consistent key generation
	for i := 0; i < len(discriminantTagKeys); i++ {
		for j := i + 1; j < len(discriminantTagKeys); j++ {
			if discriminantTagKeys[i] > discriminantTagKeys[j] {
				discriminantTagKeys[i], discriminantTagKeys[j] = discriminantTagKeys[j], discriminantTagKeys[i]
			}
		}
	}

	// Build tag string from discriminant tags only
	for _, k := range discriminantTagKeys {
		tagParts = append(tagParts, fmt.Sprintf("%s=%s", k, tags[k]))
	}

	// Create unique key: probe:metric:discriminant_tags
	if len(tagParts) > 0 {
		return fmt.Sprintf("%s:%s:%s", probeName, metricName, joinStrings(tagParts, ","))
	}
	return fmt.Sprintf("%s:%s", probeName, metricName)
}

// fullTagKey builds a time-series key from every tag except the systematic
// identity tags (already in the prefix), so a probe with an arbitrary,
// externally-controlled label set keeps each distinct series distinct. Mirrors
// the OTLP strategy store's storeKey to keep the two stores consistent.
func fullTagKey(probeName, metricName string, tags map[string]string) string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		if k == "probe_name" || k == "probe_type" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	tagParts := make([]string, 0, len(keys))
	for _, k := range keys {
		tagParts = append(tagParts, escapeKeyPart(k)+"="+escapeKeyPart(tags[k]))
	}
	if len(tagParts) > 0 {
		return fmt.Sprintf("%s:%s:%s", probeName, metricName, joinStrings(tagParts, ","))
	}
	return fmt.Sprintf("%s:%s", probeName, metricName)
}

// escapeKeyPart makes a tag key/value injective under the `,`/`=` join used by
// fullTagKey, so two distinct externally-controlled tag sets (e.g.
// {a:"1,b=2"} vs {a:"1", b:"2"}) cannot alias onto one cache slot. The
// fast-path leaves separator-free values byte-identical, so ordinary series
// keys are unchanged.
func escapeKeyPart(s string) string {
	if !strings.ContainsAny(s, `\,=`) {
		return s
	}
	return strings.NewReplacer(`\`, `\\`, ",", `\,`, "=", `\=`).Replace(s)
}

// AddDataPointsWithTransformer adds data points to the cache using external transformer
func (c *MetricCache) AddDataPointsWithTransformer(dataPoints []datapoint.DataPoint, transformerRegistry *transformers.TransformerRegistry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.logger.Debug().
		Int("data_points", len(dataPoints)).
		Msg("Cache - Adding data points")

	now := time.Now()
	batchProbes := map[string]bool{}
	defer c.retireSupersededLocked(batchProbes, now)
	defer c.releaseFirstDataWaitersLocked(batchProbes)

	for _, dp := range dataPoints {
		// Convert tags from []tags.Tag to map[string]string
		tags := make(map[string]string)
		var prtgChannel string
		for _, tag := range dp.Tags {
			if tag.Private {
				// prtg_metric_id is deliberately ignored here: the pull
				// endpoint has always rendered transformer names, and
				// PRTG keys channel history by name.
				if tag.Key == "prtg_channel_exact" {
					prtgChannel = tag.Value
				}
				continue
			}
			tags[tag.Key] = tag.Value
		}

		// Get probe name and type from tags
		probeName := tags["probe_name"]
		probeType := tags["probe_type"]

		// ⚠️ DEBUG: Log if probe_name or probe_type is missing or empty
		if probeName == "" {
			c.logger.Warn().
				Str("metric_name", dp.Name).
				Interface("all_tags", tags).
				Msg("MISSING PROBE_NAME: Metric has no probe_name tag!")
			probeName = "unknown" // Fallback for metrics without probe_name
		}
		if probeType == "" {
			c.logger.Error().
				Str("metric_name", dp.Name).
				Str("probe_name", probeName).
				Interface("all_tags", tags).
				Msg("MISSING PROBE_TYPE: Metric has no probe_type tag! Probe not properly initialized with SetProbeType(). Falling back to probe_name.")
			probeType = probeName // Fallback to probe_name if type missing
		}

		// Generate unique time series key
		tsKey := c.generateTimeSeriesKey(probeName, probeType, dp.Name, tags)

		// Get transformer to resolve unit
		// IMPORTANT: Use probeType (technical identifier like "redfish", "cpu")
		// NOT probeName (display name like "storage-me5024", "redfish2")
		// This ensures multiple probes of the same type share the same transformer definitions
		transformer, err := transformerRegistry.LoadTransformer(probeType, "friendly")
		if err != nil {
			c.logger.Warn().
				Err(err).
				Str("probe_name", probeName).
				Str("probe_type", probeType).
				Msg("Failed to get transformer for unit resolution")
		}

		// Resolve unit using transformer
		unit := ""
		if transformer != nil {
			unit = transformer.GetUnit(dp.Name)
		}
		// Fallback to a producer-supplied unit tag when no transformer
		// definition names the metric. Definition-less metrics (OTLP-
		// ingested, typed pass-through) carry their unit on this tag;
		// without the fallback the pull path (Prometheus/PRTG) would drop
		// it even though the OTLP push path already reads the same tag.
		if unit == "" {
			unit = tags["unit"]
		}

		// Note: Unit corrections are now applied earlier in the data processing pipeline (data_store.go)
		// before routing to strategies, so datapoints here already have corrected values

		// Store the metric (value already corrected by data_store.go)
		cachedMetric := CachedMetric{
			Value:       dp.Value,
			Timestamp:   now, // Use consistent timestamp for write batch
			Unit:        unit,
			ProbeName:   probeName,
			MetricName:  dp.Name,
			Tags:        tags,
			Histogram:   dp.Histogram,
			PRTGChannel: prtgChannel,
			Description: dp.Description,
		}

		// TSDB approach: Store/replace metric by unique key (deduplication at write-time)
		existingMetric, exists := c.timeSeries[tsKey]
		if exists {
			c.logger.Debug().
				Str("ts_key", tsKey).
				Time("old_timestamp", existingMetric.Timestamp).
				Time("new_timestamp", cachedMetric.Timestamp).
				Msg("Replacing existing metric in time series")
		} else {
			// Cardinality cap: refuse NEW series past maxSeries while
			// existing series keep updating. TTL cleanup frees slots.
			if c.maxSeries > 0 && len(c.timeSeries) >= c.maxSeries {
				agentstate.IncrementHTTPCacheDropped(dropReasonCacheCap)
				c.logger.Debug().
					Str("ts_key", tsKey).
					Str("metric_name", dp.Name).
					Str("probe_name", probeName).
					Int("max_series", c.maxSeries).
					Msg("Cache at cardinality cap - dropping new time series")
				continue
			}
			c.logger.Debug().
				Str("ts_key", tsKey).
				Str("metric_name", dp.Name).
				Str("probe_name", probeName).
				Msg("Adding new metric to time series")
		}

		c.timeSeries[tsKey] = cachedMetric

		// Update probe index. Key on the case-folded probe name so the pull
		// endpoints (which look up a case-folded name — see GetProbeMetrics
		// and HandleInfoTags) resolve a probe whatever the casing of its
		// configured name. Storing verbatim here made any probe with an
		// uppercase letter in its name invisible to PRTG/Nagios/tags (#625).
		idxKey := strings.ToLower(probeName)
		if c.probeIndex[idxKey] == nil {
			c.probeIndex[idxKey] = make(map[string]bool)
		}
		c.probeIndex[idxKey][tsKey] = true
		batchProbes[idxKey] = true

		c.logger.Debug().
			Str("ts_key", tsKey).
			Str("probe", probeName).
			Str("metric", dp.Name).
			Interface("value", dp.Value).
			Str("unit", unit).
			Msg("Cache - Stored metric")
	}
}

// releaseFirstDataWaitersLocked wakes the requests waiting on the first
// data of each probe that just delivered a batch. The caller holds c.mu.
func (c *MetricCache) releaseFirstDataWaitersLocked(probes map[string]bool) {
	for key := range probes {
		if ch, ok := c.firstData[key]; ok {
			close(ch)
			delete(c.firstData, key)
		}
	}
}

// cleanup removes expired metrics from the cache
func (c *MetricCache) cleanup() {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	expiredKeys := make([]string, 0)

	// Find expired metrics
	for key, metric := range c.timeSeries {
		if now.Sub(metric.Timestamp) > c.liveWindowLocked(metric.ProbeName) {
			expiredKeys = append(expiredKeys, key)
		}
	}

	// Remove expired metrics
	for _, key := range expiredKeys {
		metric := c.timeSeries[key]
		delete(c.timeSeries, key)

		// Update probe index (case-folded key, mirroring the write path — #625)
		idxKey := strings.ToLower(metric.ProbeName)
		if probeKeys, exists := c.probeIndex[idxKey]; exists {
			delete(probeKeys, key)
			if len(probeKeys) == 0 {
				delete(c.probeIndex, idxKey)
			}
		}
	}

	if len(expiredKeys) > 0 {
		c.logger.Debug().
			Int("expired_count", len(expiredKeys)).
			Msg("Cache - Cleaned up expired metrics")
	}
}

// GetAllMetrics returns all metrics currently in the cache
func (c *MetricCache) GetAllMetrics() []CachedMetric {
	c.mu.RLock()
	defer c.mu.RUnlock()

	metrics := make([]CachedMetric, 0, len(c.timeSeries))
	for _, metric := range c.timeSeries {
		metrics = append(metrics, metric)
	}

	return metrics
}

// GetProbeMetrics returns all metrics for a specific probe
func (c *MetricCache) GetProbeMetrics(probeName string) []CachedMetric {
	c.mu.RLock()
	defer c.mu.RUnlock()

	metrics := make([]CachedMetric, 0)

	// Case-fold the lookup so callers that pass a verbatim configured name
	// (e.g. the Nagios checks path) resolve the same probe the pull handlers
	// do — the index is keyed case-folded (#625).
	if keys, exists := c.probeIndex[strings.ToLower(probeName)]; exists {
		for key := range keys {
			if metric, exists := c.timeSeries[key]; exists {
				metrics = append(metrics, metric)
			}
		}
	}

	return metrics
}

// GetCacheInfo returns cache statistics
func (c *MetricCache) GetCacheInfo() CacheInfoResponse {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return CacheInfoResponse{
		TotalMetrics: len(c.timeSeries),
		ProbeCount:   len(c.probeIndex),
		TTL:          formatTTL(c.ttl),
	}
}

// formatTTL formats a duration into a human-readable string
func formatTTL(d time.Duration) string {
	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60
	seconds := int(d.Seconds()) % 60

	if hours > 0 {
		if minutes > 0 {
			return fmt.Sprintf("%d hour%s %d minute%s", hours, pluralize(hours), minutes, pluralize(minutes))
		}
		return fmt.Sprintf("%d hour%s", hours, pluralize(hours))
	}

	if minutes > 0 {
		if seconds > 0 && minutes < 5 { // Show seconds for short durations
			return fmt.Sprintf("%d minute%s %d second%s", minutes, pluralize(minutes), seconds, pluralize(seconds))
		}
		return fmt.Sprintf("%d minute%s", minutes, pluralize(minutes))
	}

	return fmt.Sprintf("%d second%s", seconds, pluralize(seconds))
}

// pluralize returns "s" if count != 1, otherwise empty string
func pluralize(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// ProbeStatistics represents statistics for a single probe
type ProbeStatistics struct {
	Name         string    `json:"name"`
	MetricsCount int       `json:"metrics_count"`
	LastUpdate   time.Time `json:"last_update"`
	// LiveWindow is how long after LastUpdate the probe's values stay
	// current, which grows with the probe's own cadence.
	LiveWindow time.Duration `json:"-"`
	// TargetUp carries the probe's own verdict on whether what it watches
	// answered, read from the `senhub.<area>.up` series that 49 probe
	// types emit. Nil when the probe emits none, which is the case for
	// every probe that measures this host rather than reaching out.
	//
	// It is deliberately NOT the probe's health: a database that refuses
	// the connection is a successful collection reporting a down target,
	// so health stays "ok" and this says the other half. Without it the
	// console called such a probe green and the operator had only a line
	// in the log to tell them otherwise.
	TargetUp *bool `json:"target_up,omitempty"`
	// TargetMetric names the series TargetUp was read from, so the
	// console can say which measurement it is quoting.
	TargetMetric string `json:"target_metric,omitempty"`
}

// upVerdict reads a `senhub.<area>.up` series as a boolean. Probes write
// it as a number (1 or 0); anything else is not a verdict and is ignored
// rather than guessed at.
func upVerdict(v interface{}) (bool, bool) {
	switch n := v.(type) {
	case int:
		return n != 0, true
	case int32:
		return n != 0, true
	case int64:
		return n != 0, true
	case float32:
		return n != 0, true
	case float64:
		return n != 0, true
	case bool:
		return n, true
	}
	return false, false
}

// isUpMetric matches the naming convention the probes share:
// senhub.<area>.up, and nothing deeper (senhub.db.replica.up is about
// one replica, not about the target as a whole).
func isUpMetric(name string) bool {
	return strings.HasPrefix(name, "senhub.") && strings.HasSuffix(name, ".up") &&
		strings.Count(name, ".") == 2
}

// GetProbeStatistics returns statistics for each probe
func (c *MetricCache) GetProbeStatistics() map[string]ProbeStatistics {
	c.mu.RLock()
	defer c.mu.RUnlock()

	probeStats := make(map[string]ProbeStatistics)

	for probeName, tsKeys := range c.probeIndex {
		if probeName == "" {
			probeName = "unknown"
		}

		metricCount := len(tsKeys)
		var lastUpdate time.Time
		var targetUp *bool
		targetMetric := ""

		// Track latest update time for each probe
		for tsKey := range tsKeys {
			metric, exists := c.timeSeries[tsKey]
			if !exists {
				continue
			}
			if lastUpdate.IsZero() || metric.Timestamp.After(lastUpdate) {
				lastUpdate = metric.Timestamp
			}
			if !isUpMetric(metric.MetricName) {
				continue
			}
			up, ok := upVerdict(metric.Value)
			if !ok {
				continue
			}
			// A probe can watch several targets from one configuration
			// (several URLs, several hosts). One down among them is what
			// the operator needs to see, so a single false wins.
			if targetUp == nil || *targetUp {
				v := up
				targetUp = &v
				targetMetric = metric.MetricName
			}
		}

		probeStats[probeName] = ProbeStatistics{
			Name:         probeName,
			MetricsCount: metricCount,
			LastUpdate:   lastUpdate,
			LiveWindow:   c.liveWindowLocked(probeName),
			TargetUp:     targetUp,
			TargetMetric: targetMetric,
		}
	}

	return probeStats
}

// GetDebugInfo returns detailed cache information for debugging
func (c *MetricCache) GetDebugInfo() DebugCacheResponse {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entries := make([]DebugCacheEntry, 0, len(c.timeSeries))
	summary := make(map[string]int)

	for key, metric := range c.timeSeries {
		entries = append(entries, DebugCacheEntry{
			Key:       key,
			Name:      metric.MetricName,
			Value:     metric.Value,
			Timestamp: metric.Timestamp,
			Unit:      metric.Unit,
			ProbeName: metric.ProbeName,
			Tags:      metric.Tags,
			Age:       time.Since(metric.Timestamp).String(),
		})

		// Build summary by probe
		summary[metric.ProbeName]++
	}

	return DebugCacheResponse{
		TotalEntries: len(c.timeSeries),
		CacheTTL:     c.ttl.String(),
		Entries:      entries,
		Summary:      summary,
	}
}

// StartCleanupRoutine starts the background cleanup goroutine. The
// stop channel is re-made on every call: the HTTP strategy restarts
// the server (Shutdown → Start) on a port or bind-address change, and
// a single construction-time channel left the cleanup goroutine dead
// after the first restart (unbounded cache growth) and panicked
// (close of closed channel) on the second (#270). Idempotent: a call
// while the routine is already running is a no-op.
func (c *MetricCache) StartCleanupRoutine() {
	c.mu.Lock()
	if c.stopChan != nil {
		c.mu.Unlock()
		return
	}
	c.stopChan = make(chan struct{})
	stop := c.stopChan
	interval := c.ttl / 2 // Cleanup every half TTL
	c.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				c.cleanup()
			case <-stop:
				return
			}
		}
	}()
}

// Stop stops the cache cleanup routine. Idempotent.
func (c *MetricCache) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopChan != nil {
		close(c.stopChan)
		c.stopChan = nil
	}
}

// UpdateTTL updates the cache TTL dynamically
func (c *MetricCache) UpdateTTL(newTTL time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	oldTTL := c.ttl
	c.ttl = newTTL

	c.logger.Info().
		Dur("old_ttl", oldTTL).
		Dur("new_ttl", newTTL).
		Msg("Cache TTL updated dynamically")
}

// CacheInfoResponse represents cache statistics
type CacheInfoResponse struct {
	TotalMetrics int    `json:"total_metrics"`
	ProbeCount   int    `json:"probe_count"`
	TTL          string `json:"ttl"`
}

// DebugCacheEntry represents a single cache entry for debugging
type DebugCacheEntry struct {
	Key       string            `json:"key"`
	Name      string            `json:"name"`
	Value     interface{}       `json:"value"`
	Timestamp time.Time         `json:"timestamp"`
	Unit      string            `json:"unit"`
	ProbeName string            `json:"probe_name"`
	Tags      map[string]string `json:"tags"`
	Age       string            `json:"age"`
}

// DebugCacheResponse represents the complete cache state for debugging
type DebugCacheResponse struct {
	TotalEntries int               `json:"total_entries"`
	CacheTTL     string            `json:"cache_ttl"`
	Entries      []DebugCacheEntry `json:"entries"`
	Summary      map[string]int    `json:"summary"`
}

// Helper function to join strings (since we removed dependency on strings.Join)
func joinStrings(strs []string, sep string) string {
	if len(strs) == 0 {
		return ""
	}
	if len(strs) == 1 {
		return strs[0]
	}

	result := strs[0]
	for i := 1; i < len(strs); i++ {
		result += sep + strs[i]
	}
	return result
}

// GetStatistics returns cache statistics for administration
func (c *MetricCache) GetStatistics() CacheStatistics {
	c.mu.RLock()
	defer c.mu.RUnlock()

	stats := CacheStatistics{
		TotalMetrics: len(c.timeSeries),
		Probes:       make([]ProbeStatistics, 0),
	}

	// Count metrics per probe
	probeMetrics := make(map[string]int)
	lastUpdated := make(map[string]time.Time)

	for _, metric := range c.timeSeries {
		probeMetrics[metric.ProbeName]++
		if existing, ok := lastUpdated[metric.ProbeName]; !ok || metric.Timestamp.After(existing) {
			lastUpdated[metric.ProbeName] = metric.Timestamp
		}
	}

	// Create probe statistics
	for probeName, count := range probeMetrics {
		stats.Probes = append(stats.Probes, ProbeStatistics{
			Name:         probeName,
			MetricsCount: count,
			LastUpdate:   lastUpdated[probeName],
			LiveWindow:   c.liveWindowLocked(probeName),
		})
	}

	return stats
}

// Clear removes all cached metrics
func (c *MetricCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.logger.Info().
		Int("cleared_metrics", len(c.timeSeries)).
		Msg("Clearing all cached metrics")

	// Clear all data structures
	c.timeSeries = make(map[string]CachedMetric)
	c.probeIndex = make(map[string]map[string]bool)
}

// CacheStatistics represents cache statistics for administration
type CacheStatistics struct {
	TotalMetrics int               `json:"total_metrics"`
	Probes       []ProbeStatistics `json:"probes"`
}
