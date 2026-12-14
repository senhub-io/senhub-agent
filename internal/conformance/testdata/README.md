# Telemetry contract conformance cases

These cases describe what the agent's OTLP output must look like for a given probe input. They are
fixtures: no network access is needed. Each case feeds recorded probe measurements (or, for
negative cases, an already formed OTLP output) to the checker and states the expected result.

The rules follow the OpenTelemetry semantic conventions v1.45.0, the OpenTelemetry log data model,
the metrics SDK cardinality limits, and the entity events specification (at Development status
upstream).

Scope of the suite: telemetry produced by the agent's own probes. Telemetry the agent relays
(OTLP receiver, Prometheus scraping) keeps its sender's resource, scope and attributes and is not
checked here.

## Rules

| Rule | Summary |
|---|---|
| `identity` | The resource identifies the observed object; the instrumentation scope identifies the probe. Identity never appears as a point attribute. Metrics, logs, traces and entity events of the same object carry the same identity values. |
| `probe` | One instrumentation scope per probe type, `senhub.probe.<type>`, with the agent version. Every point carries `senhub.probe.name`, the configured probe instance name, since one probe type can be configured several times on a host. |
| `service-name` | Everything the agent produces carries `service.name = senhub-agent` and a stable `service.instance.id`. No value containing `unknown`. |
| `tracked-target` | A remote target followed over time (SNMP device, Modbus PLC) gets its own resource. Its id uses the fallback order `serial:<IANA enterprise number>:<chassis serial>` > `mac:<chassis MAC>` > `engine:<snmpEngineID>` > `name:<sysName or configured name>` > `mgmt:<management address>`. The id is sticky: it neither drops on one incomplete poll nor rises when a higher rank becomes readable. The address used to reach it goes in `server.address` and `server.port`. |
| `contact-point` | A plain endpoint (HTTP check, port check, DNS lookup) stays a point attribute, `server.address` and `server.port`, on the agent resource. |
| `remote-syslog` | A syslog message from another machine gets the sender's resource: `host.name` from the HOSTNAME field, no `host.id`, source IP in `client.address`, no entity event. |
| `forbidden` | Never as OTLP point attributes: `host`, `hostname`, `os`, `platform`, `instance`, `probe_name`, `probe_type`, `peer.host.name`, `device.address`, any `host.*` or `service.*`, any attribute outside the conventions that is not prefixed `senhub.`, and unbounded values on metrics. |
| `log-severity` | Severity is structured: `severity_number` and `severity_text`. A structured message (logfmt, JSON, klog) wins over the transport priority (journald PRIORITY, syslog header); otherwise the transport priority applies. A level is never guessed from free text: `severity_number` stays 0. Syslog mapping: 0-2 to 21, 3 to 17, 4 to 13, 5-6 to 9, 7 to 5. |
| `entities` | Entity events go to the entities output only. A host entity is identified by `entity.id = {host.id}`, equal to the `host.id` of the metrics and logs resource. |
| `cardinality` | Each probe has a series budget per metric and per agent (default 2000). Over budget, excess points are aggregated into one series carrying only the boolean attribute `otel.metric.overflow = true`, and the overflow is counted and reported. |
| `naming` | OTLP uses dotted names. Underscore conversion only happens in the Prometheus output. |

`host.id` is the SMBIOS UUID on Linux, the `MachineGuid` on Windows, the instance id in the cloud,
always written as a lowercase UUID with hyphens. `host.name` is the FQDN when the host has one,
otherwise the short name; lowercase, no trailing dot, never an invented suffix or an IP address.
Name-based joins compare both sides lowercased, without a trailing dot, and reduced to the short
name as soon as one side is short. `localhost`, `localhost.localdomain` and IP addresses are not
names and are never compared.

## Checks applied to every active case

- **T0.** A UUID-shaped `host.id` is lowercase with hyphens (8-4-4-4-12).
- **T1.** Every resource has `service.name`, `service.instance.id` and `host.name`, and `host.id`
  unless the case lists it under `absent` (`remote-syslog`).
- **T2.** `service.name` does not contain `unknown`, in any case.
- **T3.** The scope name matches `^senhub\.probe\.[a-z0-9_]+$` and has a non-empty version.
- **T4.** No point attribute is named `host`, `hostname`, `os`, `platform`, `instance`,
  `peer.host.name` or `device.address`.
- **T5.** No point attribute starts with `host.` or `service.`.
- **T6.** Every point attribute is in the semantic conventions registry (a frozen list shipped
  with the checker), prefixed `senhub.`, or `otel.metric.overflow`.
- **T8.** Every point carries `senhub.probe.name`, and no point carries `probe_name` or
  `probe_type` (the suite runs with the legacy option off).
- **T7.** No OTLP attribute name uses an underscore in place of a known dot (`host_name`,
  `service_name`).

## Case format

```yaml
id: ID-001
title: short sentence
rule: identity
input:            # probe facts and measurements, in the agent's internal vocabulary
  host: {...}
  config: {...}
  measurements: [{probe, metric, value, tags}]
expected:
  resource: {equals: {}, present: [], absent: []}
  scope: {name: ..., version_present: true}
  points: {equals: {}, present: [], absent: []}   # applies to every point of the case
verdict: conforming      # or: rejected (negative case; `violates` names the rule)
```

Negative cases (`08-negative.yaml`) use `injected_output` instead of `input`: the checker must
reject them. They prove that the suite fails when a probe breaks a rule.

The PRTG and Nagios outputs keep their own tags and are covered by the existing golden tests,
not by this suite.
