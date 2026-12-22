<img src="../../assets/probe-logos/oracle_enterprise.svg" alt="" class="probe-page-logo probe-page-logo-si">

!!! warning
    **License: Pro**: requires a Pro or Enterprise license.

# Oracle ADR Diagnostic Files

The Oracle ADR probe, with type `oracle_adr`, reads Oracle diagnostic files directly on the database host. It follows the database alert log of every Automatic Diagnostic Repository (ADR) home under `adr_base`, the ASM alert log, and the listener log. It can also read an audit directory containing one `.aud` file per SYSDBA or SYSOPER session.

The probe needs no database account and runs no SQL. It emits OTLP log records and its own metrics, but no database entity. Use a SQL probe, such as [Oracle Database (Enterprise)](oracle_enterprise.md), for database entities and SQL-based metrics.

**Collected data:**

- Database and ASM alert records, with severity derived from the ADR level or error content
- Failed listener connections and TNS errors, plus counters for successful and failed connections
- Privileged audit sessions from `audit_file_dest`
- File read, rotation, truncation and decoding counters
- Followed-file and audit-directory gauges

## Quick Start

### Basic Configuration

```yaml
# probes.d/40-oracle-adr.yaml: each file under probes.d/ is a YAML array of probes
- name: oracle-adr-db1
  type: oracle_adr
  params:
    adr_base: "/u01/app/oracle"
    audit_dest: "/u01/app/oracle/admin/ORCL/adump"
    sources: ["alert", "asm", "listener"]
    start_at: end
```

`adr_base` is the ADR base, normally the database `diagnostic_dest`. At least one of `adr_base`, `alert_logs` or `audit_dest` is required. The default `sources` value follows all three log sources: `alert`, `asm` and `listener`.

### Explicit Log Files and Text Format

```yaml
# probes.d/40-oracle-adr.yaml
- name: oracle-adr-explicit
  type: oracle_adr
  params:
    alert_logs:
      - "/u01/app/oracle/diag/rdbms/orcl/ORCL/trace/alert_ORCL.log"
      - "/u01/app/oracle/diag/tnslsnr/db1/listener/trace/listener.log"
    format: text
    start_at: beginning
    bookmark_path: "/var/lib/senhub-agent/oracle-adr-explicit.oracle_adr.json"
```

Explicit entries in `alert_logs` are followed in addition to discovered files. A `.xml` entry is read as XML, and any other extension is read as text. `format` selects the format for discovered logs: `xml` by default, or `text`.

## Configuration Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:ec114b2ad6255d8595bcd70eea516f236745060bffedcc4aaab93b7519e72c9e -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `adr_base` | In practice | - | Oracle ADR base directory used to discover database, ASM, and listener logs. Example: `/u01/app/oracle` |
| `alert_logs` | No | - | Explicit alert or listener log files to follow in addition to discovered files. Example: `/u01/app/oracle/diag/rdbms/orcl/ORCL/trace/alert_ORCL.log` |
| `sources` | No | `[alert asm listener]` | Discovered source subset; supported values are alert, asm, and listener. Defaults to all three. Example: `alert,listener` |
| `format` | No | `xml` | Format of discovered alert and listener logs. One of `xml`, `text`. Example: `xml` |
| `audit_dest` | No | - | audit_file_dest directory containing .aud files; empty disables audit collection. Example: `/u01/app/oracle/admin/ORCL/adump` |
| `poll_interval` | No | `2` | Polling interval in seconds for database and ASM alert logs; minimum 1. Example: `2` |
| `listener_poll_interval` | No | `5` | Polling interval in seconds for listener logs; minimum 1. Example: `5` |
| `audit_scan_interval` | No | `60` | Interval in seconds between audit directory scans; minimum 5. Example: `60` |
| `max_read_bytes` | No | `1048576` | Maximum bytes read per file per poll; minimum 4096. Example: `1048576` |
| `audit_max_files` | No | `200` | Maximum audit files examined per scan; minimum 1. Example: `200` |
| `start_at` | No | `end` | Position used for files without a usable bookmark. One of `end`, `beginning`. Example: `end` |
| `listener_max_clients` | No | `50` | Maximum distinct listener client tuples before aggregation into other; minimum 1. Example: `50` |
| `bookmark_path` | No | - | Bookmark file path; empty uses the agent state directory and probe name. Example: `/var/lib/senhub-agent/oracle-adr.oracle_adr.json` |
| `interval` | No | `60` | Metrics collection interval in seconds; minimum 10. Example: `60` |

