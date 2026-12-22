<img src="../../assets/probe-logos/memory.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free**: part of the universal collection tier.

# Memory

!!! note "AIX"
    On AIX the probe reads `svmon -G` (or `vmstat -v` and `lsps -s` without root); used memory excludes the file cache. See [AIX support](../aix.md).

The `memory` probe reports physical memory and swap usage from the host, including used, free, cached and buffer memory, kernel pools on Windows, page fault and paging rates, and pagefile or swap utilisation. It runs on Linux and Windows.

## Quick start

```yaml
# probes.d/10-memory.yaml: each file under probes.d/ is a YAML array of probes
- name: memory
  type: memory
```

The probe is not multi-instance, so a single instance collects memory metrics for the whole host. By default it runs every 30 seconds.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:7596f11130e51ee1a6c261d0023d3d6a3a7ea0406866540cd3941f76189a5abd -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `interval` | No | `30` | Collection interval in seconds |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `system.memory.limit` | bytes | Total physical memory installed |
| `system.memory.usage` (`memory_available`) | bytes | Physical memory immediately available for allocation |
| `system.memory.usage` (`memory_committed`) | bytes | Virtual memory committed by the memory manager |
| `system.memory.usage` (`memory_modified_page_list`) | bytes | Memory modified but not yet written to disk |
| `system.memory.usage` (`memory_nonpaged_pool`) | bytes | Kernel memory that cannot be paged out |
| `system.memory.usage` (`memory_paged_pool`) | bytes | Kernel memory that can be paged out |
| `system.memory.usage` (`memory_cache`) | bytes | Physical memory used by the system file cache |
| `system.memory.usage` (`memory_used`) | bytes | Physical memory in use |
| `system.memory.usage` (`memory_free`) | bytes | Physical memory not in use at all |
| `system.memory.usage` (`memory_cached`) | bytes | Memory used for caching file data and metadata |
| `system.memory.usage` (`memory_buffers`) | bytes | Memory used for kernel buffer cache |
| `system.memory.utilization` | % | Percentage of physical memory in use |
| `senhub.system.paging.faults` | # | Page faults per second, hard and soft |
| `senhub.system.paging.operations` (`memory_pages_input`) | # | Pages read from disk per second for hard page faults |
| `senhub.system.paging.operations` (`memory_pages_output`) | # | Pages written to disk per second to free memory |
| `system.paging.utilization` (`pagefile_usage`) | % | Percentage of the pagefile in use |
| `senhub.system.paging.utilization_peak` | % | Peak pagefile usage since last reboot |
| `senhub.system.paging.limit` | bytes | Total swap space configured |
| `system.paging.usage` (`swap_used`) | bytes | Swap space in use |
| `system.paging.usage` (`swap_free`) | bytes | Swap space not in use |
| `system.paging.utilization` (`swap_used_percent`) | % | Percentage of swap space in use |

## Operational notes

- The probe is not multi-instance: one instance covers the whole host.
- All byte metrics share the OpenTelemetry `system.memory.usage` and `system.paging.usage` instruments and are distinguished by their name; utilization and paging-rate metrics are separate instruments.
- `pagefile_usage_peak` (`senhub.system.paging.utilization_peak`) is the peak pagefile usage since the last reboot, so it starts again from zero after a restart.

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
| `system.memory.limit` | `memory_total` | Memory Total | bytes | Total physical memory installed on the system |
| `system.memory.usage` | `memory_available` | Memory Available | bytes | Amount of physical memory immediately available for allocation |
| `system.memory.usage` | `memory_committed` | Memory Committed | bytes | Amount of virtual memory that has been committed by the memory manager |
| `system.memory.usage` | `memory_modified_page_list` | Memory Modified Page List | bytes | Amount of memory whose contents have been modified but not yet written to disk |
| `system.memory.usage` | `memory_nonpaged_pool` | Memory Nonpaged Pool | bytes | Amount of kernel memory that cannot be paged out to disk |
| `system.memory.usage` | `memory_paged_pool` | Memory Paged Pool | bytes | Amount of kernel memory that can be paged out to disk |
| `system.memory.usage` | `memory_cache` | Memory Cache | bytes | Amount of physical memory used by the system file cache |
| `system.memory.usage` | `memory_used` | Memory Used | bytes | Amount of physical memory currently in use by the system and applications |
| `system.memory.usage` | `memory_free` | Memory Free | bytes | Amount of physical memory not being used at all |
| `system.memory.usage` | `memory_cached` | Memory Cached | bytes | Amount of physical memory used for caching file data and metadata |
| `system.memory.usage` | `memory_buffers` | Memory Buffers | bytes | Amount of physical memory used for kernel buffer cache |
| `system.memory.utilization` | `memory_used_percent` | Memory Usage | % | Percentage of total physical memory currently in use |
| `senhub.system.paging.faults` | `memory_page_faults` | Memory Page Faults | # | Rate of page faults per second including both hard and soft faults |
| `senhub.system.paging.operations` | `memory_pages_input` | Memory Pages Input | # | Rate of pages read from disk per second to resolve hard page faults |
| `senhub.system.paging.operations` | `memory_pages_output` | Memory Pages Output | # | Rate of pages written to disk per second to free physical memory |
| `system.paging.utilization` | `pagefile_usage` | Pagefile Usage | % | Percentage of the system pagefile currently in use |
| `senhub.system.paging.utilization_peak` | `pagefile_usage_peak` | Pagefile Usage Peak | % | Peak percentage of the system pagefile used since last reboot |
| `senhub.system.paging.limit` | `swap_total` | Swap Total | bytes | Total swap space configured on the system |
| `system.paging.usage` | `swap_used` | Swap Used | bytes | Amount of swap space currently in use |
| `system.paging.usage` | `swap_free` | Swap Free | bytes | Amount of swap space not in use |
| `system.paging.utilization` | `swap_used_percent` | Swap Usage | % | Percentage of total swap space currently in use |

<!-- schema:metrics:end -->
