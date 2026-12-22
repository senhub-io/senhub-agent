<img src="../../assets/probe-logos/oracle_enterprise.svg" alt="" class="probe-page-logo probe-page-logo-si">

!!! warning
    **License: Enterprise**: requires an Enterprise license.

# Oracle Database (Enterprise)

The Oracle Enterprise probe monitors Oracle Database Enterprise Edition instances, collecting performance and availability metrics from the in-memory diagnostic views: `v$sysmetric` (1-minute load-profile rates), `v$session` (optional session sampling), `v$sqlstats` (Top SQL), `v$active_session_history` (ASH, only when enabled, see below), the `gv$` cluster views for **Real Application Clusters (RAC)**, and `v$dataguard_stats` for **Data Guard** standby lag. It also measures its own query activity and database-session cost so you can assess the cost of monitoring.

One probe instance monitors one Oracle service (SID / PDB); add more instances for additional databases. The monitored instance is also emitted as a `db` entity so it appears in the topology view, anchored from the moment the probe starts even while the database is unreachable.

!!! note "Diagnostics Pack licensing"
    `v$active_session_history` (ASH) is part of the Oracle **Diagnostics Pack**,
    a separately licensed option of Enterprise Edition. The probe queries it only
    when `diagnostics_pack: true` **and** the instance's
    `CONTROL_MANAGEMENT_PACK_ACCESS` is `DIAGNOSTIC` or `DIAGNOSTIC+TUNING` (read
    from `v$parameter` at the first collection, then hourly). Set it only on a
    database licensed for the pack. Session sampling and Top SQL are separate
    features: they read `v$session` and `v$sqlstats`, not ASH or AWR, and need no
    Oracle pack. The `awr.*` metrics come from `v$sysmetric`, not from AWR, and
    also need no pack. For a Standard Edition instance, the Core
    [Oracle Database](oracle.md) probe also works.

## Oracle licensing: which view needs which pack

| View | Feature using it | Pack needed |
|------|------------------|-------------|
| `v$version`, `v$instance`, `v$database` | Inventory and version detection | None |
| `v$sysmetric` | Load profile and `awr.*` rates | None |
| `v$parameter` | Reading `CONTROL_MANAGEMENT_PACK_ACCESS` | None |
| `v$session`, `gv$session` | Session sampling | None |
| `v$sqlstats`, `gv$sqlstats` | Top SQL | None |
| `v$mystat`, `v$statname` | Collector self-measurement | None |
| `gv$instance`, `gv$sysstat` | RAC instance count, SQL*Net traffic and global-cache blocks | None |
| `v$dataguard_stats` | Data Guard lag | None. Active Data Guard is needed only to open a standby read-only, not to read this view |
| `v$active_session_history` | ASH, only with `diagnostics_pack: true` and the required pack-access setting | Diagnostics Pack |

The probe never reads:

- AWR history views `DBA_HIST_*`. Oracle lists `DBA_HIST_SNAPSHOT`, `DBA_HIST_DATABASE_INSTANCE`, `DBA_HIST_SNAP_ERROR`, `DBA_HIST_SEG_STAT`, `DBA_HIST_SEG_STAT_OBJ` and `DBA_HIST_UNDOSTAT` as free, but the probe does not read those either.
- `DBA_ADDM_*`, `DBA_ADVISOR_*`, `DBMS_WORKLOAD_REPOSITORY`, `DBMS_ADDM` and `DBMS_PERF` (Diagnostics Pack).
- `V$SQL_MONITOR`, `V$SQL_PLAN_MONITOR` and `DBMS_SQLTUNE` (Tuning Pack).

**Collected data:**

- Instance reachability
- AWR-equivalent per-second rates: DB time, DB CPU, hard/soft parses, logical and physical reads/writes, executions
- Optional session sampling: average active sessions (AAS) by wait class, event, SQL id, service, module, client machine and container, plus blocked sessions and blocking chains
- Top SQL: deltas in elapsed time, CPU time, executions, buffer gets, disk reads and rows processed, without reading or sending SQL text
- Active Session History: active sessions by wait class, and sessions on CPU
- RAC (optional): open instance count and per-instance SQL*Net traffic and global-cache blocks received
- Data Guard: redo apply lag and transport lag on the standby
- Collector self-measurement: per-query duration, runs, errors and timeouts, plus the CPU, logical reads, hard parses, executions and network bytes sent by the probe's own database session

