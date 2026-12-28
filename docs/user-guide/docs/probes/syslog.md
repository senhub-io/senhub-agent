<img src="../../assets/probe-logos/syslog.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Core** — part of the universal collection (moved from Enterprise in 0.2.2).

# Syslog

The `syslog` probe runs a Syslog server that receives messages from network devices, servers, applications and infrastructure components over UDP or TCP (RFC 3164 and RFC 5424). Received messages are emitted as events. The probe supports multiple instances, one per listener.

## Quick start

```yaml
# probes.d/10-syslog.yaml: each file under probes.d/ is a YAML array of probes
- name: syslog
  type: syslog
  port: 5514
```

This listens on `127.0.0.1:5514` over UDP. A port above 1024 needs no privilege; the default 514 does (see below). To receive from other hosts, set `bind_address`, then point each sender at the agent, for example with rsyslog:

```
# /etc/rsyslog.d/senhub.conf: @ for UDP, @@ for TCP
*.* @agent-host:5514
```

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:54ce1c720fc663806d6432688a679d4f207229fc6f569d8847c3c4910c54cb27 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `port` | In practice | `514` | Port to listen on; 514 needs root or CAP_NET_BIND_SERVICE |
| `protocol` | In practice | `udp` | Transport the listener accepts. One of `udp`, `tcp` |
| `bind_address` | In practice | `127.0.0.1` | Interface address to listen on; loopback when empty, so remote senders need 0.0.0.0 or an interface address. Example: `0.0.0.0` |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.syslog.records_emitted` | # | Cumulative count of syslog messages relayed to the log rail |
| `syslog_event` | # | Syslog message severity level (RFC 3164), per facility |

## Operational notes

- Multiple instances are supported: one instance per listener.
- Port 514, the default, requires CAP_NET_BIND_SERVICE. On Linux the packaged service runs as the `senhub` user with every capability dropped, so binding 514 fails unless you add a systemd override that grants it (the commented `CAP_NET_BIND_SERVICE` lines of the unit). A port above 1024 avoids this.
- If `bind_address` names an address that does not exist yet at boot (assigned by DHCP, for example), the probe is shown as failed and started again on a timer; once the address appears it starts and logs `Probe started after a failed start`. Messages sent before then are lost. Binding to `0.0.0.0` and filtering with a host firewall avoids the dependency.
- A message without a `<PRI>` still yields its timestamp, hostname and tag. It carries no facility or priority, and its severity is 5 (notice), unless the body is a CEF record, whose header then sets the severity.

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
| `senhub.syslog.records_emitted` | `senhub.syslog.records_emitted` | Syslog Records Emitted | # | Cumulative count of syslog messages this probe has relayed to the log rail |
| - | `syslog_event` | Syslog {facility_name} Severity | # | Syslog message severity level (RFC 3164) |

<!-- schema:metrics:end -->
