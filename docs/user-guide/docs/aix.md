# AIX support

!!! warning
    **Experimental.** The agent builds for IBM AIX (`aix/ppc64`) and its host
    probes read AIX, but no release ships an AIX package yet, and the AIX code
    has not yet been validated on a real logical partition. This page says
    what exists and what remains to be checked.

## Platform

- AIX 7.2 and later on POWER8 and later: the systems the Go toolchain
  supports for `aix/ppc64`.
- One static binary, built without cgo. The agent reads AIX through its
  standard commands (`lparstat`, `vmstat`, `svmon`, `lsps`, `mount`,
  `iostat`, `ps`, `errpt`), all part of the base system.
- Not yet available: an installable package, a service definition for the
  System Resource Controller (SRC) and automatic updates.

## What the host probes report

| Probe | On AIX | Source |
|---|---|---|
| [cpu](probes/cpu.md) | User, system, I/O wait and idle percentages, total usage, logical processor count, load averages, process count, interrupt and context switch rates; per-core usage is not reported | `lparstat`, `uptime`, `ps`, `vmstat -s` |
| cpu, partition metrics | Physical processors consumed, entitled capacity and its percentage consumed, logical processors busy, idle processors of the shared pool, pool size, online virtual processors, SMT threads; tagged with the partition type (`shared`, `dedicated`) and mode (`capped`, `uncapped`, `donating`) | `lparstat`, `lparstat -i` |
| [memory](probes/memory.md) | Total, used, free and file cache memory, paging space, page fault rate | `svmon -G`; `vmstat -v` and `lsps -s` when `svmon` is refused |
| [logicaldisk](probes/logicaldisk.md) | Space and inodes of every local file system (JFS2, JFS); bytes read and written per disk since boot | `mount`, `statfs`, `iostat -d` |
| [network](probes/network.md) | Packets, errors and drops per interface; bytes are not reported | `netstat -idn` |
| [process](probes/process.md) | Name, user, CPU, resident and virtual memory, threads and start time per process; open file counts are not reported | `ps`, `/proc/<pid>/psinfo` |
| [errpt](probes/errpt.md) | New entries of the AIX error log as logs, with counters by class and type | `errpt -a` |

### Partition metrics

On a shared-processor partition the CPU percentages alone mislead: a
partition can show 90 % busy while it uses half of its entitlement, or 40 %
busy while it borrows twice its entitlement from the pool. The partition
metrics put the percentages in context:

| Metric | Meaning |
|---|---|
| `senhub.aix.lpar.cpu.physical` | Physical processors the partition consumed (`physc`) |
| `senhub.aix.lpar.cpu.entitlement` | Entitled capacity, in processor units (`ent`) |
| `senhub.aix.lpar.cpu.entitlement.utilization` | Share of the entitlement consumed (`%entc`); above 1 when an uncapped partition borrows from the pool |
| `senhub.aix.lpar.cpu.logical.utilization` | Share of the logical processors busy (`lbusy`) |
| `senhub.aix.lpar.cpu.pool.available` | Idle processors in the shared pool (`app`), when the partition may read the pool |
| `senhub.aix.lpar.cpu.pool.size` | Processors in the shared pool (`psize`) |
| `senhub.aix.lpar.cpu.virtual` | Online virtual processors |
| `senhub.aix.lpar.cpu.smt` | Hardware threads per processor |

Each carries `senhub.aix.lpar.type` and `senhub.aix.lpar.mode`.

### Notes

- **CPU sampling.** The percentages cover a one-second `lparstat` sample
  taken at each collection, not the whole interval.
- **Memory.** "Used" excludes the file cache (persistent and client pages),
  which AIX keeps in memory until it needs the frames, the way Linux reports
  used memory without its page cache. `svmon` needs root or membership of the
  system group; without it, the probe falls back to `vmstat -v` and `lsps -s`
  and logs it once.
- **File systems.** NFS, CD-ROM, `/proc`, `ahafs` and `namefs` mounts are not
  reported.
- **Logs.** `linux_logs` does not exist on AIX. Use [errpt](probes/errpt.md)
  for the error log, [syslog](probes/syslog.md) to receive syslog messages and
  [filetail](probes/filetail.md) for flat files; on AIX `filetail` always
  polls files, since AIX has no file notification the agent can use.
- **Not available on AIX:** systemd, journald, eBPF, Docker, Kubernetes,
  S.M.A.R.T., IPMI, NVIDIA and Modbus probes.

## Verification status

| Area | Status |
|---|---|
| Cross-compilation for `aix/ppc64` | Checked by continuous integration on every change |
| Parsing of the AIX command outputs | Unit-tested on sample outputs written from IBM documentation |
| Run on a real AIX 7.2 or 7.3 partition | Not done yet |
| Installation as an SRC subsystem, package | Not available yet |