All metrics are emitted under the `senhub.oracle_enterprise.*` namespace. Wait-class and per-RAC-instance series carry attributes (`wait_class`, `rac.instance`) that keep instances distinct in OTLP/Prometheus and act as filters in the Sensor URLs tab of the console. Session-sampling and Top SQL series use their listed dimension attributes in the same way.

## Quick Start

### Basic Configuration

```yaml
# probes.d/40-oracle-enterprise.yaml — each file under probes.d/ is a YAML array of probes
- name: oracle-enterprise-prod
  type: oracle_enterprise
  params:
    dsn: "oracle://monitoring:${secret:oracle-prod.password}@oracle.company.com:1521/ORCLPDB1"
    interval: 300
    timeout: 30
    collect_rac: true
```

The `dsn` is a standard Oracle connection URL — `oracle://user:password@host:port/service`. The `${secret:...}` reference resolves the password from the OS-native secret store (see [Configuration](../configuration.md)); inline plaintext is auto-sealed on install.

### Single-instance database (no RAC)

Disable the `gv$` cluster queries on a non-clustered instance to avoid needless work:

```yaml
# probes.d/40-oracle-enterprise.yaml
- name: oracle-enterprise-single
  type: oracle_enterprise
  params:
    dsn: "oracle://monitoring:${secret:oracle-single.password}@db1.company.com:1521/XEPDB1"
    interval: 300
    collect_rac: false
```

### Enable session sampling on one instance

Session sampling is off by default. Measure its cost on your database before leaving it enabled:

```yaml
# probes.d/40-oracle-enterprise.yaml
- name: oracle-enterprise-sessions
  type: oracle_enterprise
  params:
    dsn: "oracle://monitoring:${secret:oracle-single.password}@db1.company.com:1521/XEPDB1"
    interval: 300
    timeout: 30
    query_timeout: 5
    rac_scope: local
    collect_rac: false
    session_sampling: true
    session_sampling_interval: 1
    session_top_n: 10
```

With `rac_scope: local`, session sampling and Top SQL read `v$` views and tag data for the connected instance. Use `local` on one probe per instance, or `cluster` on one probe per cluster. Never use both approaches for the same cluster, or its sessions and SQL activity are counted twice.

### RAC scope and query timeouts

`rac_scope` controls session sampling and Top SQL:

- `local` (default) reads `v$` views and tags the connected instance with `inst_id`.
- `cluster` reads `gv$` views and tags every instance with `rac.instance`.

`collect_rac` is unchanged and always reads `gv$` views for RAC metrics. With one probe per instance, enable `collect_rac` on only one of them.

`timeout` remains the budget for a whole collection, 30 seconds by default. `query_timeout` sets a separate timeout for each query, 5 seconds by default, and cannot exceed `timeout`. A slow query family does not stop the other families from running.