<!-- schema:params:end -->

Alert and ASM logs are polled every `poll_interval` seconds, with a default of 2. Listener logs use `listener_poll_interval`, with a default of 5. The audit directory is scanned every `audit_scan_interval` seconds, with a default of 60. The minimum values are 1, 1 and 5 seconds respectively.

Each file read is bounded by `max_read_bytes` per poll, which defaults to 1048576 bytes and has a minimum of 4096. Each audit scan processes at most `audit_max_files` files, which defaults to 200, and reads at most 64 KiB from each audit file.

The read position is stored in `bookmark_path`. By default, the bookmark is `<probe name>.oracle_adr.json` in the agent state directory. After an agent restart, reading resumes from this bookmark. At the first start without a bookmark, `start_at: end` starts at the end of each existing file, while `start_at: beginning` reads the existing content once.

An ADR rotation, where `log.xml` is renamed to `log_N.xml`, is detected using the file inode and a CRC of its first 1000 bytes. The unread tail of the rotated file is read before the new file. A truncated file is read again from the start. A record that is still being written is left for the next poll, so a partial record is not emitted.

Successful listener connections are counted rather than emitted individually. Counts are kept per service, client address and program, with at most `listener_max_clients` distinct combinations per home, which defaults to 50. Remaining combinations are grouped under `other`. Counters are published every `interval` seconds, which defaults to 60 and has a minimum of 10.

## What is collected

### Logs

Every database alert and ASM record becomes one OTLP log record. ADR severity levels map as follows:

| ADR level or record content | Severity |
|---|---|
| Level 1 | FATAL |
| Level 2 | ERROR |
| Level 8 | WARN |
| Level 16 | INFO |
| Type `INCIDENT_ERROR` or `ERROR` | Raised to ERROR |
| `ORA-00600`, `ORA-07445` or `ORA-04031` | Raised to ERROR |
| Text record containing an ORA code | ERROR |

Failed listener connections, meaning a return code other than 0, and records containing TNS errors are emitted as ERROR records. Routine listener commands such as `service_update`, `status` and `ping` are dropped. Successful connections are represented only by `senhub.oracle.listener.connections`.

Audit records use the event name `oracle.audit.session`, with one record per privileged session. Each audit file is read once, when it is at least 2 seconds old: records the database appends to the same file later in the session (statements audited with `AUDIT_SYS_OPERATIONS`) are not read. A status other than 0 produces WARN severity. INCIDENT_ERROR alert records use the event name `oracle.adr.incident`.

Log attributes include the ADR source and home, file path and name, ADR organization and component identifiers, message identifiers and type, level, host, process, container and incident fields, and extracted error codes. Listener records add command, service and client fields. Audit records add action, database user, privilege, operating-system user, terminal, status, database ID and session ID.

The record timestamp is the time written by Oracle. The observed timestamp is the time at which the probe read the record.

### Metrics

All counters are cumulative since the agent started. Every datapoint also has the fixed tag `metric_type=oracle_adr`.

| Metric | Type | Unit | Attributes | Description |
|---|---|---|---|---|
| `senhub.oracle.adr.records` | Counter | `{record}` | `oracle.adr.source`, `oracle.adr.home`, `oracle.adr.severity` | OTLP log records emitted by source, home and severity |
| `senhub.oracle.adr.errors` | Counter | `{error}` | `oracle.adr.source`, `oracle.adr.home`, `oracle.error.code` | ORA and TNS error codes found in records |
| `senhub.oracle.listener.connections` | Counter | `{connection}` | `oracle.adr.home`, `oracle.service.name`, `client.address`, `oracle.client.program`, `oracle.listener.result` | Listener connections by service, client and result |
| `senhub.oracle.adr.read` | Counter | `By` | `log.file.path` | Bytes read from each followed file |
| `senhub.oracle.adr.rotations` | Counter | `{rotation}` | `log.file.path` | Rotations detected for each followed file |
| `senhub.oracle.adr.truncations` | Counter | `{truncation}` | `log.file.path` | Truncations detected for each followed file |
| `senhub.oracle.adr.decode_errors` | Counter | `{error}` | `log.file.path` | Record decoding errors for each followed file |
| `senhub.oracle.adr.files` | Gauge | `{file}` | `oracle.adr.source` | Current number of followed files by source |
| `senhub.oracle.audit.files` | Gauge | `{file}` | `oracle.audit.dest` | Current number of files in each audit directory |
| `senhub.oracle.audit.size` | Gauge | `By` | `oracle.audit.dest` | Current total size of files in each audit directory |
| `senhub.oracle.audit.oldest.age` | Gauge | `s` | `oracle.audit.dest` | Age of the oldest file in each audit directory |

