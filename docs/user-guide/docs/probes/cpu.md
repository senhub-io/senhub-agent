<img src="../../assets/probe-logos/cpu.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free**: part of the universal collection tier.

# CPU

The `cpu` probe collects processor usage by mode (user, system, idle, nice, iowait, irq, softirq, steal, guest), per-core usage, load averages, and host clock and uptime metrics. It runs on Linux and Windows, with some metrics specific to one platform. On AIX it reads `lparstat` and adds the logical partition metrics described in [AIX support](../aix.md).

## Quick start

```yaml
# probes.d/10-cpu.yaml: each file under probes.d/ is a YAML array of probes
- name: cpu
  type: cpu
```

By default the probe collects every 30 seconds.

## Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:3a0aa945b72b105780dc05ab00ba172fd246699f9642123741ff67c2854c5ecb -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `interval` | No | `30` | Collection interval in seconds |
| `per_core_details` | No | `false` | Windows only: restore per-core user, system, irq and softirq metrics; the default emits only per-core usage while _Total keeps all metrics, and true restores the full per-core breakdown (ignored on Linux). |

<!-- schema:params:end -->

## Metrics

| Metric | Unit | Description |
|---|---|---|
| `system.cpu.utilization` | % | CPU time by mode (`cpu_user`, `cpu_system`, `cpu_idle`, `cpu_irq`, `cpu_softirq`) and overall (`cpu_usage_total`). Linux only: `cpu_nice`, `cpu_iowait`, `cpu_steal`, `cpu_guest`, `cpu_guest_nice` |
| `system.cpu.utilization` | % | Per-core usage (`cpu_core_usage`). Windows only, with `per_core_details`: per-core user, system, irq and softirq |
| `senhub.system.cpu.dpcs` | # | Deferred Procedure Calls per second. Windows only |
| `senhub.system.cpu.dpcs_queued` | /s | DPCs queued per second. Windows only |
| `senhub.system.cpu.context_switches` | /s | Context switches per second across all processors |
| `system.cpu.logical.count` | # | Number of logical processors reported by the operating system |
| `system.processes.count` | # | Total processes (`cpu_processes_total`). Linux only: processes currently runnable (`cpu_processes_running`) |
| `senhub.system.cpu.interrupts` | /s | CPU interrupts per second |
| `senhub.system.cpu.queue_length` | # | Threads waiting in the processor queue. Windows only |
| `system.cpu.load_1m` / `system.cpu.load_5m` / `system.cpu.load_15m` | # | Load averages over 1, 5 and 15 minutes. Linux only |
| `senhub.system.time` | s | Host clock time in seconds since the Unix epoch |
| `system.uptime` | s | Time since the host booted |
| `senhub.system.clock.synchronized` | # | 1 when the clock is synchronised, else 0 (Linux: adjtimex; Windows: Windows Time service) |
| `senhub.system.clock.offset` | s | Estimated clock error; absent while unsynchronised |
| `senhub.system.clock.max_error` | s | Maximum clock error from adjtimex maxerror; Linux only |

## Operational notes