## Configuration Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:bd7df6394da243551611ca60565e95e3068dd154f7749072e25542301d8194a7 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `dsn` | Yes | - | Connection string carrying user, password, host, port and service name. A secret: reference it with `${secret:…}`, `${env:…}` or `${file:…}` rather than writing it in the file. Example: `oracle://monitor:secret@db01.example.com:1521/ORCL` |
| `interval` | No | `300` | Seconds between collections |
| `timeout` | No | `30` | Query timeout per cycle, in seconds |
| `collect_rac` | No | `true` | Query the gv$ cluster views for RAC metrics; false on a single-instance database |
| `diagnostics_pack` | No | `false` | Query v$active_session_history (ASH), a view of the Oracle Diagnostics Pack. Enable only when this database is licensed for the Diagnostics Pack; ASH is also skipped while the instance's CONTROL_MANAGEMENT_PACK_ACCESS parameter is not DIAGNOSTIC or DIAGNOSTIC+TUNING |
| `rac_scope` | No | `local` | local reads v$ views and tags the connected instance; cluster reads gv$ views for every RAC instance. Use cluster on one probe per cluster, or local on one probe per instance, never both. One of `local`, `cluster` |
| `query_timeout` | No | `5` | Timeout of each individual query, in seconds (at most timeout) |
| `session_sampling` | No | `false` | Sample active sessions from v$session about once a second on a dedicated connection and publish average active sessions by wait class, event, SQL id, service, module, machine and container. Needs no Oracle pack |
| `session_sampling_interval` | No | `1` | Seconds between two session samples (1 to 60); the agent backs off to 2x then 5x when a sample takes more than 200 ms |
| `session_top_n` | No | `10` | Values kept per dimension of session sampling; the rest is summed as other |
| `top_sql` | No | `true` | Publish the top statements by elapsed time and by CPU from v$sqlstats, as deltas, identified by sql_id only. Needs no Oracle pack |
| `top_sql_interval` | No | `300` | Seconds between two top SQL readings (at least 60) |
| `top_sql_limit` | No | `10` | Statements kept per ranking (elapsed time, CPU) |

<!-- schema:params:end -->

## Metrics Collected

All metrics carry `engine`, `instance`, `server.address`, `server.port` and `service` attributes identifying the database. Families that split by a dimension (wait class, RAC instance) use an OTel attribute rather than separate metric names.

### Overview

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.oracle_enterprise.up` | `1` | `1` when the instance answered this cycle, else `0` |

### AWR (v$sysmetric)

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.oracle_enterprise.awr.db_time` | `s` | Database time consumed per second |
| `senhub.oracle_enterprise.awr.db_cpu` | `s` | Database CPU time consumed per second |
| `senhub.oracle_enterprise.awr.parse.hard` | `{parse}/s` | Hard parses per second |
| `senhub.oracle_enterprise.awr.parse.soft` | `{parse}/s` | Soft parses per second |
| `senhub.oracle_enterprise.awr.logical_reads` | `{read}/s` | Logical reads per second |
| `senhub.oracle_enterprise.awr.physical_reads` | `{read}/s` | Physical reads per second |
| `senhub.oracle_enterprise.awr.physical_writes` | `{write}/s` | Physical writes per second |
| `senhub.oracle_enterprise.awr.executions` | `{execution}/s` | SQL executions per second |

### Session sampling

Enable with `session_sampling: true`. The agent uses a second, dedicated connection to read active, non-idle user sessions from `v$session` about once per configured interval. Sessions belonging to the monitoring user itself are excluded. This is not the Diagnostics Pack's Active Session History and needs no Oracle pack.

At each collection, the probe publishes AAS over the sampling interval. Sessions on CPU count as wait class `CPU`. Each event, SQL id, service, module, client machine and container breakdown is limited to the top N values, with the rest summed as `other`.

| Metric | Unit | Attributes | Description |
|--------|------|------------|-------------|
| `senhub.oracle_enterprise.sessions.active` | `{session}` | `wait_class`, `rac.instance` | Average active sessions over the sampling interval, by wait class |
| `senhub.oracle_enterprise.sessions.active_by_event` | `{session}` | `event`, `rac.instance` | Average active sessions, by wait event |
| `senhub.oracle_enterprise.sessions.active_by_sql` | `{session}` | `sql_id`, `rac.instance` | Average active sessions, by SQL id |
| `senhub.oracle_enterprise.sessions.active_by_service` | `{session}` | `service_name`, `rac.instance` | Average active sessions, by service |
| `senhub.oracle_enterprise.sessions.active_by_module` | `{session}` | `module`, `rac.instance` | Average active sessions, by module |
| `senhub.oracle_enterprise.sessions.active_by_machine` | `{session}` | `machine`, `rac.instance` | Average active sessions, by client machine |
| `senhub.oracle_enterprise.sessions.active_by_container` | `{session}` | `con_id`, `rac.instance` | Average active sessions, by container |
| `senhub.oracle_enterprise.sessions.blocked` | `{session}` | `rac.instance` | Average number of sessions waiting on another session |
| `senhub.oracle_enterprise.sessions.blocking_chains` | `{chain}` | None | Most root blockers seen in one sample over the interval |
| `senhub.oracle_enterprise.session_sampling.samples` | `{sample}` | None | Session samples taken |
| `senhub.oracle_enterprise.session_sampling.period` | `s` | None | Effective sampling period |
| `senhub.oracle_enterprise.session_sampling.skipped` | `{sample}` | None | Lost samples; counter |

