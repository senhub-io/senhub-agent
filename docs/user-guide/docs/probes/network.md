<img src="../../assets/probe-logos/network.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free**: part of the universal collection tier.

# Network

!!! note "AIX"
    On AIX the interface counters come from `netstat -idn`, which has no byte columns: packets, errors and drops are reported, bytes are not. See [AIX support](../aix.md).

The `network` probe reports traffic, packets, errors and discards per network
interface on Linux and Windows, along with host-wide TCP counters such
as connections by state, opens, failures, resets, retransmissions and listen
overflows. It also emits per-edge TCP metrics for outbound dependency edges.

## Quick start

```yaml
# probes.d/10-network.yaml: each file under probes.d/ is a YAML array of probes
- name: network
  type: network
```

By default the probe collects every 30 seconds, skips container and
virtualisation interfaces, and includes host-wide TCP statistics. Physical
interfaces are always collected.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:bc6edcd5323d14e2eb29151f2f98e6bff80ff9cac7e9777a7ed23a7ae43237fd -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `interval` | No | `30` | Collection interval in seconds |
| `include_virtual_interfaces` | No | `false` | Collect container/virtualisation interfaces; false skips virtual interfaces to keep default metric series minimal, true restores every interface the probe accepts. |
| `address_label` | No | `false` | Add the primary interface address as a per-series IP label; false keeps dynamic address changes from creating new series, true restores the previous IP tag. |
| `tcp_stats` | No | `true` | Collect host-wide TCP counters (connections by state, opens, failures, resets, retransmissions, listen overflows); false leaves only the per-interface metrics. |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `senhub.system.network.interface.speed` | bit/s | Speed the link negotiated; absent on a virtual interface |
| `senhub.system.network.interface.up` | 1 | 1 when the interface is operationally up, else 0 |
| `system.network.io` | bytes | Bytes per second sent or received on the interface |
| `system.network.packet.count` | # | Packets per second sent or received on the interface |
| `system.network.errors` | # | Packets per second lost to send or receive errors |
| `system.network.packet.dropped` | # | Packets per second discarded with no errors detected |
| `system.network.connection.count` | # | TCP connections of the host in each state |
| `senhub.system.network.tcp.connections.opened` | # | Cumulative active and passive TCP opens since host start |
| `senhub.system.network.tcp.connections.failed` | # | Cumulative failed TCP connection attempts since host start |
| `senhub.system.network.tcp.connections.reset` | # | Cumulative TCP resets on established connections since host start |
| `senhub.system.network.tcp.segments.retransmitted` | # | Cumulative retransmitted TCP segments since host start |
| `senhub.system.network.tcp.resets.sent` | # | Cumulative TCP reset segments sent since host start |
| `senhub.system.network.tcp.listen.overflows` | # | Cumulative TCP listen queue overflows since host start |
| `senhub.connection.rtt` | s | Mean smoothed round-trip time of the connections of one outbound dependency edge |
| `senhub.connection.retransmits` | # | Cumulative TCP segments retransmitted on one outbound dependency edge |
| `senhub.connection.io` | bytes | Cumulative bytes sent or received on one outbound dependency edge |

## Operational notes

- Container and virtualisation interfaces are skipped by default; set
  `include_virtual_interfaces: true` to collect them, which increases the
  number of metric series.
- `interface.speed` is absent on a virtual interface rather than zero; do not
  treat a missing value as a down link.
- `address_label` defaults to `false` so that dynamic address changes do not
  create new series; set it to `true` to tag each series with the primary
  interface address.
- Set `tcp_stats: false` to keep only the per-interface metrics and drop the
  host-wide TCP counters.
- TCP counters such as opens, resets and retransmissions are cumulative since
  host start and reset to zero at reboot.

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
| `senhub.system.network.interface.speed` | `interface_speed` | Network {interface} Speed | bit/s | Speed the link negotiated; absent on a virtual interface, which is not the same as zero |
| `senhub.system.network.interface.up` | `interface_up` | Network {interface} Operational State | # | 1 when the interface is operationally up, else 0 |
| `system.network.io` | `bytes_sent` | Network {interface} Bytes Sent | bytes | Bytes per second transmitted on the network interface |
| `system.network.io` | `bytes_received` | Network {interface} Bytes Received | bytes | Bytes per second received on the network interface |
| `system.network.packet.count` | `packets_sent` | Network {interface} Packets Sent | # | Packets per second transmitted on the network interface |
| `system.network.packet.count` | `packets_received` | Network {interface} Packets Received | # | Packets per second received on the network interface |
| `system.network.errors` | `errors_sent` | Network {interface} Send Errors | # | Outbound packets per second that could not be transmitted due to errors |
| `system.network.errors` | `errors_received` | Network {interface} Receive Errors | # | Inbound packets per second that contained errors and were discarded |
| `system.network.packet.dropped` | `discards_sent` | Network {interface} Send Discards | # | Outbound packets per second discarded even though no errors were detected |
| `system.network.packet.dropped` | `discards_received` | Network {interface} Receive Discards | # | Inbound packets per second discarded even though no errors were detected |
| `system.network.connection.count` | `tcp_connections` | TCP Connections {state} | # | TCP connections of the host in each state |
| `senhub.system.network.tcp.connections.opened` | `tcp_active_opens` | TCP Active Opens | # | Cumulative number of active TCP opens since host start |
| `senhub.system.network.tcp.connections.opened` | `tcp_passive_opens` | TCP Passive Opens | # | Cumulative number of passive TCP opens since host start |
| `senhub.system.network.tcp.connections.failed` | `tcp_attempt_fails` | TCP Attempt Fails | # | Cumulative number of failed TCP connection attempts since host start |
| `senhub.system.network.tcp.connections.reset` | `tcp_estab_resets` | TCP Established Resets | # | Cumulative number of TCP resets on established connections since host start |
| `senhub.system.network.tcp.segments.retransmitted` | `tcp_retrans_segs` | TCP Retransmitted Segments | # | Cumulative number of retransmitted TCP segments since host start |
| `senhub.system.network.tcp.resets.sent` | `tcp_out_rsts` | TCP Outbound Resets | # | Cumulative number of TCP reset segments sent since host start |
| `senhub.system.network.tcp.listen.overflows` | `tcp_listen_overflows` | TCP Listen Overflows | # | Cumulative number of TCP listen queue overflows since host start |
| `senhub.connection.rtt` | `edge_rtt` | Edge RTT {service.instance.id} to {server.address}:{server.port} | s | Mean smoothed round-trip time of the established TCP connections of one outbound dependency edge, in seconds |
| `senhub.connection.retransmits` | `edge_retransmits` | Edge Retransmits {service.instance.id} to {server.address}:{server.port} | # | Cumulative TCP segments retransmitted on one outbound dependency edge |
| `senhub.connection.io` | `edge_bytes_sent` | Edge Bytes Sent {service.instance.id} to {server.address}:{server.port} | bytes | Cumulative bytes sent on one outbound dependency edge |
| `senhub.connection.io` | `edge_bytes_received` | Edge Bytes Received {service.instance.id} to {server.address}:{server.port} | bytes | Cumulative bytes received on one outbound dependency edge |

<!-- schema:metrics:end -->
