<img src="../../assets/probe-logos/logicaldisk.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free**: part of the universal collection tier.

# Logical Disk

!!! note "AIX"
    On AIX the probe lists file systems with `mount` and reads per-disk bytes read and written from `iostat -d`; operation counts and busy time are not reported there. See [AIX support](../aix.md).

The `logicaldisk` probe reports free space and I/O per volume: filesystem capacity and usage per mount point, per-drive read and write rates and queue length, and block-device counters since boot. It runs on Linux and Windows, with filesystem data collected per mount point on Linux and per logical drive on Windows.

## Quick start

```yaml
# probes.d/10-logicaldisk.yaml: each file under probes.d/ is a YAML array of probes
- name: logicaldisk
  type: logicaldisk
```

By default the probe collects every 30 seconds on all eligible volumes. On Windows, use `filters` to select the drives to watch.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:198837a23e7d6cd31759bcf772e2e80a2a10db796bd6022edbb2ccee3d91bf7f -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `interval` | No | `30` | Collection interval in seconds |
| `filters` | No | - | Drive selection (Windows only) |
| `filters.include` | No | - | Drive patterns to include |
| `filters.exclude` | No | `[HarddiskVolume* _Total]` | Drive patterns to exclude |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `system.filesystem.usage` | MB | Free space on the logical drive, in megabytes (`disk_free_mb`, Windows) |
| `system.filesystem.utilization` | % | Percentage of total space free on the logical drive (`disk_free_percent`, Windows) |
| `system.filesystem.utilization` | % | Percentage of total space in use on the logical drive (`disk_used_percent`, Windows) |
| `senhub.system.disk.operations` | # | Read operations per second on the logical drive |
| `senhub.system.disk.operations` | # | Write operations per second on the logical drive |
| `senhub.system.disk.io` | bytes | Rate of data read from the logical drive, in bytes per second |
| `senhub.system.disk.io` | bytes | Rate of data written to the logical drive, in bytes per second |
| `senhub.system.disk.queue_length` | # | Outstanding I/O requests waiting in the disk queue |
| `system.filesystem.limit` | bytes | Total capacity of the filesystem |
| `system.filesystem.usage` | bytes | Free space on the filesystem (`fs_free_bytes`, Linux) |
| `system.filesystem.usage` | bytes | Space consumed on the filesystem (`fs_used_bytes`, Linux) |
| `system.filesystem.usage` | bytes | Space available to non-root users on the filesystem (`fs_available_bytes`, Linux) |
| `system.filesystem.utilization` | % | Percentage of filesystem capacity in use (`fs_used_percent`, Linux) |
| `system.disk.io` | bytes | Bytes transferred by the block device since boot, by direction |
| `system.disk.operations` | # | Operations completed by the block device since boot, by direction |
| `system.disk.io_time` | s | Time the block device spent with I/O in flight since boot |
| `senhub.system.filesystem.inode.limit` | # | Total number of inodes on the filesystem |
| `senhub.system.filesystem.inode.usage` | # | Unused inodes on the filesystem |
| `senhub.system.filesystem.inode.usage` | # | Inodes currently allocated on the filesystem |
| `senhub.system.filesystem.inode.utilization` | % | Percentage of total inodes in use |

## Operational notes

- One `logicaldisk` probe covers all volumes of the host.
- `interval` sets the collection interval in seconds, default 30.
- `filters` applies on Windows only: `filters.include` selects drive patterns to watch, `filters.exclude` removes drive patterns and defaults to `HarddiskVolume*` and `_Total`. Excluding drives reduces the number of emitted series.
- Filesystem metrics are tagged per mount point on Linux and per logical drive on Windows; block-device counters are tagged per device.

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
| `system.filesystem.usage` | `disk_free_mb` | Disk Free Mb ({drive}) | MB | Free disk space in megabytes on the logical drive |
| `system.filesystem.utilization` | `disk_free_percent` | Disk Free Percent ({drive}) | % | Percentage of total disk space that is free on the logical drive |
| `system.filesystem.utilization` | `disk_used_percent` | Disk Used Percent ({drive}) | % | Percentage of total disk space currently in use on the logical drive |
| `senhub.system.disk.operations` | `disk_reads_sec` | Disk Reads Sec ({drive}) | # | Number of read operations per second on the logical drive |
| `senhub.system.disk.operations` | `disk_writes_sec` | Disk Writes Sec ({drive}) | # | Number of write operations per second on the logical drive |
| `senhub.system.disk.io` | `disk_read_bytes_sec` | Disk Read Bytes Sec ({drive}) | bytes | Rate of data read from the logical drive in bytes per second |
| `senhub.system.disk.io` | `disk_write_bytes_sec` | Disk Write Bytes Sec ({drive}) | bytes | Rate of data written to the logical drive in bytes per second |
| `senhub.system.disk.queue_length` | `disk_queue_length` | Disk Queue Length ({drive}) | # | Number of outstanding I/O requests waiting in the disk queue |
| `system.filesystem.limit` | `fs_total_bytes` | Total Bytes ({mount_point}) | bytes | Total capacity of the filesystem in bytes |
| `system.filesystem.usage` | `fs_free_bytes` | Free Bytes ({mount_point}) | bytes | Free space available on the filesystem in bytes |
| `system.filesystem.usage` | `fs_used_bytes` | Used Bytes ({mount_point}) | bytes | Space currently consumed on the filesystem in bytes |
| `system.filesystem.usage` | `fs_available_bytes` | Available Bytes ({mount_point}) | bytes | Space available to non-root users on the filesystem in bytes |
| `system.filesystem.utilization` | `fs_used_percent` | Used Percent ({mount_point}) | % | Percentage of filesystem capacity currently in use |
| `system.disk.io` | `diskio_read_bytes` | Disk I/O Read Bytes ({device}) | bytes | Bytes transferred by the block device since boot, by direction |
| `system.disk.io` | `diskio_write_bytes` | Disk I/O Write Bytes ({device}) | bytes | Bytes transferred by the block device since boot, by direction |
| `system.disk.operations` | `diskio_read_ops` | Disk Operations Read ({device}) | # | Operations completed by the block device since boot, by direction |
| `system.disk.operations` | `diskio_write_ops` | Disk Operations Write ({device}) | # | Operations completed by the block device since boot, by direction |
| `system.disk.io_time` | `diskio_busy_seconds` | Disk I/O Time ({device}) | s | Time the block device spent with I/O in flight since boot |
| `senhub.system.filesystem.inode.limit` | `fs_inodes_total` | Inodes Total ({mount_point}) | # | Total number of inodes available on the filesystem |
| `senhub.system.filesystem.inode.usage` | `fs_inodes_free` | Inodes Free ({mount_point}) | # | Number of unused inodes available on the filesystem |
| `senhub.system.filesystem.inode.usage` | `fs_inodes_used` | Inodes Used ({mount_point}) | # | Number of inodes currently allocated on the filesystem |
| `senhub.system.filesystem.inode.utilization` | `fs_inodes_used_percent` | Inodes Used Percent ({mount_point}) | % | Percentage of total inodes currently in use on the filesystem |

<!-- schema:metrics:end -->
