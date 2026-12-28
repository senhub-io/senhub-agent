<img src="../../assets/probe-logos/ping-webapp.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! warning
    **License: Enterprise**: requires an Enterprise license.

# Ping Web App

The `ping_webapp` probe resolves the hostname of a web application URL and measures ICMP latency and packet loss to the resulting IP address. One probe instance watches one URL.

## Quick start

```yaml
# probes.d/10-ping_webapp.yaml: each file under probes.d/ is a YAML array of probes
- name: ping-webapp
  type: ping_webapp
  url: https://app.example.com
```

By default the probe collects every 30 seconds.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:eb522779780a196332d9ce760a1d4aa72329a53b6b37e6d98607976a87d671a1 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `url` | Yes | - | HTTP or HTTPS URL; only its hostname is resolved and pinged. Example: `https://app.example.com` |
| `instance_name` | No | - | Stable identity of the watched application; empty publishes no entity |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.probe.icmp.duration_seconds` | ms | Average round-trip time to the web application endpoint |
| `senhub.probe.icmp.packet_loss_ratio` | % | Percentage of ICMP packets lost to the web application endpoint |

## Operational notes

- The probe is multi-instance: declare one instance per URL to watch several web applications.
- The path and port of `url` play no part, since only its hostname is resolved and pinged.
- Set `instance_name` to give the watched application a stable identity; when empty, the probe publishes no entity.
- The probe type in `probes.d` files is `ping_webapp`, distinct from `load_webapp`, which measures HTTP load time instead of ICMP.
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
| `senhub.probe.icmp.duration_seconds` | `averageLatency` | Average Latency ({url}) | ms | Average round-trip time to the web application endpoint |
| `senhub.probe.icmp.packet_loss_ratio` | `packetLoss` | Packet Loss ({url}) | % | Percentage of ICMP packets lost to the web application endpoint |

<!-- schema:metrics:end -->
