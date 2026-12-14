<img src="../../assets/probe-logos/wifi-signal-strength.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free**: part of the universal collection tier.

# WiFi Signal Strength

The `wifi_signal_strength` probe measures the signal strength and link
quality of the host's WiFi connection, tagged with SSID and access point
information. It starts only when a WiFi connection is present. The probe
runs on Linux and Windows.

## Quick start

```yaml
# probes.d/10-wifi_signal_strength.yaml: each file under probes.d/ is a YAML array of probes
- name: wifi_signal_strength
  type: wifi_signal_strength
```

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:7ec571b4aa05a7b063940a878c6cfb2184c8ebef38bdd8ba13a54014baefff5f -->

This probe reads no parameters. It collects every 60 seconds, a cadence fixed in the code.

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.system.network.wifi.signal_strength.dbm` | dBm | WiFi signal strength in dBm, higher means stronger (typical range -30 to -90) |
| `senhub.system.network.wifi.quality_ratio` | % | WiFi signal quality as a percentage (0-100) |

## Operational notes

- The probe runs on Linux and Windows, and starts only when the host is connected to a WiFi network.
- The probe is not multi-instance: declare it once per host.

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
| `senhub.system.network.wifi.signal_strength.dbm` | `wifi_signal_strength` | WiFi Signal Strength | dBm | WiFi signal strength in dBm (higher = stronger, typical range -30 to -90) |
| `senhub.system.network.wifi.quality_ratio` | `wifi_quality` | WiFi Signal Quality | % | WiFi signal quality as a percentage (0-100) |

<!-- schema:metrics:end -->