- `per_core_details` affects series volume on Windows only: the default emits per-core usage alone while _Total keeps all metrics, and `true` restores the per-core user, system, irq and softirq breakdown. It is ignored on Linux.
- On Windows, clock synchronisation is read from the Windows Time service, which must have at least one time source for `senhub.system.clock.synchronized` to report 1.
- On Linux, clock synchronisation and error metrics come from adjtimex; `senhub.system.clock.max_error` is Linux only.
- `senhub.system.clock.offset` is absent while the clock is unsynchronised.
- The kernel counts guest time inside user and nice time. The probe nets it out of `cpu_user` and `cpu_nice` and reports it as `cpu_guest` and `cpu_guest_nice`.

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
| `system.cpu.utilization` | `cpu_user` | CPU User | % | Percentage of CPU time spent running user-space processes |
| `system.cpu.utilization` | `cpu_system` | CPU System | % | Percentage of CPU time spent running kernel-space operations |
| `system.cpu.utilization` | `cpu_idle` | CPU Idle | % | Percentage of CPU time spent idle with no pending work |
| `system.cpu.utilization` | `cpu_nice` | CPU Nice | % | Percentage of CPU time spent running low-priority user-space processes |
| `system.cpu.utilization` | `cpu_iowait` | CPU IO Wait | % | Percentage of CPU time spent waiting for I/O operations to complete |
| `system.cpu.utilization` | `cpu_irq` | CPU Irq | % | Percentage of CPU time spent handling hardware interrupts |
| `system.cpu.utilization` | `cpu_softirq` | CPU Softirq | % | Percentage of CPU time spent handling software interrupts |
| `system.cpu.utilization` | `cpu_steal` | CPU Steal | % | Percentage of CPU time stolen by the hypervisor for other virtual machines |
| `system.cpu.utilization` | `cpu_usage_total` | CPU Total Usage | % | Overall CPU utilization across all cores |
| `system.cpu.utilization` | `cpu_core_usage` | CPU Core {core} Usage | % | CPU usage percentage per core |
| `system.cpu.utilization` | `cpu_core_user` | CPU Core {core} User | % | CPU user time percentage per core |
| `system.cpu.utilization` | `cpu_core_system` | CPU Core {core} System | % | CPU system time percentage per core |
| `system.cpu.utilization` | `cpu_core_irq` | CPU Core {core} IRQ | % | CPU interrupt time percentage per core |
| `system.cpu.utilization` | `cpu_core_softirq` | CPU Core {core} SoftIRQ | % | CPU soft interrupt time percentage per core |
| `senhub.system.cpu.dpcs` | `cpu_dpc_rate` | CPU DPC Rate | # | Deferred Procedure Calls per second |
| `senhub.system.cpu.dpcs_queued` | `cpu_dpc_queued` | CPU DPC Queued | /s | DPCs queued per second |
| `system.cpu.utilization` | `cpu_guest` | CPU Guest | % | Percentage of CPU time spent running a guest operating system; the kernel counts it inside user time, so it is subtracted there |
| `system.cpu.utilization` | `cpu_guest_nice` | CPU Guest Nice | % | Percentage of CPU time spent running a niced guest operating system; the kernel counts it inside nice time, so it is subtracted there |
| `senhub.system.cpu.context_switches` | `cpu_context_switches` | CPU Context Switches | /s | Context switches per second across all processors |
| `system.cpu.logical.count` | `cpu_count` | Processors | # | Number of logical processors the operating system reports |
| `system.processes.count` | `cpu_processes_running` | Processes Running | # | Processes currently runnable, the kernel's run queue length |
| `senhub.system.cpu.interrupts` | `cpu_interrupts` | CPU Interrupts | /s | CPU interrupts per second |
| `senhub.system.cpu.queue_length` | `cpu_queue_length` | CPU Queue Length | # | Number of threads waiting in the processor queue |
| `system.cpu.load_1m` | `cpu_load1` | CPU Load Average 1min | # | Average number of processes in the run queue over the last 1 minute |
| `system.cpu.load_5m` | `cpu_load5` | CPU Load Average 5min | # | Average number of processes in the run queue over the last 5 minutes |
| `system.cpu.load_15m` | `cpu_load15` | CPU Load Average 15min | # | Average number of processes in the run queue over the last 15 minutes |
| `system.processes.count` | `cpu_processes_total` | Processes Total | # | Total number of processes on the host. |
| `senhub.system.time` | `system_time` | Host Clock | s | Current time of the host clock, in seconds since the Unix epoch, sampled at collection |
| `system.uptime` | `system_uptime` | Host Uptime | s | Time since the host booted, in seconds |
| `senhub.system.clock.synchronized` | `system_clock_synchronized` | Host Clock Synchronized | # | 1 when the clock is synchronised (Linux: adjtimex; Windows: the Windows Time service has at least one time source), else 0 |
| `senhub.system.clock.offset` | `system_clock_offset` | Host Clock Offset | s | Estimated error of the host clock in seconds (Linux: adjtimex esterror; Windows: Windows Time Service Computed Time Offset); absent while unsynchronised |
| `senhub.system.clock.max_error` | `system_clock_max_error` | Host Clock Maximum Error | s | Maximum error of the host clock in seconds, from adjtimex maxerror; Linux only |
| `senhub.aix.lpar.cpu.physical` | `cpu_lpar_physc` | LPAR Physical Processors Consumed | # | Physical processors consumed by the partition as reported by lparstat physc |
| `senhub.aix.lpar.cpu.entitlement.utilization` | `cpu_lpar_entc` | LPAR Entitled Capacity Consumed | % | Percentage of entitled capacity consumed, which can exceed 100 when an uncapped partition borrows from the pool |
| `senhub.aix.lpar.cpu.logical.utilization` | `cpu_lpar_lbusy` | LPAR Logical Processors Busy | % | Percentage of logical processors busy as reported by lparstat lbusy |
| `senhub.aix.lpar.cpu.pool.available` | `cpu_lpar_pool_idle` | LPAR Shared Pool Idle Processors | # | Idle physical processors in the shared pool, available only when pool utilisation authority is granted |
| `senhub.aix.lpar.cpu.entitlement` | `cpu_lpar_entitlement` | LPAR Entitled Processing Capacity | # | Entitled processing capacity in processor units for shared partitions |
| `senhub.aix.lpar.cpu.pool.size` | `cpu_lpar_pool_size` | LPAR Shared Pool Size | # | Physical processors in the shared pool |
| `senhub.aix.lpar.cpu.virtual` | `cpu_lpar_vcpus` | LPAR Online Virtual Processors | # | Online virtual processors reported by lparstat -i |
| `senhub.aix.lpar.cpu.smt` | `cpu_lpar_smt` | LPAR SMT Threads per Processor | # | Simultaneous multithreading threads per processor |

<!-- schema:metrics:end -->
