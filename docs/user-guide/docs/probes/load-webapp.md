<img src="../../assets/probe-logos/load-webapp.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! warning
    **License: Enterprise**: requires an Enterprise license.

# Load Web App

The `load_webapp` probe fetches one HTTP or HTTPS URL with a GET and reports the timing of each phase of the request: DNS resolution, TCP connection, TLS handshake, time to first byte and total load time. One probe instance watches one URL.

## Quick start

```yaml
# probes.d/10-load_webapp.yaml: each file under probes.d/ is a YAML array of probes
- name: load_webapp
  type: load_webapp
  url: https://app.example.com/health
```

By default the probe waits up to 30 seconds for the whole request and counts a status outside 200-399 as a failure.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:a553847c3d2684ee5a688c46d19aa8e953b5ca7d32184a6e2b258d9a178b2719 -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `url` | Yes | - | HTTP or HTTPS URL fetched with a GET; a status outside 200-399 counts as a failure. Example: `https://app.example.com/health` |
| `timeout` | No | `30s` | Whole-request timeout, between 1s and 300s |
| `instance_name` | No | - | Stable identity of the watched application; empty publishes no entity |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.probe.http.duration_seconds` (`dnstime`) | ms | Time to resolve the web application's domain name via DNS |
| `senhub.probe.http.duration_seconds` (`connecttime`) | ms | Time to establish the TCP connection to the web server |
| `senhub.probe.http.duration_seconds` (`tlstime`) | ms | Time to complete the TLS/SSL handshake with the web server |
| `senhub.probe.http.duration_seconds` (`ttfb`) | ms | Time from request sent to first byte of response received |
| `senhub.probe.http.duration_seconds` (`total_time`) | ms | Total time from request initiation to full response received |

## Operational notes

- The probe is multi-instance: declare one instance per URL.
- When `instance_name` is empty, the probe publishes no entity on the topology graph.
- All phases share the OTel metric `senhub.probe.http.duration_seconds` and are told apart by their names (`dnstime`, `connecttime`, `tlstime`, `ttfb`, `total_time`).
- Durations are measured in milliseconds, the unit shown in the tables and in PRTG. The OTLP, Prometheus and Zabbix outputs carry them in seconds, under the `_seconds` metric name.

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
| `senhub.probe.http.duration_seconds` | `dnstime` | DNS Resolution Time ({url}) | ms | Time to resolve the web application's domain name via DNS |
| `senhub.probe.http.duration_seconds` | `connecttime` | Connect Time ({url}) | ms | Time to establish a TCP connection to the web server |
| `senhub.probe.http.duration_seconds` | `tlstime` | TLS Handshake Time ({url}) | ms | Time to complete the TLS/SSL handshake with the web server |
| `senhub.probe.http.duration_seconds` | `ttfb` | Time to First Byte ({url}) | ms | Time from request sent to first byte of response received |
| `senhub.probe.http.duration_seconds` | `total_time` | Total Load Time ({url}) | ms | Total time from request initiation to full response received |

<!-- schema:metrics:end -->
