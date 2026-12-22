!!! info
    **License: Free** — part of the universal collection tier.

!!! warning
    **AIX only, experimental.** The probe reads the AIX error log with the
    `errpt` command. On Linux, Windows and macOS it reports a clear error at
    start and stays inert, so the same configuration file can ship to a mixed
    fleet. AIX support is new: see [AIX support](../aix.md) for what has been
    verified so far.

# AIX Error Log Probe

The `errpt` probe reads the summary listing of the AIX error log and ships
each new entry as a structured OTel log record through the
[OTLP storage](../otlp.md). It also counts the entries it publishes by class
and type. It has not yet been run on a real AIX partition.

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

- `start_at: end` (the default) records the newest minute on the first start
  and sends nothing. `start_at: beginning` sends the whole log once, oldest
  first.
- `classes` are the errpt classes: `H` hardware, `S` software, `O` operator
  notices, `U` undetermined. `types` are the errpt types: `PERM` permanent,
  `PEND` impending loss of availability, `TEMP` temporary, `PERF` performance,
  `INFO` informational, `UNKN` unknown. Both are matched without regard to
  case; empty means everything.
- `exclude_identifiers` drops entries by their 8-digit errpt identifier, for
  example a known noisy message.
- Without `bookmark_path`, the position is kept in the agent's state
  directory under the probe's name.

## Output

Each entry becomes one log record:

| Field | Value |
|---|---|
| Body | The entry's description, for example `DISK OPERATION ERROR` |
| Timestamp | The entry's minute, read in the host's time zone |
| Severity | ERROR for `PERM` and `PEND`; WARN for `TEMP`, `PERF` and `UNKN`; INFO for `INFO`. The severity text is the errpt type word |
| `aix.errpt.identifier` | The entry's errpt identifier |
| `aix.errpt.type` | The entry type, for example `PERM`, `TEMP`, `INFO` or `UNKN` |
| `aix.errpt.class` | The class letter: `H`, `S`, `O` or `U` |
| `aix.errpt.resource.name` | The resource the entry is about, for example `hdisk3` |

Detail Data, probable causes, recommended actions, VPD and location are not
sent.

The records need the OTLP logs export (`signals.logs: true` on the OTLP
storage). The counters below go to every metric output.

## Operational notes

- **Reading.** Every `interval` seconds the probe reads only the summary
  listing with `errpt`, or `errpt -s <mmddHHMMyy>` when limiting the listing
  by time. It never reads the detailed listing with `errpt -a`. Each summary
  line has a fixed format: identifier, timestamp to the minute, type letter,
  class letter, resource name and description. Parsing is strict. A line that
  does not match is skipped, never interpreted, and counted in
  `senhub.errpt.parse_errors`.
- **Position.** The saved position contains the last minute processed and how
  many times each distinct line was already handled in that minute. Each poll
  lists from two minutes before the saved minute, and older lines are ignored.
  For the saved minute, only occurrences beyond the stored count for the same
  line are new. Later lines are all new. Identical entries in the same minute
  are counted, not merged.
- **Cleared logs.** If the log was cleared with `errclear`, the stored counts
  shrink to what the listing shows. Older lines are never sent again.
- **Clock.** Lines dated more than five minutes ahead of the host clock wait
  until the clock catches up. A saved position dated in the future is
  discarded.
- **Privileges.** `errpt` reads `/var/adm/ras/errlog`, readable by every user
  on a default AIX installation; no extra right is needed.
- **Volume.** The error log is small (1 MB by default) and the summary listing
  keeps each poll short, so the default 60 second interval costs little.
- **Time zone.** Entry times are read in the agent's time zone, which is the
  host's when the agent runs as a service. If the agent's `TZ` differs from
  the system's, record times are shifted.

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
| `senhub.errpt.parse_errors` | `senhub.errpt.parse_errors` | AIX Error Log Parse Errors | # | Cumulative count of errpt summary lines skipped because they did not match the expected format |

<!-- schema:metrics:end -->
