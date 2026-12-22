!!! info
    **License: Free** — part of the universal collection tier.

!!! warning
    **AIX only, experimental.** The probe reads the AIX error log with the
    `errpt` command. On Linux, Windows and macOS it reports a clear error at
    start and stays inert, so the same configuration file can ship to a mixed
    fleet. AIX support is new: see [AIX support](../aix.md) for what has been
    verified so far.

# AIX Error Log Probe

The `errpt` probe reads the AIX error log, the one `errpt` prints, and ships
each new entry as a structured OTel log record through the
[OTLP storage](../otlp.md). It also counts the entries it publishes by class
and type, so a dashboard or an alert rule can watch for hardware errors
without reading the logs.

## Quick start

```yaml
# probes.d/10-errpt.yaml — each file under probes.d/ is a YAML array of probes
- name: aix-errors
  type: errpt
  params:
    interval: 60
    classes: [H, S]
    types: [PERM, PEND, TEMP]
```

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:2701e2df1dde480cb23420857aaf848542b0d1edc418f215746408cd6f9bacd4 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `interval` | No | `60` | Polling interval in seconds |
| `bookmark_path` | No | - | Path of the file used to persist the last processed entry |
| `start_at` | No | `end` | Whether to skip existing entries or publish them on the first poll without a bookmark. One of `end`, `beginning` |
| `classes` | No | - | Entry classes to publish; empty publishes all classes. One of `H`, `S`, `O`, `U` |
| `types` | No | - | Entry types to publish; empty publishes all types. One of `PERM`, `TEMP`, `PERF`, `PEND`, `INFO`, `UNKN` |
| `exclude_identifiers` | No | - | Entry identifiers to exclude from publishing. Example: `9DBCFDEE` |

<!-- schema:params:end -->

- `start_at: end` (the default) skips the entries already in the log the
  first time the probe runs on a host: it records the newest sequence number
  and publishes what comes after it. `start_at: beginning` publishes the whole
  log once.
- `classes` are the errpt classes: `H` hardware, `S` software, `O` operator
  notices, `U` undetermined. `types` are the errpt types: `PERM` permanent,
  `PEND` impending loss of availability, `TEMP` temporary, `PERF` performance,
  `INFO` informational, `UNKN` unknown. Both are matched without regard to
  case; empty means everything.
- `exclude_identifiers` drops entries by their 8-digit errpt identifier (the
  `IDENTIFIER` column), for example a known noisy message.
- Without `bookmark_path`, the position is kept in the agent's state
  directory under the probe's name.

## How it reads the log

Every `interval` seconds the probe runs `errpt -a`, limited with `-s` to the
entries logged since the minute of the last one it read, to find the sequence
numbers logged after the last one it published. It then reads each of those
entries on its own with `errpt -a -l <sequence>` and publishes what that
command returns, read up to the entry's `Detail Data` section. The position
(sequence number and time of the newest entry) is saved after each poll, so a
restart neither repeats nor loses entries. Entries removed by the filters
still move the position forward.

The second read is a safeguard: the `Detail Data` of an entry is free text chosen by whatever logged it, such as an application or `errlogger`, and could imitate a whole entry in the listing. Candidates are checked in increasing sequence order, and only an entry returned by `errpt -a -l` under its own sequence number is published, so an imitation is neither published nor able to move the position. A candidate is rejected when the command succeeds without that entry. If the command exits nonzero, the candidate is retried at the next polls, and after three consecutive failures it is rejected with a warning. These failure counts are saved with the position. Only a command that cannot start or times out stops the poll. While a failed candidate is being retried, entries confirmed below it are published, the position does not move to or past it, and entries above it wait. A transient error therefore never skips an entry, and a failing imitation stops holding the scan after three polls. A scan that reaches its limit of a few hundred checks per poll logs a warning, and the next poll resumes where it stopped. Since errpt numbers entries consecutively, real entries are always confirmed before any imitation with a higher number. With a sequence number saved, only sequence numbers decide what is new. A first start that confirms nothing saves a time only position, and a first start whose command cannot start or times out retries without a position. For that position and for a recreated log, an entry is new when dated after the saved time minus five minutes of clock tolerance. A recreated log is detected when the saved entry is confirmed absent or fails three times, then lower entries are checked with the same per poll limit and warning. The probe never saves a time more than five minutes ahead of the host clock, discards a saved position dated in the future, and logs a warning when the sequence number jumps by more than 100,000.

If the error log was cleared and recreated (`errclear`, a new `errlog` file),
its sequence numbers start again below the saved one: the probe logs a warning
and publishes the entries logged after the saved time.

## Output

Each entry becomes one log record:

| Field | Value |
|---|---|
| Body | The entry's description, for example `DISK OPERATION ERROR` |
| Timestamp | The entry's `Date/Time`, read in the host's time zone |
| Severity | ERROR for `PERM` and `PEND`; WARN for `TEMP`, `PERF` and `UNKN`; INFO for `INFO`. The severity text is the errpt type |
| `aix.errpt.label`, `aix.errpt.identifier`, `aix.errpt.sequence` | The entry's label, identifier and sequence number |
| `aix.errpt.class`, `aix.errpt.type` | Class letter and type, as errpt prints them |
| `aix.errpt.resource.name`, `aix.errpt.resource.class`, `aix.errpt.resource.type`, `aix.errpt.location` | The resource the entry is about, for example `hdisk3`, `disk`, `mpioosdisk` |
| `aix.errpt.wpar` | The workload partition, `Global` outside a WPAR |
| `aix.errpt.probable_causes`, `aix.errpt.user_causes`, `aix.errpt.install_causes`, `aix.errpt.failure_causes`, `aix.errpt.recommended_actions` | The corresponding sections, lines joined by `; ` |

The `Detail Data` and `VPD` sections are not sent.

The records need the OTLP logs export (`signals.logs: true` on the OTLP
storage). The counters below go to every metric output.

## Operational notes

- **Privileges.** `errpt` reads `/var/adm/ras/errlog`, readable by every user
  on a default AIX installation; no extra right is needed.
- **Volume.** The error log is small (1 MB by default) and the `-s` filter
  keeps each poll short, so a 60-second interval costs little.
- **Time zone.** Entry times are read in the agent's time zone, which is the
  host's when the agent runs as a service. If the agent's `TZ` differs from the
  system's, record times are shifted; the position itself relies on sequence
  numbers and is not affected.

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
| `senhub.errpt.records_emitted` | `senhub.errpt.records_emitted` | AIX Error Log Records Emitted | # | Cumulative count of error log entries published as logs |
| `senhub.errpt.entries` | `senhub.errpt.entries` | AIX Error Log Entries {errpt_class} {errpt_type} | # | Entries published since the probe started by class and type |
| `senhub.errpt.last_sequence` | `senhub.errpt.last_sequence` | AIX Error Log Last Sequence | # | Sequence number of the newest entry read |

<!-- schema:metrics:end -->