When a sample takes more than 200 ms, the period backs off to 2x and then 5x the configured interval. It returns to the configured interval after a run of fast samples. The effective period and lost samples are published so you can detect the backoff.

### Top SQL

Top SQL is enabled by default. The probe reads `v$sqlstats`, or `gv$sqlstats` with `rac_scope: cluster`, and publishes deltas since the previous reading for the top N statements by elapsed time and the top N by CPU time. The first reading only sets the baseline.

Statements are identified by `sql_id` and plan hash only. The agent never reads or sends SQL text. The query is bounded to statements active since the previous reading, computed on the database clock, and to 2000 rows.

| Metric | Unit | Attributes | Description |
|--------|------|------------|-------------|
| `senhub.oracle_enterprise.top_sql.elapsed_time` | `s` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | Elapsed-time delta since the previous reading |
| `senhub.oracle_enterprise.top_sql.cpu_time` | `s` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | CPU-time delta since the previous reading |
| `senhub.oracle_enterprise.top_sql.executions` | `{execution}` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | Execution-count delta |
| `senhub.oracle_enterprise.top_sql.buffer_gets` | `{get}` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | Buffer-gets delta |
| `senhub.oracle_enterprise.top_sql.disk_reads` | `{read}` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | Disk-reads delta |
| `senhub.oracle_enterprise.top_sql.rows_processed` | `{row}` | `sql_id`, `plan_hash_value`, `con_id`, `rac.instance` | Rows-processed delta |
| `senhub.oracle_enterprise.top_sql.cursors` | `{cursor}` | None | Statements read from `v$sqlstats` in the last reading |

### Collector self-measurement

Self-measurement is always on. Use it to check query health and what monitoring costs on the database. Per-query metrics carry `query` and `family` attributes. When the database is unreachable, the failed connection attempt is counted under the query name `ping`.

| Metric | Unit | Attributes | Description |
|--------|------|------------|-------------|
| `senhub.oracle_enterprise.collector.query.duration` | `s` | `query`, `family` | Duration of the query's last run |
| `senhub.oracle_enterprise.collector.query.runs` | `{run}` | `query`, `family` | Query runs; counter |
| `senhub.oracle_enterprise.collector.query.errors` | `{error}` | `query`, `family` | Query errors; counter |
| `senhub.oracle_enterprise.collector.query.timeouts` | `{timeout}` | `query`, `family` | Query timeouts; counter |
| `senhub.oracle_enterprise.collector.session.cpu_time` | `s` | None | CPU time used by the probe's own database session; counter |
| `senhub.oracle_enterprise.collector.session.logical_reads` | `{read}` | None | Logical reads by the probe's own database session; counter |
| `senhub.oracle_enterprise.collector.session.hard_parses` | `{parse}` | None | Hard parses by the probe's own database session; counter |
| `senhub.oracle_enterprise.collector.session.executions` | `{execution}` | None | Executions by the probe's own database session; counter |
| `senhub.oracle_enterprise.collector.session.network.sent` | `By` | None | Bytes sent by the probe's own database session; counter |

The session-cost metrics come from `v$mystat`, with statistic names resolved through `v$statname`.

