<img src="../../assets/probe-logos/azure_container_apps.svg" alt="" class="probe-page-logo probe-page-logo-si">

!!! warning
    **License: Enterprise**: requires an Enterprise license.

    Shipped in the `senhub-agent` edition only (package or MSI); the `senhub-agent-oss` edition does not contain this probe, nor `senhub-agent check azure`, which answers `unknown command or flag "check"` there.

# Azure Container Apps

The Azure Container Apps probe reads the console log stream of an application hosted on Azure Container Apps: the standard output and standard error of every container of every replica, as they are written. It is the same stream `az containerapp logs show --follow` reads, obtained through Azure Resource Manager with an Entra ID app registration. Nothing changes in the container: no volume, no sidecar, no logging library.

Lines ride the agent's log rail exactly like lines read by `filetail`: the same parsers (raw, regex, json, logfmt), the same multiline folding for stack traces, and the same outputs (OTLP logs first). Each record carries the application, revision, replica and container it came from, so one stream never blends into another.

One probe instance follows one application, or every application of a subscription when a `discovery` block is set (see [Following a whole subscription](#following-a-whole-subscription)). To follow a chosen few, declare one instance per application, each with its own `name` and its own `bookmark_path`. Two instances sharing a bookmark would overwrite each other's position and replay or skip lines after a restart. With the environment variables of the agent, each instance is a few `SENHUB_PROBE_<NAME>_*` variables, see [From environment variables](#from-environment-variables).

Replicas that appear with a scale-out or a new revision are attached on the next scan; replicas that disappear are released.

**Collected data:**

- Every stdout and stderr line of every replica and container of the application, as log records
- The probe's own state as metrics: control-plane reachability, replicas seen, streams attached, records emitted, streams re-attached after a drop, and the reads left in the subscription's Azure Resource Manager budget

## Quick Start

```yaml
# probes.d/40-azure-container-apps.yaml — each file under probes.d/ is a YAML array of probes
- name: ca
  type: azure_container_apps
  params:
    tenant_id: "00000000-0000-0000-0000-000000000000"
    client_id: "11111111-1111-1111-1111-111111111111"
    client_secret: "${secret:ca.client_secret}"   # OS secret store; inline plaintext is auto-sealed on install
    subscription_id: "22222222-2222-2222-2222-222222222222"
    resource_group: rg-squash
    app: squash-tm
    bookmark_path: /var/lib/senhub-agent/ca.bookmark
    min_severity: warn                 # INFO and below never leave the agent
    exclude:
      - 'GET /health '                 # the platform's own probes
    parser:
      type: raw
    multiline:
      pattern: '^\d{4}-\d{2}-\d{2}'     # a line that starts with a date starts a record
  governance:
    criticality: high
    labels:
      application: squash-tm
```

The `governance` block is the agent's per-probe governance (see [Configuration](../configuration.md#governance-per-probe)); its label `application` is stamped on every log record and on the application entity, which is how a consumer finds everything of one application chain.

## Following a whole subscription

Naming applications one by one stops working at the scale of a tenant: the list has to be maintained, and an application created last week is collected only once somebody remembers it. A `discovery` block replaces the list with a question asked of Azure.

```yaml
- name: ca
  type: azure_container_apps
  params:
    tenant_id: "${env:AZ_TENANT}"
    client_id: "${env:AZ_CLIENT}"
    client_secret: "${secret:ca.client_secret}"
    subscription_id: "00000000-0000-0000-0000-000000000000"
    discovery:
      interval: 300                  # how often the subscription is asked
      max_apps: 60                   # hard cap on what one instance follows
      resource_groups: []            # empty = the whole subscription
      exclude: ["*-preview"]
```

`discovery` is exclusive with `app` **and** with `resource_group`: discovery finds the applications and their resource groups itself. A list you wrote and a list Azure answers would fight over the same bookmarks, so the configuration refuses the combination and says which key to remove. `subscription_id` and the credentials stay at the probe level.

| Key | Default | What it does |
|---|---|---|
| `interval` | `300` | Seconds between two enumerations of the subscription, 60 to 86400. The replica scan keeps its own, faster, cadence. |
| `max_apps` | `100` | Hard cap, 1 to 500. Applications beyond it are left out and the log says how many, rather than the list being silently truncated. |
| `resource_groups` | every group | Bounds the search. Not to be confused with the probe-level `resource_group`, which is refused here. |
| `include` / `exclude` | every name | Filter on the application name; `*` is the only wildcard and `exclude` wins. |

Four things are worth knowing before turning it on.

- **The role does not have to be granted on the whole subscription.** Azure returns, from a subscription-wide listing, only the resources the credential is allowed to read. Grant the role on one resource group and discovery finds exactly the applications of that group; grant it on the subscription and it finds them all. Measured on a real tenant: a role assigned on a single resource group returned its six applications from the subscription-wide call, and nothing else. So a security team that will not widen a read grant can still use discovery, bounded by the assignment rather than by a list.
- **What bounds an instance is the credential, not the probe.** Every application of one discovery shares the credentials and the subscription, because each of those is a single value. An application in another subscription belongs to another instance.
- **`resource_groups` narrows, it does not authorise.** The filter bounds the search inside what the credential can already read; it is a convenience, not a permission. What a credential may not read never appears, filter or no filter.
- **The cap protects the streams, not the calls.** Discovery costs one call per cycle whatever the subscription holds, and it saves one per application by carrying each stream endpoint in the same answer. What grows with the number of applications is the number of open streams, which is what `max_apps` is there to hold.

An application that appears is picked up at the next discovery; one that disappears has its streams released and its bookmark pruned, exactly as a replica does. Nothing has to be edited when a deployment adds or removes an application.

When several applications are followed, what describes an application is published per application, carrying its name and its resource group, while the collector's own counters stay whole: an operator watching the collector should not have to sum, and a series about an application must be readable back to it.

## From environment variables

Where placing a file is harder than setting a variable (a container platform, a Helm chart), the probe is declared by the agent's [environment rule](../configuration.md#configuring-probes-from-environment-variables). The probe name is yours; the examples call it `CA` (Container App), and its jobs counterpart `CAJ` (Container App Job). The application name goes in `APP`, and a name with a hyphen (`squash-tm`) is a value there, not part of a variable.

One probe per application (list mode), the credentials repeated for each. A second application is a second probe with its own name (`CA2`):

```bash
SENHUB_PROBE_CA_TYPE=azure_container_apps
SENHUB_PROBE_CA_APP=oltp
SENHUB_PROBE_CA_TENANT_ID=00000000-0000-0000-0000-000000000000
SENHUB_PROBE_CA_CLIENT_ID=11111111-1111-1111-1111-111111111111
SENHUB_PROBE_CA_CLIENT_SECRET_FILE=/run/secrets/az_client_secret
SENHUB_PROBE_CA_SUBSCRIPTION_ID=22222222-2222-2222-2222-222222222222
SENHUB_PROBE_CA_RESOURCE_GROUP=rg-squash
SENHUB_PROBE_CA_BOOKMARK_PATH=/var/lib/senhub-agent/ca.bookmark
```

The whole subscription (discovery mode), one probe:

```bash
SENHUB_PROBE_CA_TYPE=azure_container_apps
SENHUB_PROBE_CA_TENANT_ID=00000000-0000-0000-0000-000000000000
SENHUB_PROBE_CA_CLIENT_ID=11111111-1111-1111-1111-111111111111
SENHUB_PROBE_CA_CLIENT_SECRET_FILE=/run/secrets/az_client_secret
SENHUB_PROBE_CA_SUBSCRIPTION_ID=22222222-2222-2222-2222-222222222222
SENHUB_PROBE_CA_DISCOVERY__INTERVAL=300
SENHUB_PROBE_CA_DISCOVERY__EXCLUDE=*-preview
SENHUB_PROBE_CA_BOOKMARK_PATH=/var/lib/senhub-agent/ca.bookmark
```

Each instance keeps its own `bookmark_path`, under the agent's state directory, which should be a volume.

A collector that also feeds Zabbix sets `SENHUB_ZABBIX_HOSTNAME` to a fixed name, such as `aca-collector`. Container Apps gives each replica a new host name on every revision, and without a fixed name each revision registers as a new Zabbix host. Keep that collector to one replica; see [the container variables](../container.md).

The jobs of the same subscription are then followed too, by an added `jobs` probe on the same identity and resource groups; `SENHUB_PROBE_JOBS_TYPE=none` turns it off. See [Azure Container App Jobs](azure_container_app_jobs.md#followed-by-default-with-a-discovery-of-the-applications).

A `${env:...}` written inside one of these values is not expanded, and `SENHUB_PROBE_CA_CLIENT_SECRET=${env:AZ_SECRET}` would reach the probe as that literal text. To share one credential between probes, give each the same `..._CLIENT_SECRET_FILE`, or declare the probes in `SENHUB_PROBES`, where `${env:AZ_SECRET}` is resolved; see [the environment rule](../configuration.md#no-env-inside-a-value). The variables overlay the probes of the files and of `SENHUB_PROBES`, key by key, and win.

## Configuration Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:494f0d962f96b6ac81baf55bfabd94974d737becc9c1d5607ceaba25f19170a8 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `tenant_id` | In practice | - | Entra ID tenant (directory) ID; required unless SENHUB_AZURE_TENANT_ID is set for every Azure probe of the agent; not needed with auth: managed_identity |
| `client_id` | In practice | - | Application (client) ID of the app registration; required unless SENHUB_AZURE_CLIENT_ID is set for every Azure probe of the agent; with auth: managed_identity, the client ID of a user-assigned identity (empty for the system-assigned one) |
| `client_secret` | In practice | - | Client secret of the app registration; one of client_secret, client_secret_file, SENHUB_AZURE_CLIENT_SECRET or SENHUB_AZURE_CLIENT_SECRET_FILE is required, in that order of precedence; with auth: client_secret (the default) only. A secret: reference it with `${secret:…}`, `${env:…}` or `${file:…}` rather than writing it in the file |
| `client_secret_file` | No | - | File holding the client secret (a mounted secret, for example); read when the probe is configured. Used when client_secret is not set |
| `auth` | No | `client_secret` | How the probe authenticates to Entra ID: client_secret (default), certificate (an app registration certificate, certificate_file), or managed_identity (the identity of the Azure VM the agent runs on; client_id then names a user-assigned identity, empty for the system-assigned one). One of `client_secret`, `certificate`, `managed_identity` |
| `certificate_file` | If `auth` is `certificate` | - | PEM file holding the app registration's certificate and its unencrypted RSA private key, read when the probe is configured. With auth: certificate. A .pfx must be converted to PEM first |
| `certificate_key_file` | No | - | PEM file holding the private key, when certificate_file holds only the certificate |
| `subscription_id` | In practice | - | Subscription that holds the Container App; required unless SENHUB_AZURE_SUBSCRIPTION_ID is set for every Azure probe of the agent |
| `resource_group` | No | - | Resource group of the Container App; required unless 'discovery' is set, which finds it |
| `app` | No | - | Name of the Container App; required unless 'discovery' is set, which finds them |
| `discovery` | No | - | Follow every application the subscription holds instead of naming one; exclusive with 'app' and 'resource_group' |
| `discovery.interval` | No | `300` | Seconds between two enumerations of the subscription; the replica scan keeps its own cadence |
| `discovery.max_apps` | No | `100` | Hard cap on how many applications one instance follows; what is left out is named in the log |
| `discovery.resource_groups` | No | - | Bound the search to these resource groups; empty means every group the credential can read |
| `discovery.include` | No | - | Follow only the names matching one of these; '*' is the only wildcard |
| `discovery.exclude` | No | - | Never follow a name matching one of these; wins over include |
| `containers` | No | - | Container names to read; empty reads every container |
| `tail_lines` | No | `100` | Lines re-read when a stream is (re)attached, 0 to 300; already published lines are dropped |
| `interval` | No | `60` | Seconds between replica scans |
| `bookmark_path` | No | - | File keeping the last published timestamp per stream, so a restart does not publish the re-read tail twice. Defaults to <probe name>.bookmark in the agent state directory; a bookmark kept elsewhere before (for example <app>.bookmark) must be named here, otherwise the first start replays up to tail_lines per container once |
| `parser` | No | - | How each line is read |
| `parser.type` | No | `raw` | Shape of a line; raw keeps it whole. One of `raw`, `regex`, `json`, `logfmt` |
| `parser.pattern` | No | - | Regular expression with named groups (type regex) |
| `parser.timestamp_field` | No | - | Parsed field that carries the record timestamp |
| `parser.timestamp_format` | No | - | Go layout of the timestamp field |
| `multiline` | No | - | Fold physical lines into one record |
| `multiline.pattern` | No | - | Regular expression that marks a record boundary |
| `multiline.negate` | No | `false` | Fold the lines that do not match the pattern instead of those that do |
| `multiline.match` | No | `after` | Whether a folded line joins the record before it or the one after it. One of `after`, `before` |
| `max_bytes_per_line` | No | `1048576` | Cap on one assembled record |
| `min_severity` | No | - | Drop records below this severity; a record whose severity cannot be read is kept. One of `trace`, `debug`, `info`, `warn`, `error`, `fatal` |
| `exclude` | No | - | Regular expressions; a line matching one is dropped before parsing |
| `attach_spacing_ms` | No | `400` | Milliseconds between two stream attaches of this instance; the endpoint refuses a burst with 429 |
| `authority_host` | No | `login.microsoftonline.com` | Entra ID authority, for sovereign clouds |
| `management_host` | No | `management.azure.com` | Azure Resource Manager endpoint, for sovereign clouds |

<!-- schema:params:end -->

The `parser` and `multiline` blocks are the same ones [File Tail](filetail.md) documents, with the same fields and the same meaning.

## Log Records

Each record's body is the line (or the folded multiline record). Attributes:

| Attribute | Value |
|-----------|-------|
| `cloud.provider` | `azure` |
| `cloud.region` | The application's Azure region |
| `cloud.resource_id` | The ARM resource ID of the application |
| `senhub.azure_container_apps.app` | The application name. Not `service.name`: that key stays the identity of the resource that emits the record, the agent, and a record-level copy of it collides with it in every store. |
| `senhub.azure_container_apps.revision` | The revision the line came from |
| `senhub.azure_container_apps.replica` | The replica the line came from |
| `container.name` | The container the line came from |
| `log.iostream` | `stdout` or `stderr` |

Fields lifted by the `json`, `regex` and `logfmt` parsers are added as attributes; a `message`, `level` or configured timestamp field is promoted the same way as in `filetail`.

## Metrics Collected

| Metric | Unit | Description |
|--------|------|-------------|
| `senhub.azure_container_apps.up` | `{status}` | `1` when Azure Resource Manager answered the last replica scan, else `0` |
| `senhub.azure_container_apps.scan.failures` | `{scan}` | Cumulative scans Azure refused, one series per `reason` |
| `senhub.azure_container_apps.replicas` | `{replica}` | Replicas of the active revisions seen at the last scan |
| `senhub.azure_container_apps.revisions.active` | `{revision}` | Revisions marked active at the last scan |
| `senhub.azure_container_apps.streams.open` | `{stream}` | Streams currently attached, one per replica and container |
| `senhub.azure_container_apps.streams.wanted` | `{stream}` | Streams the last scan decided to hold |
| `senhub.azure_container_apps.stream.reconnects` | `{reconnect}` | Cumulative streams re-attached after a drop |
| `senhub.azure_container_apps.stream.attach_throttled` | `{attach}` | Cumulative attaches refused for rate by the stream endpoint |
| `senhub.azure_container_apps.stream.token.ttl` | `s` | Seconds left on the console stream token |
| `senhub.azure_container_apps.records_emitted` | `{record}` | Cumulative records published to the log rail |
| `senhub.azure_container_apps.records_dropped` | `{record}` | Cumulative lines dropped at the source by `exclude` or `min_severity` |
| `senhub.azure_container_apps.records_unparsed` | `{record}` | Cumulative lines the declared parser could not read |
| `senhub.azure_container_apps.records.last_age` | `s` | Seconds since a line last left this probe |
| `senhub.azure_container_apps.arm.reads_remaining` | `{request}` | Reads left in the subscription's Azure Resource Manager budget, as the last answer reported it |

These describe the collection, not the application. What the containers themselves consume is Azure Monitor's to answer, through a different interface.

Four of them answer a question the others cannot:

- **`streams.wanted` against `streams.open`.** A gap means a replica the scan knows about whose stream is not attached, which the replica count alone cannot show once a replica holds more than one container or a container filter is set.
- **`scan.failures` by `reason`.** Reachability reads the same for a refused secret, an application that was deleted and a control plane pushing back; the reasons are `denied`, `not_found`, `throttled`, `refused`, `timeout` and `unreachable`. A refused scan costs no line, but a replica that appears while scans are refused is not picked up, so this is where that gap becomes visible.
- **`records_unparsed`.** A line the declared parser cannot read is dropped. Declare `json` on an application that also writes a plain startup banner and those lines leave no trace anywhere else.
- **`records.last_age`.** Silence, not failure: an application with nothing to say is legitimately silent. Read against `streams.open`, it separates a pipe that is alive from one that is merely attached.

`stream.reconnects` is expected to climb on its own. Azure closes every console stream about every ten minutes and the probe re-attaches; `stream.attach_throttled` is the one that says the pace is too fast for the environment.

## Requirements

- An **Entra ID app registration** with a **client secret**.
- A role assignment on the Container App (or its resource group) that includes `Microsoft.App/containerApps/read`, `Microsoft.App/containerApps/revisions/read`, `Microsoft.App/containerApps/revisions/replicas/read` and the action `Microsoft.App/containerApps/getAuthtoken/action`. **Reader is not enough**: it lacks the last one. Contributor covers all four; a custom role with those four is the least privilege.
- Outbound HTTPS from the agent host to `login.microsoftonline.com`, `management.azure.com` and the log stream endpoint of the application's environment (`*.azurecontainerapps.dev`).

!!! tip "Filter at the source"
    Every line read is sent, stored and billed somewhere. A Java application
    at INFO level writes tens of thousands of lines a day per replica; with
    `min_severity: warn` most of them never leave the agent, and the
    `records_dropped` metric shows what was left out. Filtering here saves
    the network egress from Azure, the intake and the storage, where a
    backend-side rule would only save the disk.

!!! note "How many applications one agent can follow"
    Each scan asks the control plane three questions per application, so
    two hundred applications at the default interval means ten calls a
    second. Measured on a bench of two hundred: five calls a second held
    for minutes with no refusal, ten a second was refused almost
    entirely, and two idle minutes restored the budget. The streams
    themselves were never the problem, and a refused scan costs no line:
    the streams already attached keep running, but a replica that
    appears while scans are refused is not picked up.

    Keep the scan under five calls a second: about a hundred
    applications at the default sixty-second `interval`, five hundred at
    `interval: 300`. Past that, split them across several agents, each
    with its own app registration, since the limit follows the caller.

!!! note "What the stream endpoint does, measured"
    Azure closes every console stream about ten minutes after it was
    attached, all of them at once; the probe re-attaches within seconds
    and, on a bench of twenty-four containers, no line was lost across
    the cut. Attaches are paced (one every 400 ms) because a burst of
    twenty is refused with 429 "request rate is too high"; a refused
    attach is retried with the delay the endpoint asks for. Expect the
    `stream.reconnects` counter to grow by the number of streams every
    ten minutes: that is normal.

!!! note "A live stream, not an archive"
    The stream carries lines as they are written. While the agent is stopped, lines are not kept for it: on restart the probe re-reads the last `tail_lines` of each container, skips the ones its bookmark says were published, and resumes. Lines written beyond that window while the agent was down are lost to it. An application that needs every line kept keeps Azure's own Log Analytics as well; this probe is the low-latency path.

## Outputs

Log records are delivered to the outputs that consume logs, OTLP first; restrict them with the per-probe `log_strategies` key if needed. The state metrics are available through every configured output; for PRTG and Nagios, query the probe by its configured `name`:

```bash
curl "http://localhost:8080/api/{agentkey}/prtg/metrics/ca"
curl "http://localhost:8080/api/{agentkey}/nagios/metrics/ca"
```

### Sizing

Measured on 0.6.3 with one collector following 26 Container Apps (4 of them writing logs) and 3 jobs: about 0.01 vCPU (peak 0.02) and 150 MiB of working set, as Azure counts it. A container sized at 0.25 vCPU and 512 MiB leaves a wide margin. The state kept on the share is a few KiB, plus the logs queue during a backend outage.

### Shared credentials

To avoid repeating the identity of the app registration in every entry, set it once in the agent's environment. It serves both Azure probes (`azure_container_apps` and `azure_container_app_jobs`). A probe that sets a key itself keeps its own value for that key.

| Variable | Replaces |
|---|---|
| `SENHUB_AZURE_TENANT_ID` | `tenant_id` |
| `SENHUB_AZURE_CLIENT_ID` | `client_id` |
| `SENHUB_AZURE_CLIENT_SECRET` | `client_secret` |
| `SENHUB_AZURE_CLIENT_SECRET_FILE` | path of a file holding the secret (a mounted secret, for example) |
| `SENHUB_AZURE_SUBSCRIPTION_ID` | `subscription_id` |

The secret is taken from the first of these that is set: `client_secret`, `client_secret_file` (a probe key naming a file), `SENHUB_AZURE_CLIENT_SECRET`, `SENHUB_AZURE_CLIENT_SECRET_FILE`. A secret file that cannot be read is an error, not a fallback. The variables are read when the probe is configured, so changing them needs a restart.

```yaml
probes:
  ca:
    type: azure_container_apps
    discovery: {}
  caj:
    type: azure_container_app_jobs
    discovery: {}
```

#### Authentication

`auth` defaults to `client_secret`, the client secret described above. `auth: certificate` signs in with the app registration's certificate. `certificate_file` is a PEM file holding the certificate and its unencrypted RSA private key, or set `certificate_key_file` for a separate key. Convert a .pfx with:

```bash
openssl pkcs12 -in cert.pfx -out cert.pem -nodes
```

`auth: managed_identity` uses the identity of the Azure VM the agent runs on; set `client_id` only for a user-assigned identity. The two methods need no secret, and mixing their settings is refused.

### Checking the setup

`senhub-agent check azure` (in the `senhub-agent` edition only, like the Azure probes) verifies, without changing anything, that the credentials of the configured Azure probes (`azure_container_apps` and `azure_container_app_jobs`) can do what the probes need. It prints one verdict per line and never prints a secret. It reads the installed configuration and the sealed secrets it references, so run it with `sudo` (or as the agent's service account) on Linux, and from an administrator prompt on Windows.

```bash
senhub-agent check azure               # every enabled Azure probe in the installed configuration
senhub-agent check azure --probe caj   # one probe, by name
senhub-agent check azure /path/to/agent.yaml
```

For each probe it checks, in order:

| Line | What it verifies |
|---|---|
| `token` | Entra ID issues a token for the tenant, client ID and secret of the probe |
| `subscription` | The subscription can be read. A `WARN` here is normal when the role is scoped to a resource group |
| `apps` / `jobs` | The application (or, with `discovery`, every application) and the job are found, grouped by resource group |
| `permission` | Each action the probe needs is granted at its scope, from the effective permissions Azure reports for the credential |

The actions checked are `Microsoft.App/containerApps/read`, `.../revisions/read`, `.../revisions/replicas/read` and `.../getAuthtoken/action` for applications, and `Microsoft.App/jobs/read`, `Microsoft.App/jobs/*/read` and `Microsoft.App/jobs/getAuthtoken/action` for jobs. A role that only grants `jobs/executions/read` is reported as missing `jobs/*/read`: the verdicts would look right while no log line ever arrived.

The command exits with `0` when every required item passes and `1` when one fails (or when no Azure probe is configured), so it can gate a deployment script. Like the other commands, it runs as root or administrator.

### Dashboards

A ready-made Grafana dashboard for this probe, `azure-container-apps.json`, is provided in [`docs/grafana/`](https://github.com/senhub-io/senhub-agent/tree/master/docs/grafana) (see its README for the data path it expects). It covers coverage (applications followed out of found), per-application health, scan failures by reason, record volume and logs filtered by application and severity.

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
| `senhub.azure_container_apps.up` | `azure_container_apps_up` | Control Plane Reachable | # | 1 when Azure Resource Manager answered the last replica scan, else 0 |
| `senhub.azure_container_apps.replicas` | `azure_container_apps_replicas` | Replicas | # | Replicas of the active revisions seen at the last scan |
| `senhub.azure_container_apps.revisions.active` | `azure_container_apps_active_revisions` | Active Revisions | # | Revisions marked active at the last scan; more than one means a rollout in flight or a traffic split left in place |
| `senhub.azure_container_apps.streams.open` | `azure_container_apps_streams_open` | Streams Open | # | Console log streams currently attached (one per replica and container) |
| `senhub.azure_container_apps.streams.wanted` | `azure_container_apps_streams_wanted` | Streams Wanted | # | Streams the last scan decided to hold; the gap with the open ones is a replica known and not being read |
| `senhub.azure_container_apps.stream.token.ttl` | `azure_container_apps_stream_token_ttl` | Stream Token TTL | s | Seconds left on the console stream token; a renewal that stopped working is invisible until every stream dies at once |
| `senhub.azure_container_apps.records.last_age` | `azure_container_apps_records_last_age` | Seconds Since Last Record | s | Seconds since a line last left this probe; an application that says nothing is silent, not necessarily broken, so read it against the open streams |
| `senhub.azure_container_apps.arm.reads_remaining` | `azure_container_apps_arm_reads_remaining` | ARM Reads Remaining | # | Reads left in the subscription's Azure Resource Manager budget, as the last answer reported it |
| `senhub.azure_container_apps.records_emitted` | `azure_container_apps_records_emitted` | Records Emitted | # | Cumulative count of log records this probe has published to the log rail |
| `senhub.azure_container_apps.records.volume` | `azure_container_apps_records_bytes` | Records Bytes | B | Cumulative bytes of log record bodies this probe has published, per application under discovery; compares with what Log Analytics bills by volume |
| `senhub.azure_container_apps.records_dropped` | `azure_container_apps_records_dropped` | Records Dropped | # | Cumulative count of lines dropped at the source by exclude patterns or min_severity |
| `senhub.azure_container_apps.records_unparsed` | `azure_container_apps_records_unparsed` | Records Unparsed | # | Cumulative lines the declared parser could not read; a parser declared wrong loses every line and nothing else says so |
| `senhub.azure_container_apps.stream.reconnects` | `azure_container_apps_stream_reconnects` | Stream Reconnects | # | Cumulative count of console log streams re-attached after a drop |
| `senhub.azure_container_apps.stream.attach_throttled` | `azure_container_apps_attach_throttled` | Attaches Throttled | # | Cumulative attaches the stream endpoint refused for rate; counted apart from the reconnects, which climb on their own since Azure cuts every stream about every ten minutes |
| `senhub.azure_container_apps.scan.failures` | `azure_container_apps_scan_failures` | Scan Failures {reason} | # | Cumulative replica scans Azure refused, by cause: denied, not_found, throttled, refused, timeout, unreachable. Reachability alone reads the same for a wrong secret, a deleted application and a control plane pushing back |
| `senhub.azure_container_apps.discovery.found` | `azure_container_apps_discovery_found` | Applications Found | # | Applications the last successful subscription listing returned; found = followed + left out |
| `senhub.azure_container_apps.discovery.followed` | `azure_container_apps_discovery_followed` | Applications Followed | # | Applications this instance follows after the filters and the max_apps cap |
| `senhub.azure_container_apps.discovery.left_out` | `azure_container_apps_discovery_left_out` | Applications Left Out {reason} | # | Applications found but not followed, by cause: filter (include, exclude, resource_groups) or max_apps |
| `senhub.azure_container_apps.discovery.last_age` | `azure_container_apps_discovery_last_age` | Since Last Discovery | s | Seconds since the last successful subscription listing; climbs while discovery fails |
| `senhub.azure_container_apps.discovery.failures` | `azure_container_apps_discovery_failures` | Discovery Failures {reason} | # | Cumulative subscription listings Azure refused, by cause: denied, not_found, throttled, refused, timeout, unreachable |

<!-- schema:metrics:end -->
