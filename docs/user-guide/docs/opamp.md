# OpAMP remote management

## What it does

The OpAMP client lets a fleet server manage one agent remotely. The agent reports its description, health, and effective configuration to the OpAMP server; secrets are masked in that report. With the overlay enabled, the agent can also apply a signed configuration overlay sent by the server. OpAMP requires a licence that grants OpAMP (Enterprise). The client is off by default.

## Configuration

The `opamp:` block of `agent.yaml` configures the client.

| Name | Default | Meaning |
|---|---|---|
| `opamp.enabled` | `false` | Turns the OpAMP client on. |
| `opamp.endpoint` | empty | OpAMP server URL. Required when enabled: `wss://` with websocket, `https://` with http. A plain `ws://` or `http://` endpoint is accepted only on a loopback address or with `tls.insecure_skip_verify: true`. |
| `opamp.token` | empty | Access token. Required when enabled. Use a secret store reference; the token is never written in clear. |
| `opamp.transport` | `websocket` | `websocket` or `http`. |
| `opamp.heartbeat_interval` | `30s` | Heartbeat interval. Minimum `1s`. |
| `opamp.tenant` | empty | Server-side tenant for this agent. Required for the overlay; an overlay naming another tenant is refused. The agent description reports only whether it is set, as `senhub.opamp.tenant_set` (`true` or `false`), never the tenant itself. |
| `opamp.tls.ca_file` | empty | Optional CA bundle in PEM form. Without it, the system store is used. |
| `opamp.tls.insecure_skip_verify` | `false` | Skips TLS verification. Not allowed when the overlay is enabled. |
| `opamp.overlay.enabled` | `false` | Accepts a signed remote overlay. Needs a `wss://` or `https://` endpoint, a `tenant` and at least one signing key. |
| `opamp.overlay.signing_keys` | empty | Pinned ed25519 public keys. Each entry has `id` and `public_key`. A key never arrives over OpAMP. |
| `opamp.overlay.managed_probe_types` | empty | Probe types the server may create as managed probes. Empty means every type except `exec`. |
| `opamp.license_from_server` | `false` | Receives the licence and the revocation list from the fleet server. While it is `true`, `license activate` and `license remove` refuse: the server is the only writer of the licence. See [Licence delivered by the server](#licence-delivered-by-the-server). |
| `opamp.remote_actions` | every action except `detach` | Actions the agent accepts from the fleet server: `restart`, `diagnostics`, `probe_test`, `debug_window`, `detach`. A list replaces the default; `[]` accepts none. An action left out is not announced to the server. A request for `diagnostics`, `probe_test` or `debug_window` gets no answer, and nothing runs. A `restart` command that arrives anyway is refused with a reason, and for `detach` the revision is refused. `config check` reports an unknown name as an error; the running agent ignores it and logs a warning. |

Minimal example:

```yaml
opamp:
  enabled: true
  endpoint: wss://fleet.example.com/v1/opamp
  token: ${secret:fleet.opamp.token}
  tenant: <tenant>
```

Example with the overlay:

```yaml
opamp:
  enabled: true
  endpoint: wss://fleet.example.com/v1/opamp
  token: ${secret:fleet.opamp.token}
  tenant: <tenant>
  overlay:
    enabled: true
    signing_keys: [{id: <id>, public_key: <base64>}]
```

The endpoint, the tenant and the overlay key id and public key are those of your fleet server: copy them from its console rather than from this page. The values above are placeholders, and an agent given a wrong endpoint never connects.

`tls.ca_file` is optional; the system store is used without it. A token is never written in clear; use a secret store reference.

## The signed overlay

The overlay may change only a limited set of settings. In v1 it can enable or disable a local probe, set its interval from 10 to 3600 seconds, set the log level, and switch entities. In v2 it can also define whole managed probes from the server, adopt a local probe, deliver sealed secrets to managed probes, and pause the agent's own auto-update.

The local file wins. A probe disabled locally stays disabled. Every change is verified before use: an ed25519 signature by a pinned key, the tenant, the agent, and a strictly increasing revision. A verified change is applied by a reload. It is confirmed when the probes start; otherwise it is reverted to the previous overlay. An empty overlay brings the agent back to its local configuration. An overlay never modifies the content of the local files. Detaching an element renames its file to `<file>.detached`. With a single configuration file, or for an element written in `agent.yaml`, there is no file to rename and the detach is refused. With or without an overlay, the agent can rewrite its own files when it starts: it splits a single configuration file, adds a missing administration key and seals plaintext secrets.

## Managed probes (v2)

The agent publishes its catalogue of probe types and parameters. The server can only create types in that catalogue. `exec` is never in the catalogue unless the operator lists it in `opamp.overlay.managed_probe_types`. When that list is set, only its types can be managed. Managed outputs are described below.

## Catalogue v2

The agent announces `io.senhub.catalog/v2` beside `io.senhub.catalog/v1` and sends both catalogue messages. v1 keeps its shape for fleet servers that do not read v2: each parameter with its type, and whether it is required or secret.

v2 carries the description the local console renders its forms from, so a fleet server can draw the same forms:

```json
{
  "schema_version": 1,
  "agent_version": "0.7.5",
  "probes": {
    "icmp_check": {
      "licensed": true, "display_name": "ICMP Check", "category": "network",
      "multi_instance": true, "default_interval": 60, "testable": false,
      "params": [
        { "key": "targets", "kind": "string_list", "required": true, "label": "Targets", "group": "targets", "destination": true },
        { "key": "timeout", "kind": "int", "default": 5, "label": "Timeout", "unit": "s", "group": "collection" }
      ]
    }
  },
  "outputs": { "otlp": { "display_name": "OTLP", "mode": "push", "params": [ ... ] } },
  "group_labels": { "connection": "Connection", "targets": "Targets", ... }
}
```

- `probes` lists the probe types the overlay may manage, with the same rule as v1: `exec` only when `opamp.overlay.managed_probe_types` names it. `licensed` is the licence verdict for this agent, and `platforms` lists the systems a type runs on when it does not run everywhere.
- `outputs` lists every output type the agent can run. The overlay may define them in `managed_outputs`, see [Adopting a local output (v2)](#adopting-a-local-output-v2).
- `params` is an ordered list, sorted by `order`, lower first; a missing `order` counts as 0, and entries with equal values keep their declaration order, at every level of `fields`. Each entry keeps its own kind (`duration`, `block`, `map`, `block_list` are not merged), and carries, when it has them: `default`, `description`, `enum`, `group`, `example`, nested `fields`, `essential_when`, `label`, `min` and `max`, `pattern` (a full-match regular expression), `unit`, `show_when` (the field is shown, sent and required only while its conditions hold), `order`, `destination`, `local_name`, `file_only`, `free_text`, `comma_list`, `secret_values` and `readable_keys`. `secret_values` marks a map whose values are secrets. `readable_keys` lists the map keys that may stay clear. `destination` marks a field that says where the agent connects: when it changes, a stored credential must be entered again, as the agent refuses to send a kept secret to a new target. `local_name` marks a field whose value names this host, such as `hostname` of the `zabbix` output. `file_only: true` marks a parameter only the local file may set; on an output, it is every parameter the agent refuses with `param_file_only`: those naming a host file or directory, the listener settings and the console block. A few nested keys, such as `tls.key_file` of the `zabbix` output, carry it too, although the agent refuses them with another code. A `local_name` field can carry `destination` too, so the credential rule stays, but its value is not compared with `allowed_destinations`. `free_text: true` marks a pattern or query that is never checked. `comma_list: true` marks a value split on commas, and each item is checked as described in [Network paths in a managed element (v2)](#network-paths-in-a-managed-element-v2).
- `schema_version` changes only when a reader would misread the new shape.

The agent checks the declared `min`, `max` and `pattern` itself when it validates a configuration. With every probe and output type of the agent, the v2 document is about 150 KB. A v2 document over 1 MiB, or one that cannot be built, is not sent; v1 still is. The console's `/catalog/probes` and `/catalog/outputs` answers carry the same `schema_version` and `group_labels`.

## Auto-update pause (v2)

`auto_update: paused` from the server suspends the agent's hourly update check. A revision without the pause resumes the check. The pause is in force from the first update check after a restart. It ends or is kept as described in [When the update setting ends](#when-the-update-setting-ends). `senhub-agent status` shows it (`Paused by an extension`, and `agent.update.paused` in `--json`), and the self-metric `senhub.agent.update.paused` is 1 while it lasts.

## Updates driven by the server (v2)

A fleet server can turn the automatic update on or off for an agent and give it the version to run. The agent announces `io.senhub.update-control/v2` besides `io.senhub.update-control/v1`; a server sends the `update` block only to an agent that announces v2.

```json
"update": { "auto": true, "target_version": "0.7.2", "allow_downgrade": false, "retry": false }
```

| Field | Meaning |
|---|---|
| `auto` | Required. `true` turns the automatic update on, `false` turns it off: no check, no call to the registry. |
| `target_version` | Optional, an exact `X.Y.Z` or `X.Y.Z-beta.N`. Absent, the agent follows the latest published stable version. Ignored when `auto` is `false`. |
| `allow_downgrade` | Optional, default `false`. Required when the target is lower than the running version. |
| `retry` | Optional, default `false`. Allows again a target that failed to start on this agent and was restored, once per overlay revision: the agent applies the block again after each restart, and a restart or a resend of the same revision does not retry again. A new revision with `retry: true` tries once more. |

The block is decoded strictly: an unknown field, a wrong type or a malformed version is refused with `schema`, and so is a block sent together with `auto_update` (which pauses the update; with the `update` block, `update.auto` takes its place) or sent to an agent that does not announce v2.

**Precedence.** While an accepted block is in force it replaces `auto_update.enabled` and `auto_update.version` of the local file. `auto_update.url` and `auto_update.include_beta` stay local. The agent checks within a second of accepting the block, without waiting for the hourly check. When the update setting ends, the agent goes back to the local file at once, without a restart. If the file says `enabled: true` and `latest`, it resumes following the latest version by itself. See [When the update setting ends](#when-the-update-setting-ends). The block is kept across a restart with the rest of the overlay, and `senhub.overlay.applied` echoes the accepted block.

**Which versions are allowed.** The agent reads the registry list (`/releases/releases.json`, or `/releases/beta/releases.json` for a beta target, whatever `include_beta` says) and the detached signature published next to it (`releases.json.minisig`). It checks that signature against the key built into the agent before using the list. A list that cannot be fetched or whose signature does not verify refuses the target with the reason `signature`. The signature carries a trusted comment, `senhub-releases channel=<stable|beta> seq=<integer>`, where `seq` is the Unix publication time. The agent refuses a list whose comment is missing or malformed, whose channel is not that of the path it fetched, or whose `seq` is lower than the highest one already accepted for that channel (kept in the agent state directory; a fresh state accepts the first valid list), so an old signed list cannot be replayed. All of these report the reason `signature`; the detail is in the agent log. A version is allowed while the signed list names it. The packages themselves still come from the registry, checked by SHA-256, minisign signature and, for an MSI, Authenticode; the server signs no package.

Each update check follows the setting it starts with: the server's setting, or the local file's setting when the server has none. If the server setting arrives, changes or ends, if updates are paused, or if the agent stops, a check in progress stops without sending more requests to the registry or installing anything. It is not reported as a failed update and does not use the server's one-time retry. The new setting is then checked, while an installation that has already begun continues.

**Refusals.** A refused block leaves the agent as it was and shows in `senhub.update.state` and `senhub.update.reason`.

| Code | Meaning |
|---|---|
| `target_not_published` | The target is not in the signed list. |
| `downgrade_not_allowed` | The target is lower than the running version and `allow_downgrade` is not set. Versions are ordered by semantic versioning 2.0: `0.7.2-beta.3` is lower than `0.7.2`. |
| `downgrade_msi` | A lower target on an MSI install: Windows Installer does not go back in place. Going back is done on the host, by uninstall and reinstall or by replacing the binaries (see [Going back to an earlier version on Windows](installation.md#going-back-to-an-earlier-version-on-windows)). The automatic restore of the previous version after a failed start still applies. |
| `beta_msi` | A beta target on an MSI install: no beta MSI is published. |
| `rolled_back:<version>` | The target is the version that failed to start on this agent and was restored. The memory lasts until another version installs successfully; `retry: true` lifts it. |
| `not_replaceable` | This install cannot replace itself, a tarball install, or a `.deb` or `.rpm` install whose root update unit is disabled (see [the root update unit](installation.md#the-root-update-unit)). |

**What the agent reports.** In the agent description, refreshed at each change and present from the first one:

| Attribute | Value |
|---|---|
| `senhub.update.state` | `idle`, `checking`, `downloading`, `installing`, `failed` or `rolled_back`. |
| `senhub.update.target` | The version aimed at; empty when none. |
| `senhub.update.reason` | A code from the table above, or `download`, `signature`, `install` when an attempt failed. |
| `senhub.install.kind` | `msi`, `zip`, `deb`, `rpm`, `tarball` or `unknown`. |
| `senhub.update.self_replace` | `true` when the agent can install a new version by itself (an MSI, a Windows ZIP install, or a `.deb`/`.rpm` whose root update unit is enabled), `false` otherwise — including a Linux tarball or bare-binary install, and a `.deb`/`.rpm` whose root update unit is disabled. A server reads it to refuse a target with `not_replaceable` before sending it. |
| `senhub.update.local_enabled` | `true` when `auto_update.enabled` is on in the local file, whatever the server setting in force. The agent reports it again when the file changes. A server reads it to find agents that would update by themselves once its setting ends. |

`service.version` stays the running version; after a successful installation the agent restarts and the new version is reported. The install kind comes from what the installers leave behind: the MSI registry marker, any other Windows install as `zip`, and on Linux a binary owned by a package (known to `dpkg` or `rpm`, as `/usr/bin/senhub-agent` is) as `deb` or `rpm`, otherwise `tarball`.

### When the update setting ends

The server can set the automatic update through a signed overlay. The overlay can carry a pause or an `update` block.

The update setting ends, and control returns to the local file, in these cases:

- A later signed revision no longer carries the setting.
- The operator sets `opamp.enabled: false`.
- The operator sets `opamp.overlay.enabled: false`.
- The operator removes the `opamp` block.

The agent logs a warning when the operator ends the setting.

Loss for another reason does not return control to the local file by itself. If the overlay still verifies against the pinned signing keys and still matches the tenant and the agent in the current configuration, the exact setting stays. This applies, for example, when only the licence no longer grants OpAMP.

In every other case, the agent reduces the setting to a hold. The automatic update is off. There is no target version, downgrade, or retry. This happens when the signing key is no longer pinned, the tenant changes, the `opamp` block cannot be read, or the stored overlay is unreadable.

The result is the same in a running agent and after a restart. Stopping the agent changes nothing. When the overlay verifies again, for example after the block is repaired, its exact setting replaces the hold.

The agent logs one warning for the loss. The warning names the three ways for the operator to give control back to the local file.

## Adopting a local probe (v2)

Adoption lets the server take over a probe that is already defined in your local file. The server sends a managed probe with the same name and type as the local one, marked as adopting it. From then on the server's definition runs and the local copy is inert: the agent does not start it. The local file is not modified. Withdrawing the overlay (an empty overlay) or disabling OpAMP brings the local probe back as it was written.

The agent announces the capability `io.senhub.adopt/v1`. With it, the agent also reports its local probes to the server in the effective configuration, so the server can offer them for adoption. The report lists, for each probe, its name, type, enabled state, interval, parameters (masked like the rest of the effective configuration), the parameters that point at a target (host, URL, port and similar), and the parameters that carry a local secret. It is capped at 200 probes; beyond that the report is cut and marked as truncated, and the probes left out cannot be adopted.

An adoption must keep the probe's name and type. It is refused in these cases:

- the probe is defined by environment variables (`adopt_env_defined`);
- the probe is disabled in the local file (`target_disabled_locally`);
- the adoption changes the target of the probe while the local probe still holds a secret that the new definition does not replace (`adopt_retarget_with_local_secret`). Without this rule, the local password would be sent to a new target.

An adopting probe sets its interval with the `interval` field, not as a parameter.

On restart, the stored overlay is verified again like any other overlay, and the agent checks again that the local probe still allows the adoption. If it no longer does (for example the probe was disabled, renamed or changed type in the file), the adoption is not applied, the agent logs `OpAMP adoption not applied: the local probe no longer allows it`, and the local probe runs as written.

An adopting probe identical to the one in the overlay in force (name, type, enabled, interval, parameters) never makes a later revision fail because the local file has changed since. If the local probe was removed, renamed, disabled, given another type or another target, or is now defined by the environment, the adoption is inert: the local file decides, a local secret is never sent to another target, the probe is listed in `inert` of `senhub.overlay.applied`, and the rest of the revision applies. A new or changed adoption is still refused. The agent announces `io.senhub.adopt-unchanged/v1` for this; without that capability, any such local edit refuses every later revision.

A parameter the revision sends replaces the local one whole, blocks included. A new or changed adoption whose block leaves out a secret of the local block is refused with `adopt_retarget_with_local_secret:<path>`, for example `adopt_retarget_with_local_secret:v3.auth_passphrase`. A reference such as `${env:NAME}` counts as a secret.

Some parameters go by several names, listed under `also_accepts` in the catalogue: `database` and `databases` for PostgreSQL, `per_database` and `expose_per_database` for MySQL. A value the revision sends replaces the parameter under all its names, so the merged definition and the effective configuration show only the name the revision used. For MySQL, `expose_top_tables` stands for `top_n_tables` and `per_table` together:

- a revision that sends `expose_top_tables` replaces both;
- a revision that sends only `top_n_tables` leaves the table metrics on if the local `expose_top_tables` had turned them on.

The local file does not change, and its values come back when the overlay is withdrawn. A probe test merges the same way. The agent announces `io.senhub.adopt-aliases/v1` for this rule, on probes and outputs. This is not configurable.

A managed probe that adopts nothing cannot take the name of a local probe (`name_conflict`). If a local probe with its name is written later, the local one runs, the managed one is listed in `inert`, and later revisions that leave it unchanged still apply. A managed probe with `enabled: false` is not started, and the agent does not wait for it. The agent also does not wait for a local probe that a `probe.enabled` operation turns off. Later revisions may keep that operation.

## Adopting a local output (v2)

Adoption lets the server take over an output that is already defined locally. The local file is not modified. Withdrawing the overlay or disabling OpAMP brings the local output back as it was written.

The agent announces `io.senhub.adopt/v2` beside `adopt/v1`. Under it, a server may put `adopts` on an element of `managed_outputs`. The element names the local output and keeps its type. Adoption with `adopt/v1` stays for probes, and an older agent never receives an output adoption.

The agent reports its local outputs in the effective configuration under `senhub.local_outputs`: `status`, `truncated` and `outputs`. Each output has `name`, its key in the `strategies.d` file, which is its type for a local output, plus `type`, `enabled`, `env_defined`, `hash`, masked `params`, `target_params`, `local_secret_params`, `file` and `file_probes`. The hash is its own fingerprint, separate from the probes'. `file_probes` is the number of outputs the file defines. The report is capped at 200 outputs.

The revision merges into the local file. Objects merge key by key at every level, including `signals`, `tls`, and `headers`. Lists and simple values are replaced whole. Omitted values keep their local values, including secrets. An empty object changes nothing. A revision cannot remove a local value. Detach the output to remove one.

A value the revision sends replaces the parameter under all its names, at every level: a managed `org_id` replaces a local `tenant`. The rules below apply under every name. The same value under another name is not a change, and an empty object leaves the local value as it is. An `X-Scope-OrgID` header is not another name of `tenant`: when the local file sets it, the header is the one sent.

What an overlay may change is declared in each output's catalogue entry. Anything else is refused by default:

- `adopt_overridable` parameters cover delivery tuning: cadence, timeouts, batch and buffer sizes, retries and compression. They may change while the output keeps a local secret.
- `destination` parameters cover endpoints at any depth, headers, TLS and verification, protocol and tenant. They may change only when every local secret is replaced by a sealed one. While a local secret is kept, a change to any parameter that is not `adopt_overridable`, including another header, is refused with `adopt_retarget_with_local_secret:<path>`. The path names the kept secret. A value identical to the local one is not a change.
- `inbound` parameters cover the listener of the http output, the Zabbix passive listener and the admin key. These parameters, and those naming a file or directory on the host, stay under the control of the local file. An adoption may repeat the local value. A different value is refused at load (`param_file_only`), and the element is inert. While the adopting element is disabled, they are not checked because nothing listens. The local file is the reference again when the element is enabled.
- A secret is accepted only when sealed (`secret_not_sealed` otherwise). For a header, the refusal names the header, as in `secret_not_sealed:headers.Authorization`. The same rule applies to the headers of a signal.

The agent runs one output per type. A second element of a type already configured, locally or in the overlay, is refused with `output_singleton`. An output element may carry the name of a probe. The two name spaces are separate.

A managed output that adopts nothing and is not detached is refused when it is new or changed and a local output has its name (`name_conflict`) or its type (`output_singleton`). If such a local output is written later, the local one runs. The managed one is not started, sends nothing and is listed in `inert_outputs`. Later revisions that leave it unchanged still apply, and the overlay is kept at restart. It starts again at the first reload after the local file is removed. Two elements of one type in the overlay are always refused.

With `enabled: false`, the output is not instantiated. It opens no connection and replays nothing. Its OTLP disk queue stays on disk. The agent does not replay it while the output is disabled and never wipes it. Items past `*_queue_max_age` are purged when the output starts again, before any replay.

A disabled element is exempt from `allowed_destinations`. An element without `enabled`, or with `enabled: true`, is checked. A parameter marked `local_name` is never compared with the list. At least one output must stay active. A revision that would turn off the last one is reverted with the status `reverted: last_output`.

An adoption that the local files no longer allow at load is not applied. The agent logs `OpAMP managed output not applied: the local configuration does not allow it`. The output is listed in `inert_outputs` of `senhub.overlay.applied`. The existing `inert` list stays for probes.

An adopting element identical to the one in the overlay in force never makes a later revision fail because its local file has changed since. If the file was removed, now holds another type, or points at another destination while it keeps a local secret, the element is inert. The local value is kept, and the rest of the revision applies. A new or changed element is still refused with `adopt_target_missing`, `adopt_type_mismatch` or `adopt_retarget_with_local_secret:<path>`. The path names the kept local secret.

## An agent without an output

### At start

With OpAMP enabled and no output in the configuration (for example when the local file of the only adopted output was removed), the agent starts and logs one warning. No probe runs. Enabled probes are reported `retrying` with "no output is configured". Health is `degraded`, with the reason in `last_error`. `senhub.local_outputs` has an empty `outputs` list.

Without OpAMP, the agent refuses to start. `config check` gives a warning with OpAMP enabled and an error without.

### Bringing an output back

Send a managed output, or put the local file back in `strategies.d/`. No restart is needed, and the probes start.

In this state, a revision that only changes probes is accepted. It takes effect once an output exists. A revision that is refused or fails to apply leaves the agent as it was: connected and without an output.

### While the agent runs

When the file of the last output is removed, the output keeps running. The configuration in force stays. Its adoption is listed in `inert_outputs`, with `adopt_target_missing:<name>` in `inert_reasons`, and it leaves `senhub.local_outputs`. It will not survive a restart.

Until the file is back or the server sends a managed output, every revision that leaves no output is reverted with `reverted: last_output`. This includes a revision that only changes a probe.

To tell the two cases apart, look at the health component `output:<name>`. If it is present, the output still runs. If it is absent, the output is stopped.

## Detaching an adopted element (v2)

Adoption keeps the local file as the base. Detaching goes one step further: the server becomes the only owner of a probe or an output. It sends, in a signed overlay revision, a managed element with the same name and `detach: true`, without `adopts`.

When it applies that revision, the agent renames the local file to `<file>.detached` in the same directory, `probes.d` or `strategies.d`. It never deletes the file, then runs the element from the managed definition alone. The revision is put in force, the file is renamed, and the configuration is reloaded once. If the reload fails or the managed probe does not start, the file is renamed back and the revision is refused.

The rename is written to the state file `element-detach.json` in the agent's state directory before it is done. If the agent stops between the two, it puts the file back at the next start unless the revision went through. A repeated detach of an element already detached changes nothing. A local file written again for a detached probe is never set aside by an unchanged element. It runs, the managed probe is listed in `inert`, and to hand control back to the server, adopt the probe.

The agent announces the capability `io.senhub.element-detach/v1` only when `opamp.remote_actions` lists `detach`. Detach is not in the default list. Without it, a revision carrying `detach: true` is refused with `schema`.

The agent checks these refusals when it applies the revision, even if the server checked first:

- `detach_not_possible:<name>`: the configuration is monolithic, the element is written in `agent.yaml`, it is defined by environment variables, no local element has that name, or the element has another type. It is also returned when an enabled probe carries `detach: true` and is new or changed, while its `.detached` file is gone or cannot be read. Without `detach`, a probe whose `.detached` file is gone is an ordinary managed probe.
- `detach_shared_file:<file>`: the file defines several elements, such as several probes in `probes.d` or several outputs in `strategies.d`. A file set aside always holds exactly one element. Split it first, one element per file, as `agent config migrate` writes them.
- `detach_incomplete:<param>`: an output with `enabled: true` or no `enabled` value, or a probe with `enabled: true`, does not carry every secret of its local file as a sealed fleet secret, `{"secret":"<name>"}`. The refusal names the parameter, for example `detach_incomplete:headers.Authorization`. This applies at detach and whenever the element is enabled or changed, with or without `detach`. Nothing changes on the host. An element detached with `enabled: false` may omit these secrets. An element identical to the one in force always passes.
- `detach_not_writable:<dir>`: the agent cannot create and rename a file in `probes.d` or `strategies.d`, for example on a read-only mount or in a container image. On a host installed from the Debian or RPM package, the service may rename in `/etc/senhub-agent/probes.d`.
- `param_file_only:<name>`: a detached output changes a listening or file-only parameter. See below.
- `detach_already_set_aside:<name>`: a local file for that probe or output runs again and an earlier `.detached` file of the same element still exists. Nothing is renamed. To keep the new file, delete the old `.detached` file and detach again. To go back to the old one, remove the new file and the managed element, then reattach. A reattach alone is refused with `reattach_name_taken` while the new file exists.

An output read by a poller, the HTTP output that PRTG, Nagios or Prometheus read, `mode: pull` in the catalogue, is only detached when the operator confirms on the server that the poller loses it. A managed output with `enabled: false` is not started at all: it opens no connection and is exempt from `allowed_destinations`, detached or not. An OTLP output's disk queue is kept until its maximum age. It is never replayed while the output is disabled and never wiped by the detach.

If the overlay is withdrawn, the element leaves it, or the licence no longer covers its type, the agent does not put the file back by itself. The element stops, and its health component, `probe:<name>` or `output:<name>`, reports `detached_orphan`.

To reattach, the server sends a `reattach` message of the capability, with `kind` set to probe or output and the name. The agent renames `<file>.detached` back and reloads. The local definition runs again. It answers with a report whose `status` is `done` or `refused`, with a `reason`. Refusals are:

- `reattach_not_detached:<name>`: nothing is detached under that name.
- `reattach_conflict:<name>`: the overlay in force still detaches that element, so the server must drop it first. The error also occurs when the set-aside file does not hold exactly that one element, because it is unreadable, has another name or kind, or holds several elements. Nothing is renamed then.
- `reattach_name_taken:<name>`: a local or managed element of that name already runs.
- `not_permitted`: detach is not in `opamp.remote_actions`.

A bare `detach` message is refused. A detach always comes with a signed revision.

In the local report, each entry of `senhub.local_probes` now gives `file`, the file that defines the probe relative to the configuration directory, and `file_probes`, how many probes that file defines. The report has a `detached` list, and `senhub.local_outputs` carries the `detached` list of outputs. Each entry is `{name, type, file, at}`. `file` is the `.detached` file relative to the configuration directory. `at` is the time of the rename by the agent in UTC, RFC 3339, and is left out when unknown, for example for a file renamed by hand. A `.detached` file that cannot be read gives an entry containing only `file` and `reason: "unreadable"`.

No parameter is reported. These fields stay outside the fingerprints of the local probes, so detaching does not change the fingerprint of the others. A file renamed by hand to `.detached` is listed the same way and can be put back with a reattach. The loader does not read `*.detached` files.

### Listening parameters of a detached output

The local file set aside keeps the last word on the listening address, port, admin key, console and host paths of a detached output. The rules are:

- When the output is detached, even disabled, each such parameter the element carries must equal its value in the local file. A disabled element may leave some out. To add one later, remove the element from the overlay, then add it again. A disabled element may also leave out the admin key. If carried, it is sealed.
- Afterwards, changing, adding or removing one of them is refused, whether the output is enabled or not.
- To start the output, or to change anything in an output that runs, the `.detached` file must be readable. The element must carry every such parameter that the file holds, with the same value. Neither may hold an admin key, a console block or another file-only parameter. To use those, reattach the output.
- An element identical to the one in force always passes. An output already running keeps running after a restart even if the `.detached` file was edited or deleted since.
- An element removed from the overlay and added again is new. Another name, or leaving out `detach`, does not avoid the check while the `.detached` file exists.
- If a new file for a detached output is written in `strategies.d`, that file runs and the managed element is inert. The managed element is listed in `inert_outputs`. The agent never sets this file aside on its own. A revision that leaves the element unchanged still applies. To hand control back to the server, adopt the output. The adoption is compared with the new file.

The agent adds an `admin_key` to an HTTP output that has none when it starts. Detach the output while it is disabled. The key need not be sent then. A detached HTTP output whose file holds an admin key is refused with `param_file_only` when enabled. Reattach it to run it.

The refusal is `param_file_only:<name>`, with the name of the element. The agent log gives the parameter. Values are compared as written: a value written with `${env:...}` in the file never equals a literal one.

## Network paths in a managed element (v2)

A probe defined by the fleet server may name a local file. An output may not. See [Adopting a local output (v2)](#adopting-a-local-output-v2). Neither may name a network path.

The agent refuses these values at any depth, including in lists and maps:

- `\\server\share`, including forms with `/` or leading blanks.
- `\\?\UNC\...`, `\\.\UNC\...`, `\??\...`, and any device path not listed below.
- A device path with a `..` segment.
- `file:` with a host other than `localhost`, or a decoded path that starts with two slashes.
- `smb:`, `cifs:`, `nfs:`, `afp:`, `dav:`, and `davs:`.

The network path check accepts ordinary local paths. An output parameter naming a file is still refused with `param_file_only`. The check also accepts `\\?\C:\...` and `\\.\C:\...`.
It accepts `\\.\pipe\<name>`, `\\.\PhysicalDrive<n>`, and `\\?\Volume{<GUID>}`.
It accepts `file:///local/path` and HTTP or HTTPS URLs.

On receipt, a new or changed network path refuses the whole revision with `param_invalid:<path>`.
The error gives the dotted path of the parameter, never its value. A value already held at the same place is not a change.
A value sent under another name of the same parameter counts as a change, for example `tls.ca_cert` for `tls.ca_file` in the `mysql` probe.
The element matches by kind, name, and type in the revision in force. This lets the server still hold, stop, or update the agent.

A revision that turns `detach` on for an element is refused with the same code whether the element is new or was previously managed or adopted, if the element holds a network path, even when the value has not changed. The local file is not touched. If the element was already detached in the revision in force, its unchanged value is kept, the revision is accepted, and the element stays stopped.

In a list, the agent compares each item.

At load, the element that holds the path is not started, even if the value was accepted before.
Other elements run. The element is listed in `inert` or `inert_outputs`.
`inert_reasons` in `senhub.overlay.applied` gives `{kind, name, reason}`. Reasons include `param_invalid:<path>` and `adopt_target_missing:<name>`. The latter means that the local file of an adopted element is gone. The element comes back when the file is restored.
An inert element without an entry was not applied for another reason on this page. One log warning names the element and the parameter.

For adoption, a value already in the local file at the same place is the operator's choice.
The agent accepts it and runs the element. Otherwise, it does not apply the adoption.
The local definition keeps running with its own values. With `enabled: false`, the local element is still stopped.
The local values are compared on receipt as reported and masked. A masked value counts as changed.

The agent checks sealed values once opened, and only for a parameter that names a file.
On receipt, the same secret, version, and target as in the revision in force counts as the same value. The load checks the opened value in every case.

In catalogue v2, `free_text: true` marks a pattern or query. The agent never checks it.
`comma_list: true` marks a value split on commas. The agent checks each item.

The agent announces `io.senhub.managed-paths/v1`. This is not configurable.

The agent does not detect a mapped drive letter, mount point, or link that leads to a remote system.
It does not look inside a MongoDB `uri`, including `tlsCAFile` and `tlsCertificateKeyFile`.
It does not look inside an Oracle `dsn`, including `WALLET` and `TRACE FILE`.
The local file is not concerned by this rule.

## Sealed secrets (v2)

A managed probe often needs a password or a token. The server never sends it in clear: it seals it for your agent.

1. On first start with OpAMP enabled, the agent generates its own key pair: an X25519 key to open sealed values and an Ed25519 key to sign its rotations. The private keys never leave the host. Only the public keys and a proof of possession are sent to the server.
2. The server seals each secret value for the agent's public key and ships it in the signed overlay. A sealed value opens only on this agent, for this tenant, in this revision, and only for the probe and parameter it was sealed for.
3. The agent opens the value and stores it in its secret store under a name reserved for the fleet, `fleet.<name>`. A name has 1 to 64 characters: lowercase letters, digits, `.`, `_` and `-`, starting with a letter or a digit.
4. The managed probe refers to the value as `${secret:fleet.<name>}`. This is the reference the agent resolves when it starts the probe, and the one you see in the applied overlay and in `config show`. The server writes it as `{"secret": "<name>"}` in the overlay; the agent turns it into the reference above. Only a parameter that the catalogue marks as a secret may carry a reference, and only a `fleet.` name is resolved: a managed probe can never read your own secrets, files or environment variables. A sealed reference is possible only for a first-level parameter of a probe. A sealed reference inside a block or a list of a managed probe is refused with `param_invalid:<path>`. This applies to a new or changed probe. A probe test that includes one is refused with the reason `bad_request`.

The value never appears in clear in the agent logs, in `config show --redact`, or in the effective configuration reported to the server. A refused overlay leaves the secret store as it was.

The agent announces the capability `io.senhub.secrets/v1` once it holds its key pair. If no secret backend is writable on the host, it logs `OpAMP sealed secrets unavailable: no writable secret backend`, does not announce the capability, and an overlay that carries a sealed value, a secret reference or a rotation request is refused as `schema`. See [Secret Store](secret-store.md) for the backends.

If a secret cannot be opened, the whole overlay is refused as `secret_unsealable`. It happens when:

- a referenced secret has no sealed value, or a sealed value is used for another probe or parameter than the one it was sealed for;
- the value was sealed for a key the agent does not hold (a reinstalled agent, or a key the agent has already retired);
- a name is outside the alphabet above;
- the value is damaged or sealed for another tenant, agent or revision;
- the secret store refuses the write.

A key rotation requested by the server for a key the agent does not hold is refused the same way, and the agent does not rotate. An overlay that carries neither sealed values nor a rotation request still applies, so a reinstalled agent stays manageable while its new key waits for approval.

### Sealed headers of an output

Each header of an output travels on its own. In a map the catalogue marks `secret_values`, only the names listed in `readable_keys` may stay clear. The comparison ignores case. Today the list contains `X-Scope-OrgID`.

```json
{
  "headers": {
    "Authorization": {"secret": "<name>"},
    "X-Scope-OrgID": "tenant-a"
  }
}
```

Every other header has its own sealed reference. A clear value is refused with `secret_not_sealed:headers.<Name>`. The same rule applies to signal headers under `signals.<signal>.headers`. One reference for the whole map is refused with `param_invalid:headers`.

The value is sealed for the full path of the header, for example `signals.metrics.headers.Authorization`. The name is written as in the revision. A null value, an empty value, or a value with a control character is rejected with `param_invalid:<path>`. Two names that differ only by case in one revision are rejected with `param_invalid:headers`. Nothing changes on the host. Masking in the report uses the same list.

If an output that carries sealed values cannot start with them, the revision is put back. It is refused with `start_failed:<output>`.

## Key rotation

The agent changes its key pair by itself:

- automatically every 90 days, counted from the creation of the current pair;
- when the server asks for it in a revision.

You can also ask for a rotation on the host, for example after a suspected leak:

```bash
senhub-agent opamp rotate-keys
```

The command writes a request in the state directory. The running agent takes it within the hour and publishes the new public keys. It prints `Key rotation requested; the agent rotates within the hour and publishes the new keys to the management server.`

Only one rotation runs at a time. While a rotation waits for the server, a new request (from the period, the server or the command) is logged and ignored. A server request applies once per revision: replaying the same revision after a restart does not rotate again.

There is no service gap. After a rotation, the agent keeps the previous private key next to the new one and opens sealed values made for either. It deletes the previous key only when the server acknowledges the new one, by sending a revision that names the new key as the one the values are sealed for. A restart before that keeps both keys.

An agent that is reinstalled and has lost its keys generates a new pair that the server cannot link to the old one. The server does not trust it: it keeps sealing nothing for the new key, raises an alert, and waits for an administrator to approve the new key. Compare the fingerprint below with the one the server shows before approving.

## Showing the agent key

```bash
senhub-agent opamp key
```

Normal case:

```text
key_id:      <key id>
fingerprint: <64 hex characters>
pending:     no
```

After a rotation the server has not acknowledged yet:

```text
key_id:      <new key id>
fingerprint: <new fingerprint>
pending:     yes, rotation waiting for the management server
previous_key_id:      <old key id>
previous_fingerprint: <old fingerprint>
```

Before the agent has created a key, the command prints `no OpAMP key yet` and exits with code 1. It also exits with 1 when the state directory is unknown or the key file is unreadable.

The fingerprint is the lowercase hex SHA-256 of the X25519 public key followed by the Ed25519 public key: 64 characters. To re-approve a key that changed without proof, compare this value with the key the server shows as waiting for approval, and approve only if they are identical.

The agent also logs the key at each start and after a rotation, at INFO level: `OpAMP agent key`, with the fields `key_id` and `fingerprint`.

## Licence delivered by the server

With `opamp.license_from_server: true`, the agent announces the `io.senhub.license/v1` capability and accepts two messages from the server, independently of the overlay: an agent that does not accept the overlay still receives its licence.

- **A licence.** The agent checks it completely before writing anything: the signature, the tier, the binding to this agent (a licence bound to another agent's key or `service.instance.id` is refused), the expiry beyond the grace period, and the revocation list it holds. A valid licence is written to `license.jwt` next to `agent.yaml` and takes effect without a restart. A licence identical to the one in force is accepted without writing anything.
- **A signed revocation list.** Its signature and its type are checked, and a list whose version is not newer than the one held is refused, so an old list cannot be sent again to lift a revocation. It is written to `license.revocations.jwt` next to `license.jwt`. When the licence in force is listed, the agent drops to the Core offer at once, without grace, stops the paid probes that were running, and logs it.

The agent answers each message with `applied` or `failed` and a reason: `signature`, `schema`, `tier`, `binding`, `expired`, `revoked`, `wrong_type`, `stale`, `write`, or `disabled` when `license_from_server` is off. Its description carries `senhub.license.source` (`server` or `local`), `senhub.license.state` (`valid`, `grace`, `expired`, `revoked`, `invalid` or `none`) and, when a list is held, `senhub.license.revocations.version`.

Without `license_from_server`, the agent ignores what the server sends and keeps its local licence. A site without any outbound flow uses the same files: `license activate` for the licence and `license revocations import` for the list (see [CLI](cli.md#license)).

## Health reported to the server

The agent reports one health component per probe, `probe:<name>`, and one per output, `output:<name>`. A component is healthy when it runs; its status says more:

| Status | Healthy | Meaning |
|---|---|---|
| `running` | yes | The probe runs and its last check, if it makes one, passed. |
| `target_down` | yes | The probe runs, but the last check it published found its target failing. `last_error` gives the failure class: `target_down`, `timeout`, `auth_denied`, `tls_error`, `config_error`, `protocol_error` or `permission_denied`, followed by `(N checks failing)` when several targets fail. |
| `starting` | yes | The probe has not completed its first collection yet. |
| `disabled` | yes | The probe is disabled in the configuration. |
| `failed` | no | The probe runs but its last collection failed; `last_error` gives the error. |
| `retrying` | no | The probe could not start and the agent retries it; `last_error` gives the reason. |
| `detached_orphan` | no | The element stopped because the overlay was withdrawn, the element left it, or the licence no longer covers its type. The local file is not restored automatically. |

Each component also carries the time of its last success, as a child entry:

- under `probe:<name>`, `last_collection` is the last time the probe delivered points, with the status `collected`, or `received` for a probe whose data arrives as events rather than by polling;
- under `output:<name>`, `last_sent` is the last time the output delivered a batch. It appears once the output has delivered one, and is counted by `senhub.agent.export.sent`.

When only these times change, the agent sends its health at most every five minutes, so a fleet of agents adds one message per agent every five minutes, not one per collection.

A target that is down does not make the probe unhealthy: the agent still runs it and reports the outage as data (`up = 0`, `senhub.probe.check.result`). `target_down` comes from probes that publish `senhub.probe.check.result`: active checks, databases, brokers and application probes. An output is `running`, `degraded` while its exports fail, or `failed` when it could not start.

Each output is a component `output:<name>`. A singleton output named other than its type also answers under `output:<type>` for one transition version. A disabled output has status `disabled` and stays healthy. An output with a disk queue (OTLP) has a child `queued`. Its status is the number of items waiting, as text. Its status time is when the oldest item was queued.

## Restart requested by the server

The agent announces `AcceptsRestartCommand` when `opamp.remote_actions` permits `restart`, which it does by default. Without `restart` in the list, the capability is not announced, and a restart command that arrives anyway is refused with the reason `not permitted by opamp.remote_actions`. When a server sends the restart command, the agent stops as a service stop would and exits, and the service manager starts it again: systemd through the unit's `Restart=always` on Linux, the service recovery action on Windows, which the agent sets at every start. The server sees the success when the agent reconnects with a new start time.

The agent refuses the command, and keeps running, when:

- `restart` is not in `opamp.remote_actions`;
- it started less than five minutes ago: the command carries no signature, so this bounds how often a server can restart it;
- nothing would start it again: it runs in a terminal, in a container without systemd, or as a Windows service without a restart recovery action;
- the command came on a connection that has since ended (it is then ignored, not refused).

A refusal is reported in the health, as a component `command:restart` with `healthy: false`, the status `refused` and the reason in `last_error`, until the next command. It is also logged at WARN.

## Diagnostics report

A server can ask for a diagnostics report through the custom capability `io.senhub.diagnostics/v1`. It needs no licence beyond the one OpAMP requires. The report has six sections: `health`, `status`, `doctor`, `runtime`, `effective_config` and `log_tail`, the end of the agent's log (200 lines by default, with an optional minimum level). The server may ask for some of them only.

- Secrets are masked in every section.
- A section that cannot be read is listed in `refused` with its reason, and the others are still sent.
- The report is built in at most 20 seconds and kept under 256 KiB. When it is larger, sections are left out in this order: `log_tail`, `effective_config`, `runtime`, `doctor`, `status`, `health` last, and the report is marked `truncated`.
- Requests closer than ten seconds apart are refused (`rate_limited`); a repeated `request_id` returns the report already built.
- On Windows, `log_tail` reads the agent's log file only, not the event log.

The agent announces the capability when `opamp.remote_actions` permits `diagnostics`, which it does by default. Without `diagnostics` in the list, the capability is not announced. A request that arrives anyway gets no answer, and nothing runs.

### Sample of what the agent sends (v2)

The agent also announces `io.senhub.diagnostics/v2`, adding `sample`: the last points each probe handed to the outputs, letting the fleet server show what the agent sends without a time-series database.

- A `sample` request requires v2; v1 refuses it as an unknown section (`bad_request`). The report uses the request's capability.
- Memory only: the last 50 points per probe, at most 10 per metric name, after unit corrections and configured tags, just before output. Nothing reaches disk; restart starts empty and stopped probes' points are dropped. Answering starts no collection.
- `sample_probe` selects one probe, or all if omitted; `sample_points` selects 1 to 50 points per probe, default 20. Either field without `sample` is refused.
- Each point contains `metric` (the agent's name), `otel_name` (its OpenTelemetry name when defined), `attributes`, `value`, `unit`, `ts`, and `outputs` (routing destinations). Routing is not delivery proof; `health` keeps each output's last delivery as `last_sent`.
- Private tags are omitted; secret-like attribute names become `***`, and credentials in URL user info, query tokens, and `password=` pairs are masked. Values are cut at 1 KiB; report masking also applies.
- Over 256 KiB, halve points per probe until the report fits, then remove probes. The section and report are marked `truncated`. Omission order places `sample` after `doctor` and before `status` and `health`.
- `sample` requires `diagnostics` in `opamp.remote_actions`; without it, neither capability is announced and sample requests get no answer, and nothing runs.

## Probe test

A fleet server can ask the agent to test a probe definition before sending it through the custom capability `io.senhub.probe-test/v1`. The agent runs one collection of the probe and returns what came out.

The request is a compact JWS signed with EdDSA. It is signed with the same key as the overlay revisions. Its header type is `senhub-probe-test+jwt`. The agent verifies it with its pinned overlay keys. These are the current key and, during a rotation, the next key. The agent also checks that the request names this agent by instance uid and, once the agent has applied a verified overlay revision, the tenant of that revision. It checks that the request has not expired. Clock skew of up to 60 seconds is allowed. A request lives at most its deadline plus 60 seconds. An unsigned request is refused.

The definition is either a complete managed probe or a local probe with a few parameters changed. Changed parameters are merged key by key, as in an adoption.

- The probe is built apart from the running probes. It is not scheduled, nothing is sent to any output, no entity is created, and health and self-metrics are unchanged. A running probe with the same name continues unchanged.
- Nothing is written on disk. A secret needed by the definition arrives sealed for this test only: kind `test`, the request id as name, revision 0 and version 0. The agent opens it in memory and masks it in its own logs while the test runs. It forgets it when the test ends. The secret is never written to the secret store.
- The agent runs one collection within the deadline given by the server. The deadline is at most 30 seconds. Only one test runs at a time, and a request that arrives during a test is refused with `busy`. A request id seen again with the same definition returns the report already built. The test does not run again. The same request id with another definition is refused with `replayed`. Request ids are remembered in memory, at most 256. The report is kept for 10 minutes.
- The report contains the status (`ok`, `failed`, `timeout`, `refused`), the duration, the probe's error, the number of points, and a sample of at most 20 points. Each sample point has a name, attributes, value, unit and time. The error and sample are masked as in the diagnostics report. They are also masked with the secret values of the probe that ran. Opened secrets are masked in plain, base64 and URL-escaped forms. These values stay masked in the agent's own log until the collection has fully finished. The report is kept under 256 KiB.

What a test may change is declared in each probe's catalogue entry. It is refused by default. A test that starts from a local probe may change only the parameters the probe declares test-overridable (filters, include and exclude lists, timeouts, metric selections), plus its secrets sent sealed. Anything else is refused with `param_not_overridable`. A test never runs with a secret it did not receive sealed. When the test starts from a local probe, every secret of that probe must be sent sealed in the request. This includes secrets from the local file and secrets supplied by the applied overlay. Otherwise, the request is refused with `retarget_local_secret`. A test that changes the target of a local probe also follows the adoption rule and is refused with `retarget_local_secret`.

A complete definition is checked against the parameters the probe declares, at every depth, including blocks and lists. A key the probe does not declare is refused with `bad_request`. A parameter that names a file, a directory, a socket or a program on the host is refused at any depth, whatever the spelling of the parameter. This includes a certificate, a CA bundle, a key, a kubeconfig and a socket path. A network path is refused wherever it appears in the definition. This includes a Windows UNC path (`\\server\share`) with either separator, and an `smb:` or `file:` address. The other cases are refused with `param_not_overridable`. From a local probe, a change inside a block follows the same rule and may not change a destination. A probe whose catalogue entry says it can authenticate with credentials of the host (a service-account token, a local socket, integrated authentication, a password file or environment read by its client library) cannot be tested from a complete definition. The request is refused with `ambient_credentials`. Such a probe can still be tested from its local probe, changing only test-overridable parameters.

Only probe types whose catalogue entry is `testable` can be tested. These are probes that query a target: HTTP, TCP, ping, DNS, NTP, databases, brokers, web servers, and application and container APIs. A probe that runs a command, listens on a port, keeps a read position on disk, or measures a difference between two cycles is not testable.

The agent announces the capability when `opamp.remote_actions` permits `probe_test`, which it does by default, and the signed overlay is enabled.

A refused test returns one of exactly these 14 reasons, the closed list agreed with the fleet server:

| Reason | Meaning |
|---|---|
| `unsigned` | The request is not signed. |
| `bad_signature` | The signature, key, header or payload type is invalid. |
| `expired` | The request has expired. |
| `wrong_agent` | The request names another agent or another tenant. |
| `replayed` | The request id was already used with another definition. |
| `retarget_local_secret` | A secret of a local probe would be used without being sent sealed, or a local secret would follow a changed target. |
| `param_not_overridable` | The definition contains a declared parameter a test may not change, a parameter that names a host file, directory, socket or program, or a network path. A local probe change inside a block follows the same rule and may not change a destination. |
| `ambient_credentials` | The probe can authenticate with host credentials and the test is a complete definition. |
| `type_not_licensed` | Reserved. No testable type needs a licence today. |
| `unknown_type` | The agent has no probe of that type. |
| `not_testable` | The type cannot be tested here (not testable, not supported by this build or this operating system). |
| `busy` | Another test is running. |
| `not_permitted` | The type is outside `opamp.overlay.managed_probe_types`, or the local probe is disabled or defined by environment variables. |
| `bad_request` | The request cannot be used (unreadable, wrong parameters, a sealed secret that does not open, a name already taken locally). |

`timeout` and `failed` are statuses of a test that ran, not refusal reasons.

## Debug logs for a limited time

The custom capability `io.senhub.debug-window/v1` lets a server ask the agent to log at debug level for up to 30 minutes. The window can cover the whole agent or only some probe types. The agent restores its levels on its own when the time is up. The window does not create any file on disk.

- **Duration:** The request gives minutes. The agent caps the duration at 30 minutes, whatever the server asks, and refuses less than one minute.
- **Scope:** An empty probe type list covers every module of the agent, except those listed under **Modules never raised** below. A list such as `mysql`, `postgresql` raises only the log modules of those types, such as `probe.mysql` and `probe.mysql.*`. Two probes of the same type share their log module, so the window covers every probe of a listed type. A type the agent does not know, or one of the probe types above, is refused.
- **Replace and close:** A new request while a window is open replaces it, with a new scope and a new end at most 30 minutes from now. The server can close the window early. A request repeated with the same `request_id` returns the same answer and does not move the end.
- **Above the level in force:** The window sits above the configured level and above a `log.level` set by an overlay. When it ends, the agent returns to the level in force at that moment.
- **Modules never raised:** A window never raises the modules whose debug lines carry raw external content or secret material that log masking cannot recognise: `configuration`, `opamp`, `extension`, `server`, `data_store`, `transformer`, every output (`strategy.*`), and the probe types `exec`, `syslog`, `event`, `otlp_receiver`, `filetail`, `linux_logs`, `windows_eventlog`, `kubernetes_logs`, `snmp_trap`, `azure_container_apps`, `azure_container_app_jobs`, `citrix`, `netscaler` and `redfish`. Every other line is masked as at any other level.
- **When it ends:** The window ends when the requested time expires, when the server closes it, when OpAMP is turned off or unlicensed, or when its block becomes invalid. It also ends when `debug_window` leaves `opamp.remote_actions`, and when the agent stops. A restart always starts at the normal level. The end does not depend on the server. An agent that loses its server still closes the window on time.

Debug lines go to the agent log file and, under systemd, to the journal. They do not go through the outputs. The server reads them with a diagnostics report using `log_tail` with minimum level `debug`. The log file rotates at 10 MB with 5 archives. Thirty minutes do not fill the disk, but on a busy agent they can push the oldest archive out.

While a window is open:

- **Health:** The `debug_window` component is healthy, with status `active` and the opening time as its start time. It has two children: `debug_until`, whose time is the end of the window, and `scope`, with status `agent` or `probe_types:` followed by the comma-separated types. The component disappears when the window ends.
- **Doctor and status:** `senhub-agent doctor` adds `debug logs until <time> (<scope>)` to the OpAMP line. `senhub-agent status --json` carries `debug_window_until` and `debug_window_scope` under the OpAMP extension.
- **Logs:** The agent logs the opening and end at WARN, with `event` set to `agent.debug_window.open` or `agent.debug_window.close`. Close events include the reason: `request`, `expired`, `not_permitted`, `opamp_off` or `shutdown`.

The server sends a request as a message of type `request`; a message of type `stop` always closes the window, whatever its content. A request to open a window for 15 minutes on MySQL probes, and a request to close it (sent as a `request` with `action: close`, or as a `stop`):

```json
{"request_id": "01JF8K2", "action": "open", "minutes": 15, "probe_types": ["mysql"]}
{"request_id": "01JF8K3", "action": "close"}
```

The answer to the open request:

```json
{"request_id": "01JF8K2", "schema": "senhub.debug-window.report/v1", "agent_version": "0.7.5", "generated_at": "2026-12-22T10:00:00Z", "status": "active", "until": "2026-12-22T10:15:00Z", "minutes": 15, "probe_types": ["mysql"]}
```

When `action` is absent, it defaults to `open`. A refusal carries `error` with a code: `bad_request` for an unreadable request, a duration below one minute, or an invalid, unknown or excluded probe type; `not_permitted`; `unsupported`; or `failed`. The capability is announced when `opamp.remote_actions` permits `debug_window`, which it does by default. Otherwise it is not announced, and a request that arrives anyway gets no answer, and nothing runs.

## State and persistence

The applied overlay and its replay floor are stored in the agent's state directory: `/var/lib/senhub-agent` on Linux, `%ProgramData%\SenHub` on Windows, or `$SENHUB_STATE_DIR`. An agent run outside its service as a non-root user must set `SENHUB_STATE_DIR` to a writable directory, or the overlay is not persisted.

The key pair, with the previous key while a rotation waits for the server, is kept in the agent's secret store, never in the state directory. The state directory holds only `opamp-key.json`, which carries public information (key id and fingerprint) and is what `senhub-agent opamp key` reads, and the rotation request written by `opamp rotate-keys`. An agent that loses its secret store generates a new key pair, which an administrator must approve again on the server.

## Status and troubleshooting

`senhub-agent status` and `senhub-agent doctor` show whether OpAMP is enabled and connected, and the reason when it is not, including an invalid `opamp` block. The first connection failure is logged at WARN; later ones are logged at DEBUG. Remote configuration status values are `APPLYING`, `APPLIED`, and `FAILED` with `rejected: <code>` or `reverted: start_failed:<probe>`.

| Refusal code | Meaning |
|---|---|
| `schema` | The overlay does not match the expected schema. |
| `hash` | The overlay hash does not match its content. |
| `signature` | The ed25519 signature is missing or does not verify, or the envelope's `key_id` differs from the signature's. |
| `unknown_key` | The signature names a key that is not pinned. |
| `tenant` | The overlay names another tenant. |
| `agent` | The overlay names another agent. |
| `target_missing:<probe>` | The overlay targets a probe that does not exist locally. |
| `target_disabled_locally:<probe>` | The overlay targets, or adopts, a probe disabled in the local file. |
| `duplicate_target` | The overlay targets the same probe twice. |
| `bounds:<op>` | A value is outside the allowed bounds. |
| `op_not_allowed:<op>` | The operation is not allowed in this overlay version. |
| `not_licensed:<probe>` | The change enables a probe the licence does not cover. |
| `revision (applied N)` | The revision is not above the last one applied (N), in v1 or v2. |
| `adopt_target_missing:<probe>` | The overlay adopts a probe or output that does not exist in the local file (v2). |
| `adopt_type_mismatch:<probe>` | The adopting probe or output has a different type from the local one (v2). |
| `adopt_env_defined:<probe>` | The local probe is defined by environment variables and cannot be adopted (v2). |
| `adopt_retarget_with_local_secret:<probe>` | The adoption changes the target of a probe that holds a local secret the overlay does not replace (v2). |
| `output_singleton` | A new or changed output of a type already configured locally is refused. Two outputs of one type in the overlay are also refused (v2). |
| `param_file_only` | An adopting or managed output sets a parameter only the local file may change: it is inert (v2). `param_file_only:<output>` refuses the revision for a detached output. See [Listening parameters of a detached output](#listening-parameters-of-a-detached-output). |
| `detach_already_set_aside:<name>` | A local file for that probe or output runs again and an earlier `.detached` file still exists. See [Detaching an adopted element (v2)](#detaching-an-adopted-element-v2). |
| `secret_not_sealed` | The core refuses an unsealed secret at load; the element is then inert (v2). `secret_not_sealed:<path>` refuses the revision for a header sent in clear. |
| `adopt_retarget_with_local_secret:<path>` | An output adoption changes a parameter that is not `adopt_overridable` while the local output keeps a secret the overlay does not replace. A probe adoption's block leaves out a local secret. The path names the kept secret (v2). |
| `name_conflict` | A new or changed managed probe or output with the name of a local one is refused (v2). |
| `param_invalid` | A managed probe or output has a type absent from the catalogue, an unknown parameter or a parameter of the wrong type (v2). It also refuses one reference for a whole header map, duplicate header names that differ only by case, an empty header value, a control character, or a sealed reference inside a probe block or list. The code carries the path, as in `param_invalid:headers` or `param_invalid:<path>` (v2). |
| `param_invalid:<path>` | A network path in a managed element refuses the revision, or leaves the element inert at load. See [Network paths in a managed element (v2)](#network-paths-in-a-managed-element-v2). |
| `last_output` | A revision that would turn off the last active output is reverted. At least one output must stay active (v2). |
| `type_not_licensed` | A managed probe has a type the licence does not cover (v2). |
| `destination_not_allowed` | A managed output sends to a host outside the signed `allowed_destinations` (v2). |
| `package_invalid` | The `package` block is malformed (v2). |
| `secret_unsealable` | A sealed value cannot be matched to its reference or opened with the agent's keys (v2). See [Sealed secrets](#sealed-secrets-v2). |

This version does not announce packages to the server, so an envelope that carries a `package` block is refused as `schema` before these checks. The same applies to a `sealed` block or a secret reference when the agent has no key pair yet.