### ASH (v$active_session_history, only with `diagnostics_pack: true`)

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.oracle_enterprise.ash.active_sessions` | `{session}` | Active sessions over the last 5 minutes, split by `wait_class` |
| `senhub.oracle_enterprise.ash.cpu_sessions` | `{session}` | Active sessions on CPU over the last 5 minutes |

### RAC (gv$ views — when `collect_rac: true`)

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.oracle_enterprise.rac.instances` | `{instance}` | Number of open cluster instances |
| `senhub.oracle_enterprise.rac.network.io` | `By` | Cumulative SQL*Net bytes, per RAC instance (`rac.instance` attribute) |
| `senhub.oracle_enterprise.rac.gc.blocks_received` | `{block}` | Cumulative global-cache CR blocks received, per RAC instance (`rac.instance` attribute) |

`rac.network.io` and `rac.gc.blocks_received` are cumulative **counters** — consumers should apply a `rate()` (or PRTG delta) to read per-second throughput.

### Data Guard (v$dataguard_stats)

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.oracle_enterprise.dataguard.apply_lag` | `s` | Redo apply lag on the standby |
| `senhub.oracle_enterprise.dataguard.transport_lag` | `s` | Redo transport lag to the standby |

!!! note "Optional families"
    RAC metrics are only collected when `collect_rac: true` **and** the `gv$`
    views are accessible. Data Guard metrics are only emitted when
    `v$dataguard_stats` returns rows (a standby / Data Guard configuration);
    a primary-only instance simply reports no Data Guard series. Session sampling
    and Top SQL require Oracle 12.1 or later and are skipped on 11g. Each family
    is independent — a failure or timeout in one does not prevent the others from
    emitting.

## Requirements

- **Oracle Database Enterprise Edition.** The **Diagnostics Pack** is needed only if you enable ASH with `diagnostics_pack: true`. Session sampling, Top SQL and collector self-measurement need no Oracle pack.
- A **database user** with `CREATE SESSION` and `SELECT` on the views for the features you use: `v$sysmetric`, `v$parameter`, `v$version`, `v$instance`, `v$database`, `v$dataguard_stats`, `v$session`, `v$sqlstats`, `v$mystat` and `v$statname`; `v$active_session_history` only with `diagnostics_pack: true`; `gv$instance` and `gv$sysstat` for RAC; and `gv$session` and `gv$sqlstats` with `rac_scope: cluster`. Granting `SELECT_CATALOG_ROLE` is a shortcut that covers these views; no administrative rights are required.
- Network path from the agent host to the database listener (default TCP port 1521).
- With `session_sampling: true`, the probe opens a second database session for sampling.

### Version support

The probe reads `v$instance.version` and adapts its queries to the database version. Session sampling and Top SQL need Oracle 12.1 or later; on 11g they are skipped and one warning is written to the log. On 18c and later, the full release is logged as `version_full`.

Version handling is tested in unit tests against 12.1, 19c and 23ai version strings. Validation on real 19c and 23ai databases is pending.

### Query allow-list

Every query the probe can run is declared in a fixed list, with an allowed set of views per family. The build fails if a query reads a view outside that list or reads a licensed-pack view outside the Diagnostics Pack gate.

## Outputs

Oracle Enterprise metrics are available through every configured output — OTLP, Prometheus, and the pull formats (PRTG, Nagios, Web UI). For PRTG and Nagios, query the probe by its configured `name`:

```bash
curl "http://localhost:8080/api/{agentkey}/prtg/metrics/oracle-enterprise-prod"
curl "http://localhost:8080/api/{agentkey}/nagios/metrics/oracle-enterprise-prod"
```

## Metric reference

Every metric this probe can emit. **Metric** is the OpenTelemetry name the
OTLP, Prometheus and Zabbix outputs derive theirs from. **Name** is what a
[Nagios check](../nagios.md) and the API `metrics=` filter match.
**PRTG channel** is the label PRTG shows, placeholders filled from the
series' tags.

<!-- schema:metrics:start -->
<!-- Generated from the probe's definition. Run `make docs-metrics` after changing it. -->

| Metric | Name | PRTG channel | Unit | Description |
|---|---|---|---|---|
| `senhub.oracle_enterprise.up` | `oracle_enterprise_up` | Instance Reachable | # | 1 when the Oracle instance answered this cycle, else 0 |
| `senhub.oracle_enterprise.awr.db_time` | `oracle_enterprise_awr_db_time` | DB Time / s | s | Database time consumed per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.db_cpu` | `oracle_enterprise_awr_db_cpu` | DB CPU / s | s | Database CPU time consumed per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.parse.hard` | `oracle_enterprise_awr_parse_hard` | Hard Parses / s | # | Hard parse count per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.parse.soft` | `oracle_enterprise_awr_parse_soft` | Soft Parses / s | # | Soft parse count per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.logical_reads` | `oracle_enterprise_awr_logical_reads` | Logical Reads / s | # | Logical reads per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.physical_reads` | `oracle_enterprise_awr_physical_reads` | Physical Reads / s | # | Physical reads per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.physical_writes` | `oracle_enterprise_awr_physical_writes` | Physical Writes / s | # | Physical writes per second (v$sysmetric) |
| `senhub.oracle_enterprise.awr.executions` | `oracle_enterprise_awr_executions` | Executions / s | # | SQL executions per second (v$sysmetric) |
| `senhub.oracle_enterprise.ash.active_sessions` | `oracle_enterprise_ash_active_sessions` | Active Sessions ({wait_class}) | # | Active sessions over the last 5 minutes, per wait class (ASH) |
| `senhub.oracle_enterprise.ash.cpu_sessions` | `oracle_enterprise_ash_cpu_sessions` | Active Sessions On CPU | # | Active sessions on CPU over the last 5 minutes (ASH) |
| `senhub.oracle_enterprise.rac.instances` | `oracle_enterprise_rac_instance_count` | RAC Instances | # | Number of open cluster instances visible via gv$instance |
| `senhub.oracle_enterprise.rac.network.io` | `oracle_enterprise_rac_network_bytes` | SQL*Net Bytes (inst {inst_id}) | Bytes | Cumulative SQL*Net bytes exchanged with clients, per RAC instance |
| `senhub.oracle_enterprise.rac.gc.blocks_received` | `oracle_enterprise_rac_gc_blocks_received` | GC CR Blocks Received (inst {inst_id}) | # | Cumulative global-cache CR blocks received, per RAC instance |
| `senhub.oracle_enterprise.dataguard.apply_lag` | `oracle_enterprise_dataguard_apply_lag` | Data Guard Apply Lag | s | Redo apply lag on the standby, in seconds (v$dataguard_stats) |
| `senhub.oracle_enterprise.dataguard.transport_lag` | `oracle_enterprise_dataguard_transport_lag` | Data Guard Transport Lag | s | Redo transport lag to the standby, in seconds (v$dataguard_stats) |
| `senhub.oracle_enterprise.sessions.active` | `oracle_enterprise_session_active` | Active Sessions ({wait_class}, inst {inst_id}) | # | Average active sessions over the collection interval, per wait class (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_event` | `oracle_enterprise_session_active_by_event` | Active Sessions, event {event} (inst {inst_id}) | # | Average active sessions over the collection interval, per event (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_sql` | `oracle_enterprise_session_active_by_sql` | Active Sessions, SQL {sql_id} (inst {inst_id}) | # | Average active sessions over the collection interval, per SQL statement (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_service` | `oracle_enterprise_session_active_by_service` | Active Sessions, service {service_name} (inst {inst_id}) | # | Average active sessions over the collection interval, per service (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_module` | `oracle_enterprise_session_active_by_module` | Active Sessions, module {module} (inst {inst_id}) | # | Average active sessions over the collection interval, per module (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_machine` | `oracle_enterprise_session_active_by_machine` | Active Sessions, machine {machine} (inst {inst_id}) | # | Average active sessions over the collection interval, per machine (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.active_by_container` | `oracle_enterprise_session_active_by_container` | Active Sessions, container {con_id} (inst {inst_id}) | # | Average active sessions over the collection interval, per container (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.blocked` | `oracle_enterprise_session_blocked` | Blocked Sessions (inst {inst_id}) | # | Average sessions waiting on another session over the collection interval (v$session / gv$session) |
| `senhub.oracle_enterprise.sessions.blocking_chains` | `oracle_enterprise_session_blocking_chains` | Blocking Chains | # | Most root blockers seen in one sample (v$session / gv$session) |
| `senhub.oracle_enterprise.session_sampling.samples` | `oracle_enterprise_session_sampling_samples` | Session Samples | # | Samples taken over the interval from v$session / gv$session |
| `senhub.oracle_enterprise.session_sampling.period` | `oracle_enterprise_session_sampling_period` | Session Sampling Period | s | Effective sampling period after back-off for v$session / gv$session |
| `senhub.oracle_enterprise.session_sampling.skipped` | `oracle_enterprise_session_sampling_skipped` | Session Samples Lost | # | Cumulative samples lost to back-off or failures while sampling v$session / gv$session |
| `senhub.oracle_enterprise.top_sql.elapsed_time` | `oracle_enterprise_top_sql_elapsed_time` | Elapsed Time (SQL {sql_id}, inst {inst_id}) | s | Elapsed time delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.cpu_time` | `oracle_enterprise_top_sql_cpu_time` | CPU Time (SQL {sql_id}, inst {inst_id}) | s | CPU time delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.executions` | `oracle_enterprise_top_sql_executions` | Executions (SQL {sql_id}, inst {inst_id}) | # | Execution count delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.buffer_gets` | `oracle_enterprise_top_sql_buffer_gets` | Buffer Gets (SQL {sql_id}, inst {inst_id}) | # | Buffer gets delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.disk_reads` | `oracle_enterprise_top_sql_disk_reads` | Disk Reads (SQL {sql_id}, inst {inst_id}) | # | Disk reads delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.rows_processed` | `oracle_enterprise_top_sql_rows_processed` | Rows Processed (SQL {sql_id}, inst {inst_id}) | # | Rows processed delta over top_sql_interval for each SQL statement (v$sqlstats / gv$sqlstats) |
| `senhub.oracle_enterprise.top_sql.cursors` | `oracle_enterprise_top_sql_cursors` | Top SQL Cursors Read | # | SQL statements read from v$sqlstats / gv$sqlstats in the last run |
| `senhub.oracle_enterprise.collector.query.duration` | `oracle_enterprise_collector_query_duration` | Query Duration ({query}) | s | Duration of the last run of each probe query against its source view, fetch included |
| `senhub.oracle_enterprise.collector.query.runs` | `oracle_enterprise_collector_query_runs` | Query Runs ({query}) | # | Runs of each probe query against its source view |
| `senhub.oracle_enterprise.collector.query.errors` | `oracle_enterprise_collector_query_errors` | Query Errors ({query}) | # | Errors from each probe query against its source view, including timeouts |
| `senhub.oracle_enterprise.collector.query.timeouts` | `oracle_enterprise_collector_query_timeouts` | Query Timeouts ({query}) | # | Runs of each probe query against its source view stopped by query_timeout |
| `senhub.oracle_enterprise.collector.session.cpu_time` | `oracle_enterprise_collector_session_cpu` | Agent Session CPU | s | CPU used by the probe's own database session (v$mystat) |
| `senhub.oracle_enterprise.collector.session.logical_reads` | `oracle_enterprise_collector_session_logical_reads` | Agent Session Logical Reads | # | Logical reads by the probe's own database session (v$mystat) |
| `senhub.oracle_enterprise.collector.session.hard_parses` | `oracle_enterprise_collector_session_hard_parses` | Agent Session Hard Parses | # | Hard parses by the probe's own database session (v$mystat) |
| `senhub.oracle_enterprise.collector.session.executions` | `oracle_enterprise_collector_session_executions` | Agent Session Executions | # | Executions by the probe's own database session (v$mystat) |
| `senhub.oracle_enterprise.collector.session.network.sent` | `oracle_enterprise_collector_session_network_sent` | Agent Session Bytes Sent | Bytes | Network bytes sent by the probe's own database session (v$mystat) |

<!-- schema:metrics:end -->