For `senhub.oracle.adr.errors`, at most 200 distinct `oracle.error.code` values are kept. Further codes are grouped under `other`. For listener connection counters, `oracle.listener.result` is `success` or `failure`.

## Metric reference

<!-- schema:metrics:start -->
<!-- Generated from the probe's definition. Run `make docs-metrics` after changing it. -->

| Metric | Name | PRTG channel | Unit | Description |
|---|---|---|---|---|
| `senhub.oracle.adr.records` | `senhub.oracle.adr.records` | Oracle ADR Records {oracle.adr.source} {oracle.adr.home} {oracle.adr.severity} | # | Cumulative count of OTLP log records emitted by the Oracle ADR probe |
| `senhub.oracle.adr.errors` | `senhub.oracle.adr.errors` | Oracle ADR Errors {oracle.adr.source} {oracle.adr.home} {oracle.error.code} | # | Cumulative count of ORA and TNS error codes found in followed records, with codes beyond 200 distinct values grouped under other |
| `senhub.oracle.listener.connections` | `senhub.oracle.listener.connections` | Oracle Listener Connections {oracle.adr.home} {oracle.service.name} {client.address} {oracle.client.program} {oracle.listener.result} | # | Cumulative count of listener connections by home, service, client address, client program and result |
| `senhub.oracle.adr.read` | `senhub.oracle.adr.read` | Oracle ADR Bytes Read {log.file.path} | bytes | Cumulative number of bytes read from a followed file |
| `senhub.oracle.adr.rotations` | `senhub.oracle.adr.rotations` | Oracle ADR Rotations {log.file.path} | # | Cumulative count of rotations detected for a followed file |
| `senhub.oracle.adr.truncations` | `senhub.oracle.adr.truncations` | Oracle ADR Truncations {log.file.path} | # | Cumulative count of truncations detected for a followed file |
| `senhub.oracle.adr.decode_errors` | `senhub.oracle.adr.decode_errors` | Oracle ADR Decode Errors {log.file.path} | # | Cumulative count of record decoding errors in a followed file |
| `senhub.oracle.adr.files` | `senhub.oracle.adr.files` | Oracle ADR Files {oracle.adr.source} | # | Current number of alert, ASM or listener files followed by the probe |
| `senhub.oracle.audit.files` | `senhub.oracle.audit.files` | Oracle Audit Files {oracle.audit.dest} | # | Current number of audit files found in an audit directory |
| `senhub.oracle.audit.size` | `senhub.oracle.audit.size` | Oracle Audit Size {oracle.audit.dest} | bytes | Current total size in bytes of audit files found in an audit directory |
| `senhub.oracle.audit.oldest.age` | `senhub.oracle.audit.oldest.age` | Oracle Audit Oldest File Age {oracle.audit.dest} | s | Current age in seconds of the oldest audit file found in an audit directory |

<!-- schema:metrics:end -->

## Requirements

The probe runs on Linux, AIX, Windows and macOS. Change detection uses polling with `os.Stat`, not inotify, so the same file-following model works on AIX.

The agent account must be able to read the ADR directories. These directories normally belong to `oracle`, and ASM directories belong to `grid`. Grant read access to the files and read plus traverse access to the parent directories, including `diag/*/alert`, `diag/*/trace` and the audit directory when auditing is enabled.

An inheritable ACL keeps newly created ADR files readable. For example, on AIX with NFS4 ACLs, an administrator can use `aclput` to add a read entry for the agent account and configure that entry to inherit below the ADR base. Traverse permission must also cover every parent directory. Alternatively, place the agent account in a group that has read and traverse access to the same paths.

The probe health turns red when the polling loop stops, when a followed file cannot be read, for example because permission is denied, or when no file or audit destination is found to follow.

## Outputs

- OTLP log records for alert, ASM, failed listener, TNS error and privileged audit activity
- OTLP counters and gauges for records, errors, listener connections and file-following state
- A bookmark file used to resume reading after a restart
- Probe health status

The probe emits no entity. Database topology and entity data must come from a SQL probe.
