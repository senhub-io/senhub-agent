<img src="../../assets/probe-logos/ping-gateway.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! warning
    **License: Enterprise**: requires an Enterprise license.

# Ping Gateway

The `ping_gateway` probe measures ICMP round-trip time and packet loss to
the host's default gateway.

## Quick start

```yaml
# probes.d/10-ping_gateway.yaml: each file under probes.d/ is a YAML array of probes
- name: ping_gateway
  type: ping_gateway
```

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:dd2a0f2c05073adc38cce52fb2d11a461b2297f0d0652d97e6be8a176cf2decf -->

This probe reads no parameters. It collects every 30 seconds, a cadence fixed in the code.

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.probe.icmp.duration_seconds` | ms | Average round-trip time to the default network gateway |
| `senhub.probe.icmp.packet_loss_ratio` | % | Percentage of ICMP packets lost to the default gateway |

## Operational notes

- One instance runs per host. The target is the default gateway read from the routing table, not a configured address.
- Durations are measured in milliseconds, the unit shown in the tables and in PRTG. The OTLP, Prometheus and Zabbix outputs carry them in seconds, under the `_seconds` metric name.
- `packet_loss_ratio` is shown in percent in the tables and in PRTG. The OTLP, Prometheus and Zabbix outputs carry it as a ratio from 0 to 1.
- The probe runs the system `ping` command. On Linux, the packaged service runs as the `senhub` user with every capability dropped and `NoNewPrivileges` set, which can stop `ping` from opening its socket. If the probe fails to start, uncomment the CAP_NET_RAW lines of the systemd unit.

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
| `senhub.probe.icmp.duration_seconds` | `averageLatency` | Gateway Average Latency | ms | Average round-trip time to the default network gateway |
| `senhub.probe.icmp.packet_loss_ratio` | `packetLoss` | Gateway Packet Loss | % | Percentage of ICMP packets lost to the default gateway |

<!-- schema:metrics:end -->
