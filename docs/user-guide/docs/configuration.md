# Configuration

SenHub Agent uses YAML configuration to define monitoring probes, data storage, and agent settings. Changes are detected automatically and applied without restarting the service.

Two layouts are supported and the agent auto-detects which one you use:

- **Multi-file**: `agent.yaml` for global settings plus `probes.d/` and `strategies.d/` directories for fragments. This is the layout `install`, `config init` and the Windows MSI generate. See [Multi-File Configuration Layout](#multi-file-configuration-layout) below.
- **Single file** (legacy): one `agent.yaml` or `agent-config.yaml` carrying top-level `probes:` and `storage:` blocks. The agent splits such a file into the multi-file layout at its next start (see [Backward compatibility](#backward-compatibility)); `senhub-agent config migrate` does the same on demand. The single-file examples on this page show the same settings in one block for readability; in the multi-file layout, probes go under `probes.d/` and outputs under `strategies.d/`.

## Configuration File Location

The default configuration file is `agent.yaml` at the OS canonical path:

| OS | Default path |
|---|---|
| **Windows** | `%ProgramData%\SenHub\agent.yaml` |
| **Linux** | `/etc/senhub-agent/agent.yaml` |
| **macOS** | `/usr/local/etc/senhub-agent/agent.yaml` |

A legacy single-file `agent-config.yaml` is split into the multi-file layout at the next start. You can override the path at install time; an absolute path is used as given, and a relative path resolves next to the binary:

```bash
sudo ./senhub-agent install --config-path /etc/senhub-agent/agent.yaml
```

## Configuration Structure Overview

The configuration has four main sections, shown here in the legacy single-file form:

```yaml
config_version: 3

agent:
  key: "550e8400-e29b-41d4-a716-446655440000"

storage:
  - name: http
    params:
      port: 8080
      endpoints: ["prtg", "web", "nagios", "prometheus"]

cache:
  retention_minutes: 5

probes:
  - name: "Server CPU"
    type: cpu
    params:
      interval: 60
```

## Config versions

`config_version` is the top-level schema version of the configuration. The
agent migrates an older configuration forward automatically when it loads it,
and stamps the new version on disk.

| Version | Introduced | Meaning |
|---|---|---|
| `1` | 0.1.x | Legacy. |
| `2` | 0.2.x | Legacy: multi-file layout and `${env:}` / `${file:}` substitution. |
| `3` | 0.5.0 | Current. Secret references: inline plaintext secrets are sealed into the [secret store](secret-store.md) and rewritten as `${secret:...}`. A new configuration is written at version 3. |

Versions 1 and 2 are legacy numbers an older configuration may still carry; the agent loads them and migrates them forward. On first boot under version 3, the agent seals any inline plaintext secret
into the store, replaces it with a `${secret:...}` reference, and stamps the
file `config_version: 3`. The bump to 3 happens **only when a secret is
actually sealed** — a secret-free version 2 configuration stays at version 2
and is left untouched.

!!! warning "Do not downgrade under a sealed config"
    An older agent only supports up to the `config_version` it shipped with
    (0.4.x and earlier: version 2). Loading a configuration whose version is
    newer than the agent supports is **refused** with
    `configuration version N is too new for this agent`, rather than passing
    an unresolved `${secret:}` literal to a probe. Upgrade every agent before
    distributing a version 3 (sealed) configuration.

## Agent Section

The `agent` section defines the agent identity.

| Parameter | Required | Description |
|-----------|----------|-------------|
| `key` | Yes | Agent key (UUID format), generated on the machine by `install`, `config init` or the MSI. It identifies the agent and is the key PRTG, Nagios and a Prometheus scrape read with. It must not be empty, and it is never copied to another machine (see [License](#license)). It does not open the web console, which answers only the administration key (`admin_key` of the `http` output) |
| `license` | No | License token for premium probes (see License section) |
| `global_tags` | No | Key-value tags applied to every datapoint of every probe. A probe's own `custom_tags` win on a key present in both. Keep the set small — every key multiplies the series a backend stores |

## Entities Section

The `entities` section turns on **entity detection**: the agent
describes what this host is, what runs on it and what it talks to, and
publishes that as a stream any output may consume.

```yaml
entities:
  enabled: true
  interval: 5m
  depends_on:
    enabled: false
    debounce: 3
    exclude_cidrs: ["10.50.0.0/16"]
  inbound_callers:
    enabled: false
    public_addresses: clear
```

| Parameter | Default | Description |
|---|---|---|
| `enabled` | see below | Runs the detector. Off means nothing is produced and nothing is polled |
| `interval` | `5m` | Heartbeat: everything is re-described each interval, and the interval travels with each event as the consumer's staleness hint |
| `depends_on.enabled` | `false` | Also map this host's outbound dependencies. Off by default because which peers a host talks to can be sensitive |
| `depends_on.debounce` | `3` | How many scrapes must have seen a peer before it counts as a dependency rather than a passing connection. The scrapes need not be consecutive: a peer keeps its progress across up to 15 scrapes without being seen (or `debounce`, if larger). The delay before one appears is at least `debounce × interval` |
| `depends_on.exclude_cidrs` | none | Peer ranges to leave out entirely |
| `inbound_callers.enabled` | `false` | Report who connects to this host's listeners, as OTLP **log records** and one metric, not as entities: the callers are workstations, clients and external addresses, which belong in the log store and not in the topology. Needs `enabled: true` above (the detector cycle is the clock of the socket read), an `otlp` output whose logs signal is on. It reads addresses, not processes, so it needs no privilege beyond reading the socket table. Off by default because which clients reach a host can be sensitive. Details below |
| `inbound_callers.public_addresses` | `clear` | What leaves the host about a caller whose address is public: `clear` reports it, `truncated` reports only its /24 (IPv4) or /48 (IPv6) in `senhub.listener.caller.address.prefix` and no `client.address`, `count` only counts it and writes no record. Any other value is read as `count`. Private, CGNAT and unique-local addresses are always reported in clear |
| `ebpf.enabled` | `true` | Lets the dependency scan consult the optional `senhub-ebpf` helper, when its socket `/run/senhub-ebpf/ebpf.sock` exists, for the process owning a socket the agent cannot read, and for per-socket retransmission counts. It does nothing without the helper. See [eBPF connection owners](ebpf.md) |
| `neighbors.enabled` | `false` | Also report the hosts and devices this host sees in its ARP/NDP table, as `network.neighbor` entities (identity: this host and the neighbour MAC address, `AA-BB-CC-DD-EE-FF`), each linked to the local interface it was seen on. Neighbours seen only on link-local addresses or on the default Docker/Podman bridge ranges are left out. Off by default: the receiving Toise must know the `network.neighbor` type, or it rejects these entities |
| `neighbors.resolves_to` | `false` | Also link a neighbour to the interface that owns its MAC (`resolves_to`, with a `toise.relationship.basis` of `arp`, `ndp` or `fdb` and a `toise.relationship.confidence`), only when this agent observed both ends: the host's gateway neighbour to the router interface its own `snmp_poll` read, and the host's own MAC learned on a switch port to the host's interface. Another host's MAC is never resolved. This is what lets a path descend from a host to its switch port. Off by default: the receiving Toise must accept the relation's attributes |
| `aggregation.enabled` | `false` | Link each member port of an Ethernet aggregate (LAG / LACP port-channel, Linux bond or team) to its aggregate interface (`aggregated_into`), on the host and on SNMP devices. The aggregate carries `senhub.interface.aggregation.mode` (`lacp`, `active-backup`, `static`); a member carries `senhub.interface.aggregation.state` (`active`, `standby`) only where the aggregate has a backup notion (LACP, active-backup). Addresses and routes sit on the aggregate while LLDP and switch tables see the members: without this link a path stops at every aggregate. Off by default: the receiving Toise must register the relation |
| `software.enabled` | `false` | Report the software installed on this host as `host.software` entities, linked to the host by `installed_on`: the dpkg and rpm packages on Linux, the entries of the Windows Uninstall registry keys (64- and 32-bit views; system components and updates left out). Only changes are sent; an unchanged package is announced again every 6 hours and lives 24 hours. A database that cannot be read whole retracts nothing: the last read stays in force, with its own date. Off by default: the receiving Toise must register the type |
| `software.interval` | `1h` | How often the package databases are read |

The host's routing table is always part of entity detection: every route of
the main table, IPv4 and IPv6 (on Linux through netlink, so each next hop of a
multipath route is its own route; on Windows from the forwarding table), with
`route.type`, `route.protocol`, `network.route.protocol.code`, the egress
`network.interface.name` and the metric, as described for devices in
[SNMP Poll → Routes](probes/snmp-poll.md#routes). At most 500 routes are
published per host; the host entity carries `senhub.routes.limit` and
`senhub.routes.omitted`. The host entity also carries `senhub.host.ip_forwarding.ipv4` and
`senhub.host.ip_forwarding.ipv6`, true when the host routes packets of that
family between its interfaces (kernel switches on Linux, IP helper API on
Windows), each absent when it could not be read: a path crosses a host only
when it routes the path's address family, so a multi-homed server is not drawn
as a gateway.

**Inbound callers.** With `inbound_callers.enabled`, each established connection to a listening port of the host is attributed to the listener (`service.endpoint`, the same value as the `service.listener` entity) and to the caller's address, never to its port. Three log events are sent: `senhub.listener.caller.seen` when a caller has been observed on `depends_on.debounce` reads (timestamped at its first read), `senhub.listener.caller.gone` when it has been missing for the same tolerance as a dependency (timestamped at its last read, with `senhub.listener.caller.presence.duration` in seconds), and `senhub.listener.caller.activity`, one per caller every 15 minutes, with `senhub.listener.caller.connection.observed` (distinct connections seen in the window), `senhub.listener.caller.connection.max` (most open at one read) and `senhub.listener.caller.window.duration`. Every record also carries `server.port`, `network.type` and `senhub.listener.caller.connection.count`, the connections open at the read that triggered it (0 on `gone`); the resource carries `host.id`. At most 32 callers per listener are reported: the set is frozen once full, and a place freed by a caller that went away goes to the candidate that appeared first, then by address.

The metric `senhub.listener.caller.count` (unit `{address}`) is the number of distinct caller addresses of a listener at the last read, per `senhub.listener.caller.class`: `emitted` (reported, or about to be once the debounce is met; public addresses in `clear` and `truncated` modes included), `over_cap` (beyond the 32), `public` (public addresses in `count` mode only) and `local` (loopback, link-local, wildcard, an address of the host itself, the default Docker and Podman bridges, and any caller that reaches the host through a container bridge, veth or CNI interface or sits in the network of one: never reported). The four classes add up to the distinct addresses. The 32 and the 15 minutes are fixed. Nothing is sent to the topology backend.

A loopback peer on an OS dynamic port (the client side of a one-shot local exchange) is never mapped as a dependency, whatever these settings say (since 0.6.2).

**Why this is not under an output.** What a host *is* does not depend on
where the description is shipped. The detector feeds a channel that
several outputs can read at once, so the decision to describe the host
is made once, here, rather than inherited from one output's settings.

**The default of `enabled`.** Absent this section, the agent falls back
to whatever an OTLP output declares under `signals.entities`, which is
where this setting used to live — so an existing install keeps behaving
exactly as it did. An agent with neither produces nothing.

**Precedence of the `depends_on` settings.** `enabled`, `debounce`, `exclude_cidrs` and the interval are read from this block whenever it exists, and only from it. The OTLP keys `signals.entities.depends_on_enabled`, `depends_on_debounce`, `depends_on_exclude_cidrs` and `interval` are a fallback, read only when there is no `entities:` block at all. A block that is present masks them, even with `enabled: false`: the OTLP keys are then ignored. The interval is `5m` unless the block names one.

**It has a cost**, which is why it is not on for everyone: every source
is polled each interval, and the dependency scanner reads the host's
sockets. An agent that does not want it pays none of it.

## Probes Section

Each probe entry defines a monitoring target. The agent collects metrics at regular intervals from the configured probes.

### Probe Parameters

| Parameter | Required | Description |
|-----------|----------|-------------|
| `name` | Yes | Unique display name for this probe instance |
| `type` | Yes | Probe type (see Available Probe Types below) |
| `params` | Yes | Probe-specific parameters |
| `custom_tags` | No | Additional key-value tags attached to all metrics from this probe |
| `governance` | No | Who owns what this probe observes, how critical it is, where it is, and which application chain it belongs to. Stamped on this probe's entities, metrics and logs. See [Governance per probe](#governance-per-probe). |
| `collect_timeout` | No | Deadline of one collection, as a duration (`90s`) or a number of seconds. Replaces the default, shorter or longer. The default is the probe's `interval` or five minutes, whichever is longer, so a collection longer than its interval is not cut. A probe slower than its interval delivers its data at its own pace: the agent never runs two collections of one probe at once, and each late collection is counted in `senhub.agent.collect.overruns`. That counter is the signal to raise the `interval` or lower the work of the probe. `0` means unset; the empty string `""`, a negative value or an unreadable value is refused by `agent config check` and the probe does not start. For `exec`, the probe's own `timeout` (10 seconds by default) still applies and the shorter of the two wins. A collection cut at its deadline is logged with the deadline and the setting that sets it. |
| `enabled` | No | Set to `false` to stop the probe without deleting its configuration. Absent means enabled, so existing files are unaffected. A disabled probe collects nothing and reports no topology. |

### Turning a probe off

Set `enabled: false` rather than deleting the entry:

```yaml
probes:
  - name: mysql-prod
    type: mysql
    enabled: false
    params:
      host: 127.0.0.1
      username: monitor
```

Deleting the entry works too, but it takes the credentials, intervals and tags
with it — which have to be retyped to turn the probe back on. `agent config
check` lists disabled probes explicitly, so "why is this collecting nothing"
has an answer that does not require reading the file.

### Available Probe Types

The complete list of probe types lives in the [probe catalog](probes/index.md). Each catalog page documents the probe's `type` value, its parameters and metrics, and carries a Core/Enterprise tier badge.

### Common Probe Parameters

All probes support the following parameters in the `params` section:

| Parameter | Default | Description |
|-----------|---------|-------------|
| `interval` | `60` | Collection interval in seconds |
| `timeout` | `30` | Request timeout in seconds |

When a probe starts, or restarts because its configuration changed (an `interval` set by a fleet server included), it collects at once, then keeps a fixed phase of its own: up to 30 seconds, derived from the probe's name and the same on every start, so the probes of one agent do not all collect at the same second. The second collection therefore comes one interval plus that phase after the first, and the following ones exactly one interval apart.

### Custom Tags

You can attach custom tags to all metrics from a specific probe. Tags are included in the metric output for filtering and grouping in your monitoring system:

```yaml
probes:
  - name: "Production CPU"
    type: cpu
    params:
      interval: 60
    custom_tags:
      environment: "production"
      location: "datacenter-paris"
      team: "infrastructure"
```

Tags appear in PRTG, Nagios, and other monitoring tool outputs, allowing you to filter and organize your metrics.

### Governance per probe

The agent-level `governance` block (see [OpenTelemetry output](otlp.md))
describes the host the agent runs on. It says nothing about what a probe
observes: the database on that host may belong to one application and the
one next to it to another, and a probe that reads a remote system observes
something with an owner of its own. A `governance` block on the probe entry
states that, with the same vocabulary:

```yaml
probes:
  - name: erp-db
    type: mysql
    params:
      host: 127.0.0.1
      username: monitor
      password: "${secret:erp-db.password}"
    governance:
      criticality: high
      owner:
        team: dba
        contact: dba@example.com
      lifecycle: active
      labels:
        application: erp

  - name: crm-db
    type: mysql
    params:
      host: 127.0.0.1
      port: 3307
      username: monitor
      password: "${secret:crm-db.password}"
    governance:
      criticality: medium
      labels:
        application: crm
```

The block is stamped on the entities the probe reports, and on every metric
and log record it produces, as the same attributes a topology consumer
already reads: `entity.owner.team`, `entity.owner.contact`,
`service.criticality`, `entity.location.*`, `entity.lifecycle.status` and
`entity.label.<key>`. The host entity is never touched by a probe's
governance. From the agent-level block, only the location (`site`,
`datacenter`, `rack`, `room`) descends, and only to the entities the agent
places on its own host: a database reached on the loopback address is where
the host is, a database reached across the network is not. Owner,
criticality, lifecycle and labels never descend; a database on a machine is
often another team's, and a host runs more than one application.

An application is not an entity. It is the label `application`, put on
every instance that takes part in an application chain: with it, every
entity, metric and log of that chain can be found by one filter, across
hosts and probe types. Two instances on the same host can belong to two
different chains.

Precedence, key by key, is the most specific statement: a governance rule
matched by `snmp_poll` discovery, then the probe's `governance` block, then
the host's location for what runs on it. On a key present in both, a probe's
`custom_tags` win over its `governance`.

`criticality` takes `critical` / `high` / `medium` / `low`; `lifecycle`
takes `active` / `maintenance` / `decommissioning` / `retired`. An unknown
key or a value outside those sets is an error in `agent config check` and
is refused by the web console.

## Storage Section

The `storage` section defines how the agent exposes collected metrics. The main storage type is `http`, which provides the REST API and the [web console](web-interface.md).

```yaml
storage:
  - name: http
    params:
      port: 8080
      bind_address: "0.0.0.0"
      endpoints: ["prtg", "web", "nagios", "prometheus"]
```

### HTTP Storage Parameters

| Parameter | Default | Description |
|-----------|---------|-------------|
| `port` | `8080` | TCP port for the HTTP API |
| `bind_address` | `127.0.0.1` | Network interface to bind to. Loopback by default — remote pollers (PRTG, Prometheus) require an explicit `"0.0.0.0"` or interface IP |
| `endpoints` | none | Enabled endpoint types. There is no default: an endpoint answers only when it is listed. The installer writes `["prtg", "web", "nagios", "prometheus"]` |
| `max_cache_size` | `50000` | Maximum number of distinct series the shared metric cache holds. Past it new series are refused and counted, rather than growing memory without bound — the cache is also fed by `otlp_receiver` and `prometheus_scrape`, whose series sets come from senders you do not control. `0` means unbounded |
| `prtg.check_result_channel` | `false` | Adds the Check Result channel (`senhub.probe.check.result`) and the unresolved-target channel (`senhub.probe.check.target.unresolved`) to PRTG sensors. Service channels (`host.service.running`) never use a lookup, with or without it. Leave it off unless the SenHub lookup files are installed on the PRTG core: a channel naming a lookup the core does not have turns the whole sensor Warning (PE272). See [Installing PRTG value lookups](web-interface.md#installing-prtg-value-lookups) |
| `prtg.target_down_warning` | `true` | Turns the sensor of a probe whose last check failed (an `http_check` on a closed port, a database refusing the login) Warning, with the cause as the sensor text, for example `Target down: timeout`. It needs no lookup file. Set it to `false` to keep such sensors green, as before 0.7.2 |

### Available Endpoint Types

| Endpoint | Description |
|----------|-------------|
| `prtg` | PRTG-formatted JSON API for PRTG Network Monitor integration |
| `web` | Built-in web console (Overview, Probes, Outputs, Settings) |
| `nagios` | Nagios-compatible check output |
| `prometheus` | Prometheus text exposition on `/metrics` (see [Prometheus](prometheus/index.md)) |

### HTTPS Configuration

To enable HTTPS, add a `tls` section to the HTTP storage parameters:

```yaml
storage:
  - name: http
    params:
      port: 8443
      endpoints: ["prtg", "web", "nagios", "prometheus"]
      tls:
        enabled: true
        min_tls_version: "1.2"
        cert_file: "/etc/senhub-agent/certs/agent-cert.pem"
        key_file: "/etc/senhub-agent/certs/agent-key.pem"
```

If you installed with `--enable-https`, the agent generated self-signed certificates automatically in the `certs/` directory next to `agent.yaml` (`/etc/senhub-agent/certs/` on Linux, `%ProgramData%\SenHub\certs\` on Windows). You can replace them with your own certificates.

| TLS Parameter | Default | Description |
|---------------|---------|-------------|
| `enabled` | `false` | Enable HTTPS |
| `min_tls_version` | `1.2` | Minimum TLS version (1.2 or 1.3) |
| `cert_file` | - | Path to TLS certificate file (.pem or .crt) |
| `key_file` | - | Path to TLS private key file (.pem or .key) |

### Push storages

Two storages push rather than being polled, and both take their own
parameters. Neither is required: an agent polled over HTTP needs no
storage but `http`.

```yaml
storage:
  - name: prtg
    params:
      server_url: "https://prtg.example.com"
      interval: 60s
      data_retention_period: 2m

  - name: event
    params:
      server_url: "https://eu-west-1.intake.senhub.io"
      queue_size: 1000
      sync_interval: 30s
      backlog_max_age: 24h
```

| Parameter | Storage | Default | Description |
|-----------|---------|---------|-------------|
| `server_url` | both | — | Required. The destination the agent pushes to |
| `interval` | `prtg` | `60s` | How often the cached values are pushed |
| `data_retention_period` | `prtg` | `2m` | How long a pushed value stays valid. A value older than this is dropped rather than sent, so a stalled probe reports no data instead of a stale reading |
| `queue_size` | `event` | `1000` | Events held in memory awaiting a push. Past it the oldest are dropped and counted |
| `sync_interval` | `event` | `30s` | How often the queue is flushed. A large batch is flushed earlier on its own |
| `backlog_path` | `event` | `event-queue` under the agent state directory | Directory where events the intake has not acknowledged are kept |
| `backlog_max_bytes` | `event` | `134217728` (128 MiB) | Disk cap of the undelivered events. Past it the oldest are dropped and counted |
| `backlog_max_age` | `event` | `24h` | Undelivered events older than this are dropped and counted |

### Events during an intake outage

When the intake does not answer (network failure, timeout, 5xx, 408, 429, 401, 403), the `event` storage writes the events it could not deliver to disk, one file per batch, in `event-queue` under the agent state directory (`backlog_path` moves it). A restart during the outage loses nothing: the agent replays the files, oldest first, as soon as the intake answers, and deletes a file only after the intake has acknowledged it. Each event carries its `senhub_event_id` from the first attempt, so the intake can recognise a copy sent twice.

The backlog is bounded. With the defaults it holds about 190,000 events (128 MiB at roughly 0.7 KB per event): four hours of a host emitting 13 events per second, and a day of a quieter one. Past the size cap or `backlog_max_age`, the oldest events are dropped, counted in `senhub.agent.push.buffer.dropped` (`strategy="event"`), and summarised in at most one warning a minute, with the number of events dropped. A batch the intake refuses for good (for example a 422) is dropped and counted, not kept. When the agent stops, the final flush stops at the shutdown deadline and whatever it did not send stays on disk for the next start.

If the directory cannot be written, the agent logs one warning at start and keeps undelivered events in memory only (bounded, lost on restart), as before.

## Cache Section

The `cache` section controls how long collected metrics are kept in memory before being discarded.

```yaml
cache:
  retention_minutes: 5
```

| Parameter | Default | Description |
|-----------|---------|-------------|
| `retention_minutes` | `5` | Number of minutes a value stays served by the pull outputs (PRTG, Nagios, Prometheus, Web UI) after its probe last produced it. A probe that runs less often keeps its last value until its next run is due, whatever this setting. |

Monitoring systems (PRTG, Nagios, etc.) read metrics from the cache. Set the retention period longer than the longest polling interval of your monitoring system.

## Logs Section

The `logs` section controls the log rail. Its `redact` block masks secrets in every log record before any output receives it, whichever probe produced the record (`filetail`, journald, syslog, Windows Event Log, OTLP receiver, and so on).

```yaml
logs:
  redact:
    preset: true            # default; false turns the built-in rules off
    rules:                  # optional, applied after the preset
      - name: card          # required, lowercase letters, digits and underscore
        pattern: '(\b\d{4})\d{8}(\d{4}\b)'   # RE2 regular expression
        replacement: '$1********$2'           # $1, $2... refer to capture groups
```

| Parameter | Default | Description |
|-----------|---------|-------------|
| `redact.preset` | `true` | Applies the built-in rules described below. |
| `redact.rules` | none | Your own rules, applied in order after the preset. Each needs a `name` (used as the `rule` label of the counter), a `pattern` (RE2 syntax) and a `replacement` (`$1`, `${name}` expansions). |

The preset has these rules:

- `credential_param` replaces the value of `password`, `passwd`, `pwd`, `passhash`, `apikey`, `api_key`, `token`, `access_token`, `refresh_token`, `id_token`, `client_secret` and `secret` (case-insensitive, whole key) with `***`. It reads query strings (`?passhash=123&x=1` becomes `?passhash=***&x=1`), form bodies, `key=value` logs, `key: value` lines and JSON (`"secret":"abc"` becomes `"secret":"***"`). The key, the separator and the quotes stay; the value ends at `&`, a space, a quote, `,` or `;`. `tokens=5` and `mytoken=1` are left alone.
- `authorization_header` keeps the scheme of an `Authorization:` header (`Bearer`, `Basic`, `Digest`, `Negotiate`, `NTLM`) and masks the credential: `Authorization: Basic ***`. For `Digest`, the rest of the line is masked.
- `url_userinfo` masks the password of a URL: `https://admin:hunter2@db.example.com/x` becomes `https://admin:***@db.example.com/x`. A URL with a user and no password is left alone.
- `url_query_secret` masks the value of a query parameter named `key`, `access_key`, `auth_key`, `sig`, `signature`, `x-api-key` or `apikey`: `/map?key=AbC&lang=fr` becomes `/map?key=***&lang=fr`. The name must follow `?` or `&`, so `cache key=abc` and `monkey=1` are left alone.
- `bearer_token` masks a credential of 16 characters or more written after `Bearer` outside an `Authorization` header: `Bearer ***`. The word in prose is left alone.
- `prtg_license_key` masks a PRTG licence key, ten groups of six capital letters or digits joined by dashes, which PRTG writes in clear in `Core.log` and `CoreActivationLog.log` on every core start: `licensed for "<name>" (***)`.
- `prtg_system_id` masks the PRTG system id written on the next line, the whole identifier after `SYSTEMID-` (groups of capitals and digits joined by dashes): `SystemID: SYSTEMID-***`.
- `private_key` masks the body of a PEM private key block and keeps its armour lines: `-----BEGIN RSA PRIVATE KEY-----***-----END RSA PRIVATE KEY-----`. A block cut short is masked to the end of the record. A key whose lines arrive as separate records of the same source (a file read without folding multi-line entries) is masked too: after a record that opens a block without closing it, every record of that source that follows is replaced by `***`, whatever it holds (a log line written in the middle of the key included), up to the record holding the `-----END ... PRIVATE KEY-----` line, whose text before the marker is masked and whose text after it goes through the other rules. Records of other sources are not affected. A block that never closes is abandoned after 200 records or 64 KiB of masked text: the agent logs the warning `Private key block without END line: masking stopped at its bound` with the probe and the source, and the records that follow are no longer masked as key lines. When `filetail` starts reading a file in the middle of a key (an agent restart between its BEGIN and END lines), it looks at the 64 KiB before its start offset and, if they end inside a key, masks the lines that follow up to the END line (agent log: `Resuming inside a private key block`). A source is a probe and, when the record carries them, its file path, stream, unit or container. Public keys and certificates are left alone.
- `jwt` masks a JSON Web Token: three base64url segments whose first two start with `eyJ`.
- `aws_access_key_id` masks an AWS access key id, `AKIA` or `ASIA` followed by sixteen capitals or digits.
- `aws_secret_access_key` masks the forty-character value written after `aws_secret_access_key` (`=` or `:`, quoted or not), which `credential_param` does not catch.

To leave one probe unmasked (for instance a probe reading a file where `token=` is not a secret), set `log_redact: false` on the probe entry, beside `enabled` and `log_strategies`. Masking stays on for every other probe, and nothing is counted for the probe that opted out; the `logs.redact` rules still apply to the others. In the environment, `SENHUB_PROBE_<NAME>_LOG_REDACT=false`.

The preset rule names are reserved: a custom rule cannot use them.

The text of the record body and every string attribute (and every string inside structured fields) is masked; attribute names are not. With the preset on, an attribute whose name ends in one of those keys (`password`, `db.password`, `http.request.header.authorization`) has its whole value masked, an `Authorization` value keeping its scheme (`Bearer ***`). Logs received by the OTLP receiver are masked as well, on the copy sent to the OTLP output unchanged and on the flat copy. Masking happens once, before the record is handed to the outputs, so PRTG, OTLP and the other outputs all receive the masked text.

Each masked occurrence is counted in `senhub.agent.logs.redacted` (Prometheus: `senhub_agent_logs_redacted_total`), with the labels `probe` and `rule` (one of the preset rules above, or the name of your rule). The counter is cumulative since the agent started and goes back to zero when it restarts; a series appears once its rule has masked something. The agent's own log lines are masked the same way before they reach the console, the log file and the OTLP export, and counted under `probe="agent"` with the rules `url_userinfo`, `url_query`, `url_fragment`, `dsn_password`, `authorization_header`, `bearer_token`, `credential_param`, `jwt` and `aws_access_key_id`. The agent never logs the masked value or the original line.

A rule whose name or pattern is invalid is reported by `config check` as an error naming the rule. At run time the agent skips that rule, logs one error, and keeps applying the others. Changes to the `logs` block are applied when the configuration is reloaded; no restart is needed.

## Configuration Examples

### Minimal Configuration

The simplest configuration with system monitoring probes:

```yaml
config_version: 3

agent:
  key: "550e8400-e29b-41d4-a716-446655440000"

probes:
  - name: "CPU"
    type: cpu
    params:
      interval: 60

  - name: "Memory"
    type: memory
    params:
      interval: 60
```

### System Monitoring Configuration

A complete system monitoring setup with all Core probes:

```yaml
config_version: 3

agent:
  key: "550e8400-e29b-41d4-a716-446655440000"

storage:
  - name: http
    params:
      port: 8080
      endpoints: ["prtg", "web", "nagios", "prometheus"]

cache:
  retention_minutes: 5

probes:
  - name: "CPU"
    type: cpu
    params:
      interval: 60

  - name: "Memory"
    type: memory
    params:
      interval: 60

  - name: "Disk"
    type: logicaldisk
    params:
      interval: 60

  - name: "Network"
    type: network
    params:
      interval: 60
```

### Production Configuration with Premium Probes

A production setup monitoring Citrix and NetScaler infrastructure:

```yaml
config_version: 3

agent:
  key: "550e8400-e29b-41d4-a716-446655440000"
  # Paid tier? Place your license file as license.jwt next to this config
  # (see the License section) — no need to put the token inline.

storage:
  - name: http
    params:
      port: 8443
      endpoints: ["prtg", "web", "nagios", "prometheus"]
      tls:
        enabled: true
        min_tls_version: "1.2"

cache:
  retention_minutes: 5

probes:
  - name: "CPU"
    type: cpu
    params:
      interval: 60

  - name: "Memory"
    type: memory
    params:
      interval: 60

  - name: "Disk"
    type: logicaldisk
    params:
      interval: 60

  - name: "Network"
    type: network
    params:
      interval: 60

  - name: "Citrix Production"
    type: citrix
    params:
      director:
        url: "https://director.company.com"
        auth:
          username: "DOMAIN\\svc-monitoring"
          password: "${secret:citrix-production.password}"
        verify_ssl: true
      interval: 120
      timeout: 30
    custom_tags:
      environment: "production"
      site: "paris"

  - name: "NetScaler LB"
    type: netscaler
    params:
      base_url: "https://netscaler.company.com"
      username: "monitoring-user"
      password: "${secret:netscaler-lb.password}"
      interval: 60
    custom_tags:
      environment: "production"

  - name: "Hardware iDRAC"
    type: redfish
    params:
      endpoint: "https://idrac-server01.company.com"
      username: "monitoring"
      password: "${secret:hardware-idrac.password}"
      interval: 300
      verify_ssl: false
```

### Web Application Monitoring Configuration

Monitoring web application availability and load times:

```yaml
config_version: 3

agent:
  key: "550e8400-e29b-41d4-a716-446655440000"
  # Paid tier? Place your license file as license.jwt next to this config
  # (see the License section) — no need to put the token inline.

probes:
  - name: "Website Availability"
    type: ping_webapp
    params:
      url: "https://www.company.com"
      interval: 30

  - name: "Website Load Time"
    type: load_webapp
    params:
      url: "https://www.company.com"
      interval: 60
      timeout: "30s"

  # One instance per host. The gateway is read from the routing table,
  # so the probe takes no parameter beyond the common interval.
  - name: "Gateway"
    type: ping_gateway
    params:
      interval: 30
```

## Applying Configuration Changes

The agent watches the configuration file for changes. When you modify `agent.yaml` (or `agent-config.yaml`), the changes are detected and applied automatically within a few seconds. **No service restart is required.**

This applies to:

- Adding, removing, or modifying probes
- Changing probe parameters (intervals, credentials, URLs)
- Modifying storage configuration (port, endpoints, TLS)
- Adding or removing custom tags

**The agent key is the exception.** The agent applies every other configuration file change within seconds. Until the service restarts, it keeps its startup key for PRTG, Nagios and Prometheus access, licence checks, fleet server identity and telemetry, while other simultaneous changes are applied and one warning is logged. Restoring the old key before the restart leaves nothing to do.

## License

### Core offer

Without a license the agent runs every Core probe: the whole universal collection — OS/host, logs, network checks, and the application, database and broker probes (MySQL, PostgreSQL, Redis, Kafka, Docker, and more). Each page of the [probe catalog](probes/index.md) shows a Core/Enterprise tier badge. Only the Enterprise probes (deep vendor integrations) need a license.

### Obtaining a License

Contact SenHub support (support@senhub.io) to request a license token. Specify the probe types you need:

- **Enterprise license, tier `pro`**: adds the deep vendor, HA, cloud and active-check integrations — `citrix`, `netscaler`, `veeam`, `redfish`, `ibmi`, `powerstore`, `mssql_ha`, `oracle_enterprise`, `oracle_adr`, `hyperv_ha`, `vsphere_ha`, `ad_hybrid`, `exchange_online`, `azure_container_apps`, `azure_container_app_jobs`, `azure_monitor`, `azure_log_query`, `entra_id`, `ping_gateway`, `ping_webapp`, `load_webapp`
- **Enterprise license, tier `enterprise`**: all current and future probe types

### Where the license is stored

The license is kept in a dedicated file, `license.jwt`, next to `agent.yaml`:

- Linux: `/etc/senhub-agent/license.jwt`
- Windows: `%ProgramData%\SenHub\license.jwt`

Keeping it in its own file makes it easy to hand over and avoids pasting a long
token into your YAML. The token is stored in clear text there by design (it is
signed, bound to your organisation or to one agent key, and grants nothing on
its own), so it is not sealed.

> An existing install that still has the token inline under `agent:` `license:`
> in `agent.yaml` keeps working, and is moved to `license.jwt` automatically on
> the next start.

### License Format

A licence is a signed JWT, a token of about 700 characters starting with
`eyJ`. The short `SH-...` keys of versions before 0.3.0 are no longer
accepted; the agent says so when it meets one, and support re-issues it
as a JWT.

### Activating a License

**Option A — drop the file (simplest).** Save the license file you received
from support as `license.jwt` next to `agent.yaml` (see paths above):

```bash
# Linux
sudo cp license.jwt /etc/senhub-agent/license.jwt
```

**Option B — CLI.** Activate with the token; this validates it, verifies that it
is issued for this agent (or for your organisation), and writes `license.jwt` for you:

```bash
sudo /usr/local/bin/senhub-agent license activate - < license.jwt
```

Read from standard input, the token stays out of the process list and the
shell history; it is also accepted as the argument.

Either way, a running agent applies the license within a few seconds, without
a restart. Only an agent whose configuration watch is off (`senhub-agent doctor`
reports it) needs a restart to see it.

!!! warning "Never copy an agent key to another machine"
    A licence bound to one agent key is valid on that agent only. To license
    another agent, ask support for a licence for that agent or for your
    organisation. Do not copy `key` from one `agent.yaml` to another: the
    agent's identity in every output is derived from it (its
    `service.instance.id`, the address PRTG and Nagios read), so two agents
    sharing a key report as one. Their own metrics mix, and in a topology
    graph each overwrites the other's entities, so one host appears detached.

### Verifying License Status

You can check the license status at any time:

```bash
sudo /usr/local/bin/senhub-agent license show
```

Or via the API:
```bash
curl http://localhost:8080/api/{key}/license/status
```

Example API response:
```json
{
  "status": "active",
  "tier": "pro",
  "expires_at": "2026-06-30T23:59:59Z",
  "days_remaining": 120,
  "authorized_probes": ["citrix", "netscaler", "redfish", "veeam"],
  "free_tier_probes": ["cpu", "memory", "logicaldisk", "network", "mysql", "postgresql", "redis", "docker", "syslog", "..."]
}
```

`authorized_probes` lists the Enterprise probes this license unlocks (Core probes are
always available and are not repeated here). `free_tier_probes` is the full
Core offer — the whole universal collection, abbreviated above; see the
[probe catalog](probes/index.md) for the tier badge on every probe.

### License Tiers

| Tier | Available Probes |
|------|-----------------|
| **Core** (`free`) | The universal collection — OS/host, logs, network checks, application, database and broker probes. See the [probe catalog](probes/index.md) for the tier badge on each probe. |
| **Enterprise** (`pro`) | All Core probes + citrix, netscaler, veeam, redfish, ibmi, powerstore, mssql_ha, oracle_enterprise, oracle_adr, hyperv_ha, vsphere_ha, ad_hybrid, exchange_online, azure_container_apps, azure_container_app_jobs, azure_monitor, azure_log_query, entra_id, ping_gateway, ping_webapp, load_webapp |
| **Enterprise** (`enterprise`) | All probes (including future additions) |

### Grace Period

When a license expires, there is a 7-day grace period during which premium probes continue to work. After the grace period, the agent reverts to Core probes only.

### Other License Commands

```bash
sudo /usr/local/bin/senhub-agent license show            # Show current license details
sudo /usr/local/bin/senhub-agent license key             # Print the agent key a licence is bound to
sudo /usr/local/bin/senhub-agent license remove          # Remove license (reverts to free tier)
sudo /usr/local/bin/senhub-agent license remove --force  # Remove without confirmation prompt
```

## Auto-Update

The agent checks for new versions. Whether it installs them itself depends on the platform:

- **Linux:** the running agent never installs a new version. It only reports that one is available. Install it yourself with `sudo senhub-agent update`; on a `.deb` or `.rpm` install, use the package manager instead (the command refuses there). This is deliberate: the service account cannot rewrite its own binary, so a compromised agent cannot make itself persistent.
- **Windows, MSI install:** with `enabled: true` the agent downloads the signed MSI and applies it.
- **Windows, ZIP install:** with `enabled: true` the agent replaces its binary.

```yaml
auto_update:
  enabled: false          # Install new versions (Windows only; Linux reports them)
  include_beta: false     # Include beta versions in update checks
  url: "https://eu-west-1.intake.senhub.io/"
```

| Parameter | Default | Description |
|-----------|---------|-------------|
| `enabled` | `false` | Install new versions when available. Applies to Windows only; on Linux the agent only reports the new version |
| `include_beta` | `false` | Include beta versions in update checks |
| `url` | SenHub releases | Update server URL. The **base** the agent appends to — a value carrying `/releases` or `/download` makes every derived URL double it |
| `version` | `latest` | Target the periodic updater tracks. `latest` resolves the newest stable; an explicit version pins to it |

**Precedence.** A fleet server connected through OpAMP can push an `update` block (see [Updates driven by the server](opamp.md#updates-driven-by-the-server-v2)). While that block is in force it replaces `enabled` and `version` of this file: `auto: true` turns updates on even when `enabled: false`, and its `target_version` replaces `version`. `url` and `include_beta` always stay local. When the server stops sending the block, or the overlay is withdrawn, this file rules again at once, without a restart. A tarball install, or a `.deb` or `.rpm` install whose root update unit is disabled, answers such a target with `not_replaceable`; with the unit enabled, a package install applies it through [the root update unit](installation.md#the-root-update-unit), which ignores `url` and uses the release server built into the agent.

Even with `enabled: false`, the agent checks for new versions at startup and logs a message if an update is available. Use `sudo /usr/local/bin/senhub-agent update --list` to see available versions and `sudo /usr/local/bin/senhub-agent update <version>` to install manually.

## Validating Configuration

Use the built-in configuration checker before deploying changes:

```bash
sudo /usr/local/bin/senhub-agent config check
sudo /usr/local/bin/senhub-agent config check /etc/senhub-agent/agent.yaml
```

This validates:
- YAML syntax (with line-level error context for syntax errors)
- Required fields and values
- License validity and agent key binding
- Probe types and required parameters
- Storage strategy names

Example output:
```
Checking configuration: /etc/senhub-agent/agent.yaml

  [OK]   config_version: 3
  [OK]   agent.key: set (UUID, value hidden; `senhub-agent key show` prints it)
  [OK]   agent.license: tier=pro, expires=2031-04-14
  [OK]   License binding verified
  [OK]   1 probe(s) configured
  [OK]   Probe "veeam-prod" (type: veeam)
  [OK]   Storage: http

Configuration is valid.
```

## Multi-File Configuration Layout

The multi-file layout is what `install`, `config init` and the Windows MSI generate. An existing monolithic `agent-config.yaml` is converted by the agent itself at its next start (see [Backward compatibility](#backward-compatibility)); `senhub-agent config migrate` does the same conversion on demand.

### Per-OS default paths

The agent looks for the multi-file layout in the **same directory as `agent.yaml`** (or `agent-config.yaml`). The defaults match how the installer lays things out per OS:

| OS | `agent.yaml` | `probes.d/` | `strategies.d/` |
|---|---|---|---|
| **Linux** | `/etc/senhub-agent/agent.yaml` | `/etc/senhub-agent/probes.d/` | `/etc/senhub-agent/strategies.d/` |
| **Windows (MSI)** | `%ProgramData%\SenHub\agent.yaml` | `%ProgramData%\SenHub\probes.d\` | `%ProgramData%\SenHub\strategies.d\` |
| **macOS** | `/usr/local/etc/senhub-agent/agent.yaml` | `/usr/local/etc/senhub-agent/probes.d/` | `/usr/local/etc/senhub-agent/strategies.d/` |

Override any of these by passing `--config-path` to the agent. An absolute path is used as given; a relative path resolves next to the binary. The directories `probes.d/` and `strategies.d/` are always resolved next to whichever `agent.yaml` is loaded.

### Layout

```
<config dir>/
├── agent.yaml                     # Global settings only (no probes/storage)
├── probes.d/
│   ├── 01-system.yaml             # YAML array of probe configs
│   ├── 10-citrix.yaml
│   └── 20-netscaler.yaml
└── strategies.d/
    ├── 01-http.yaml               # One strategy per file
    ├── 02-prometheus.yaml
    └── 10-otlp.yaml
```

- Files are loaded in **alphabetical order** within each directory. The two-digit prefix is a convention, not a requirement — use it to control merge order.
- Files matching `.*` (dotfiles) or `*.disabled` are **skipped**. Disable a fragment by renaming it: `mv 20-citrix.yaml 20-citrix.yaml.disabled`.
- An **empty** `probes.d/` directory is valid (zero entries, no error).
- `strategies.d/` must define at least one output. Otherwise, the agent refuses to start. With OpAMP enabled, it starts without an output. See [An agent without an output](opamp.md#an-agent-without-an-output).
- Each file in `strategies.d/` has **exactly one** top-level key, which is the strategy name. Duplicate strategy across files: later file wins, a WARN log surfaces the override.
- Only files ending in `.yaml` or `.yml` are read. A copy taken before an edit (`otlp.yaml.bak`, `otlp.yaml.20260908`) is not loaded, and the agent names the files it left out at start, so a copy is never mistaken for a live fragment. Rename a file to `*.disabled` to set it aside on purpose.

### `agent.yaml` example (global only)

```yaml
config_version: 3
agent:
  key: "550e8400-e29b-41d4-a716-446655440000"
cache:
  retention_minutes: 5
auto_update:
  enabled: false
```

### `probes.d/01-system.yaml` example

```yaml
- name: CPU
  type: cpu
  params:
    interval: 30
- name: Memory
  type: memory
  params:
    interval: 30
```

### `strategies.d/01-http.yaml` example

```yaml
http:
  bind_address: "127.0.0.1"
  port: 8080
  endpoints: [prtg, nagios, prometheus, web]
```

### Backward compatibility

At each start, a main file that contains a top-level `probes:` or `storage:` block is split into the multi-file layout before it is loaded, by the same engine as `senhub-agent config migrate`. The globals stay in the main file, each strategy goes to its own `strategies.d/` file, and each probe to its own `probes.d/NN-<name>.yaml`, numbered from 10 in the original order (from 0.6.5; 0.6.2 to 0.6.4 put every probe in `probes.d/00-host.yaml`). Fragments the installer laid down and that were never edited (an empty file, or the default `probes.d/00-host.yaml`, `probes.d/05-services.yaml`, `probes.d/06-swarm.yaml` or `strategies.d/00-http.yaml`) are set aside with the suffix `.install-default` rather than blocking the split (from 0.6.4; earlier versions refused to split beside them). A fragment you wrote yourself still blocks it, since the split would start what the monolithic file had been ignoring. The agent checks that the split layout resolves to the same configuration as the original file, and restores the original otherwise. The original file is kept as `<file>.pre-multi-file.<timestamp>` until the secrets are sealed, then deleted, since it may hold them in plain text. Inline secrets are then sealed into the secret store, as at any start. The log says which happened:

> Harmonised monolithic config to multi-file layout

> Monolithic config not split; continuing with the current layout

When the split does not happen, for instance when the file is newer than the agent understands or the check above fails, the agent uses the **legacy monolithic** path and **ignores** `probes.d/` and `strategies.d/`:

> Legacy monolithic config detected (top-level probes:/storage: present) — *.d/ directories are IGNORED. Migrate by trimming probes and storage out of the top file.

A tool that writes the monolithic file (Ansible, a deployment script) sees it rewritten at the next start. Point the tool at the multi-file layout, or run `senhub-agent config migrate` once and manage the fragments from then on.

## Environment and File Substitution

String values in any configuration file can reference environment variables or file contents:

| Syntax | Resolves to |
|---|---|
| `${env:VAR}` | Value of `$VAR`, or empty string if unset |
| `${env:VAR:-fallback}` | Value of `$VAR`, or `fallback` if unset |
| `${file:/path/to/file}` | File contents, **trimmed of whitespace**. Error if the file is missing. |
| `${file:/path:-fallback}` | File contents, or `fallback` if the file is missing |
| `${secret:NAME}` | Value from the OS-native [secret store](secret-store.md). Error if the name is unknown or no backend is available. |
| `${secret:NAME:-fallback}` | Stored value, or `fallback` if the name is unknown |
| `$$` | Literal `$` character (escape) |

Substitution applies to **values** only — never to YAML keys. References inside `params:` blocks of probes and strategies are also resolved.

For `${secret:}` — storing values, the per-OS backends, and sealing inline secrets — see the [Secret Store](secret-store.md) page.

### Examples

```yaml
probes:
  - name: db
    type: mysql
    params:
      host: "${env:DB_HOST:-127.0.0.1}"
      username: monitor
      password: "${file:/etc/senhub-agent/secrets/db_password}"
```

A missing required reference (file not found, no default) **aborts agent boot** with the offending reference in the error message. An unset environment variable without a default substitutes to an empty string and does **not** abort — match POSIX shell behaviour.

## Configuring probes from environment variables

A probe can be declared, and any probe of the files adjusted, from environment variables, with one rule that holds for a container, a systemd unit, a Helm chart or Podman alike. Nothing to place on the disk; the agent reads the variables at every start, whatever it was started from.

```
SENHUB_PROBE_<NAME>_TYPE=<probe type>      declares a probe named <name>
SENHUB_PROBE_<NAME>_<PARAM>=value          sets one of its parameters
SENHUB_PROBE_<NAME>_<BLOCK>__<PARAM>=value sets a parameter inside a block
SENHUB_PROBE_<NAME>_<PARAM>_FILE=/path     reads the value from a file
```

### How a name is read

- After `SENHUB_PROBE_`, the **first underscore ends the name**. The name holds letters and digits only and is lowercased: `SENHUB_PROBE_PG_HOST` is the parameter `host` of the probe `pg`. A name with a hyphen cannot be written in a variable; to tune a probe called `smtp-prod` from the environment, write `SENHUB_PROBE_SMTPPROD_...`: hyphens and underscores are ignored when the name is matched against the probes of the files. A probe declared only by the environment takes the name as written, lowercased.
- Everything after the name is the field. A **double underscore nests**, a single underscore stays part of the key: `SENHUB_PROBE_PG_MAX_REPLICATION_LAG_SECONDS` is `max_replication_lag_seconds`, and `SENHUB_PROBE_CA_DISCOVERY__MAX_APPS` is `discovery.max_apps`.
- Parameter names are matched to the probe's schema without regard to case, and an alternative spelling the probe accepts resolves to its canonical key.
- A variable that is empty counts as unset.

### Fields of the probe entry

Five keys of a probe entry sit beside `params`. They are reached by their own name, ahead of any parameter:

| Variable | Sets |
|---|---|
| `SENHUB_PROBE_<NAME>_TYPE` | `type`; required to declare a probe that no file defines |
| `SENHUB_PROBE_<NAME>_ENABLED` | `enabled` (`true` or `false`) |
| `SENHUB_PROBE_<NAME>_LOG_STRATEGIES` | `log_strategies`, comma-separated (`otlp,event`) |
| `SENHUB_PROBE_<NAME>_LOG_REDACT` | `log_redact`, `false` to leave the probe's log records unmasked |
| `SENHUB_PROBE_<NAME>_CUSTOM_TAGS__<KEY>` | one entry of `custom_tags` |
| `SENHUB_PROBE_<NAME>_GOVERNANCE__<KEY>` | `governance`, for example `GOVERNANCE__CRITICALITY` or `GOVERNANCE__LABELS__APPLICATION` |

Everything else is a parameter. `interval` is a parameter of each probe, so `SENHUB_PROBE_PG_INTERVAL=5m` sets it. In the rare case a parameter carries one of the names above, prefix it with `PARAMS__`: `SENHUB_PROBE_<NAME>_PARAMS__<KEY>`. `snmp_poll`, whose device block is also called `governance`, is reached that way (`PARAMS__GOVERNANCE__...`).

### Typed from the probe's schema

The value is read according to the type the probe declares for the parameter:

| Declared type | Written as |
|---|---|
| string | as is |
| integer, number | `5433`, `0.5` |
| boolean | `true`, `false` (also `1`, `0`, `yes`, `no`, `on`, `off`) |
| duration | seconds (`90`) or a duration (`30s`, `5m`) |
| list of strings | comma-separated, spaces around items ignored: `a, b, c`. A JSON array (`["a,b","c"]`) when an item holds a comma |
| mapping (headers, labels) | one entry per variable, `SENHUB_PROBE_<NAME>_HEADERS__X_REQUEST_NAME=v` (the entry name is lowercased), or the whole mapping as a JSON object, which keeps the case |
| block | one variable per field with `__`, or the whole block as a JSON object |
| list of blocks | a JSON array of objects |

A probe type unknown to this build, a parameter its schema does not declare, a value that does not fit its type or its list of accepted values, or a required parameter left out, **stops the agent at load** and the message names the variable. A probe type that has no schema (a few commercial probes) accepts string values only, with a warning in the log, and nothing is checked.

### No `${env:}` inside a value

A value taken from a `SENHUB_PROBE_*` variable is used as written: a `${env:OTHER}` inside it is **not** expanded, and the text reaches the probe as is. A secret is the only value that is turned into a reference, and only to its own variable or file. To give several probes the same credential, point each one's `_FILE` variable at the same mounted secret (`SENHUB_PROBE_CAJ_CLIENT_SECRET_FILE=/run/secrets/az_secret`, repeated for each probe), or declare the probes in `SENHUB_PROBES` (or a `probes.d` file), where `"${env:AZ_CLIENT_SECRET}"` is resolved at every start.

### Secrets

A parameter the schema marks secret, or whose name looks like one (`password`, `token`, `secret`, `api_key`, `dsn`, `community`), is never written into the loaded configuration: it holds a reference to the variable, and `config show` prints that reference with `--raw` and `***` by default. For a secret that lives in a file, which is how Docker, Kubernetes and Podman deliver them, add `_FILE`:

```
SENHUB_PROBE_PG_PASSWORD_FILE=/run/secrets/pg_password
```

The file is read at every start and its content trimmed. Giving both `SENHUB_PROBE_PG_PASSWORD` and `SENHUB_PROBE_PG_PASSWORD_FILE` is refused. When the schema owns a key that itself ends in `_file` (`tls.ca_file`), the exact name wins: `SENHUB_PROBE_PG_TLS__CA_FILE` is that key, and reading it from a file takes `SENHUB_PROBE_PG_TLS__CA_FILE_FILE`.

### Precedence

`SENHUB_PROBE_*` overlays the files (`agent.yaml`, `probes.d/`) and, in a container, the fragment written from `SENHUB_PROBES`, once they are merged. It is applied key by key, and **the environment wins**:

- A probe of the same name in a file or in `SENHUB_PROBES` keeps what it says, **except for the parameters the environment sets, which win** (as in Grafana). Blocks are merged key by key; a list is replaced whole.
- A name found in no file creates the probe, and `SENHUB_PROBE_<NAME>_TYPE` is then required.
- A `TYPE` that differs from the type of the probe in the file is refused.

`agent config show` prints the merged result, and a first line names the `SENHUB_PROBE_*` variables the probes were read from (names, never values). `--raw` shows a secret as its `${env:...}` or `${file:...}` reference.

### Examples

A PostgreSQL probe, from nothing but the environment:

```bash
SENHUB_PROBE_PG_TYPE=postgresql
SENHUB_PROBE_PG_HOST=db.internal
SENHUB_PROBE_PG_USERNAME=monitor
SENHUB_PROBE_PG_PASSWORD_FILE=/run/secrets/pg_password
SENHUB_PROBE_PG_INTERVAL=30
SENHUB_PROBE_PG_TLS__CA_FILE=/etc/ssl/pg-ca.pem
SENHUB_PROBE_PG_GOVERNANCE__LABELS__APPLICATION=billing
```

The probe `web` of a file keeps its targets and has its interval and its state changed:

```bash
SENHUB_PROBE_WEB_INTERVAL=15
SENHUB_PROBE_WEB_ENABLED=false
```

Azure Container Apps, [list mode](probes/azure_container_apps.md), one probe per application, sharing the credentials (the probe name is yours, the application name goes in `APP`):

```bash
SENHUB_PROBE_CA_TYPE=azure_container_apps
SENHUB_PROBE_CA_APP=oltp
SENHUB_PROBE_CA_TENANT_ID=00000000-0000-0000-0000-000000000000
SENHUB_PROBE_CA_CLIENT_ID=11111111-1111-1111-1111-111111111111
SENHUB_PROBE_CA_CLIENT_SECRET_FILE=/run/secrets/az_client_secret
SENHUB_PROBE_CA_SUBSCRIPTION_ID=22222222-2222-2222-2222-222222222222
SENHUB_PROBE_CA_RESOURCE_GROUP=rg-squash
# the same seven lines under SENHUB_PROBE_CA2_ for a second application
```

Azure Container Apps, discovery mode, one probe for the whole subscription:

```bash
SENHUB_PROBE_CA_TYPE=azure_container_apps
SENHUB_PROBE_CA_TENANT_ID=00000000-0000-0000-0000-000000000000
SENHUB_PROBE_CA_CLIENT_ID=11111111-1111-1111-1111-111111111111
SENHUB_PROBE_CA_CLIENT_SECRET_FILE=/run/secrets/az_client_secret
SENHUB_PROBE_CA_SUBSCRIPTION_ID=22222222-2222-2222-2222-222222222222
SENHUB_PROBE_CA_DISCOVERY__INTERVAL=300
SENHUB_PROBE_CA_DISCOVERY__EXCLUDE=*-preview
```

## Inspecting the merged configuration

The `agent config show` command prints the final, merged configuration as YAML with map keys sorted alphabetically:

```bash
sudo /usr/local/bin/senhub-agent config show              # default: --redact
sudo /usr/local/bin/senhub-agent config show --redact     # secrets masked with ***
sudo /usr/local/bin/senhub-agent config show --resolved   # references substituted, secrets in cleartext
sudo /usr/local/bin/senhub-agent config show --raw        # references preserved
```

- `--redact` (default): resolved configuration, but with values that came from `${file:..}` or `${secret:..}`, and any value whose YAML key matches `(?i)(key|token|password|passphrase|secret|community|credential|authorization|bearer|license|jwt)`, masked with `***`. Safe to copy into a support ticket or commit to source control.
- `--resolved`: the same configuration the agent boots with — `${env:..}` / `${file:..}` / `${secret:..}` resolved against the current environment, filesystem and secret store, secrets in cleartext. Ask for it explicitly.
- `--raw`: the merged configuration BEFORE substitution. Useful for auditing the layout (which files contributed which entries) before comparing against the resolved output.

Output is deterministic — two runs of the same input produce byte-identical output, suitable for `diff` and CI checks.

## Security Recommendations

- Protect configuration file permissions: Windows (Administrators only), Linux (`chmod 600`)
- Use service accounts with minimal permissions for probe credentials (Citrix, NetScaler, Redfish)
- Use HTTPS in production for the agent API
- Never commit configuration files containing passwords to version control
- Bind the agent to a specific network interface (`bind_address: "127.0.0.1"`) when remote access is not needed
- For secrets, prefer `${file:/path/to/secret}` references over inline values — file permissions limit blast radius and `agent config show --redact` masks them safely

## Troubleshooting Configuration

### Configuration Not Loading

Check agent logs for errors:

- Windows: `%ProgramData%\SenHub\logs\senhubagent.log`
- Linux: `/var/log/senhub-agent/senhubagent.log`

If there is a YAML syntax error, the agent keeps the previous valid configuration and logs the error.

### Probe Not Starting

Common causes:

- Invalid credentials (check logs for authentication errors)
- Network connectivity issues (verify the agent can reach the target system)
- License restrictions (verify the probe type is authorized in your license tier)
- Missing required parameters (check the probe-specific documentation)

Check probe-specific troubleshooting in the [Citrix Guide](probes/citrix.md) or [NetScaler Guide](probes/netscaler.md).
