# What's new

Release notes for SenHub Agent — what changed in each version, written to be
readable whether or not you write code. Every line is tagged by the **kind of
change** so you can skim for what matters to you.

## Tag legend

<p class="rn">
<span class="tag t-new">New</span> a new capability &nbsp;
<span class="tag t-improved">Improved</span> an existing feature got better &nbsp;
<span class="tag t-fixed">Fixed</span> a bug fix &nbsp;
<span class="tag t-perf">Performance</span> faster / lighter &nbsp;
<span class="tag t-security">Security</span> a security fix &nbsp;
<span class="tag t-breaking">Breaking</span> needs action on upgrade &nbsp;
<span class="tag t-deprecated">Deprecated</span> on its way out &nbsp;
<span class="tag t-removed">Removed</span> gone &nbsp;
<span class="tag t-internal">Internal</span> under-the-hood
</p>

Lines may also carry an **area** tag (the subsystem affected), e.g.
<span class="tag t-area">NetScaler</span> <span class="tag t-area">OTLP</span>
<span class="tag t-area">CLI</span>, so you can filter to the part you run.

## Releases

| Version | Date | Headline |
|---|---|---|
| [**Next (unreleased)**](next.md) | in progress | — |
| [**0.7.3**](0.7.3.md) | 2026-12-07 | Standard entity attribute names (Toise 0.27.0 required); SNMP links only toward mapped ports; no key-migration notice on a fresh install; `monitors` links expire with a silent target; tail through an unterminated last line; Fleet reconnection no longer taken for a copied machine |
| [**0.7.2**](0.7.2.md) | 2026-12-02 | Steadier SNMP topology (no deletion on a missed sweep, stable keys with LLDP, CDP links); metrics, traces and events kept across outages; OpAMP adoption, sealed secrets, licences and updates (Enterprise); bounded IBM i reads; installed software in the topology |
| [**0.7.1**](0.7.1.md) | 2026-11-12 | OpAMP remote management (Enterprise); parallel probe scheduling with offsets and collect_timeout; PRTG/Nagios first-read wait; delegated licence keys; broader log masking; OTLP JSON support; subcommand help; OCI labels |
| [**0.6.5**](0.6.5.md) | 2026-10-29 | Secrets masked in logs by default; Proxmox disk, ZFS and backup health; Azure Monitor, Azure Log Query and Entra ID probes (Pro); a console page per probe; Windows data folder locked down |
| [**0.6.4**](0.6.4.md) | 2026-10-18 | The network on the map from the agent: routing tables, SNMP discovery over LLDP, Ethernet aggregates, ARP/NDP neighbours, system services as entities; Kubernetes metrics and pod logs from the DaemonSet; clock synchronisation |
| [**0.6.3**](0.6.3.md) | 2026-10-13 | Azure Container Apps: whole-subscription discovery with coverage, jobs discovery, shared Azure credentials, `check azure`, log volume per app and official dashboards; config and identity on Azure Files |
| [**0.6.2**](0.6.2.md) | 2026-10-08 | Signed Linux packages and repositories, Ansible, Helm and Podman deployment, probes from environment variables, credentials masked in the log, PRTG bit rates at the right scale |
| [**0.6.1**](0.6.1.md) | 2026-09-30 | Metric names and units follow the Prometheus and OpenTelemetry rules, Zabbix server set at install, versioned Windows executables |
| [**0.6.0**](0.6.0.md) | 2026-09-29 | Native Zabbix output, separate console/API administration key, `service.instance.id` as a UUID |
| [**0.5.6**](0.5.6.md) | 2026-09-19 | `SENHUB_AZURE_APP` follows several Container Apps from one collector |
| [**0.5.5**](0.5.5.md) | 2026-09-15 | Probe editor and settings page in the console, TLS without a supplied certificate, container image, licence agreement published, `config check` reads values, log routing per probe, Azure Container Apps probe |
| [**0.5.4**](0.5.4.md) | 2026-08-18 | Non-root daemon and a single binary on disk, Swarm probe, `ntp` without a time daemon, container metrics without host root, Kubernetes coverage tripled, overlay networks in the topology |
| [**0.5.3**](0.5.3.md) | 2026-08-03 | OTLP logs & traces everywhere, OS Updates probe, file-based license, signed Windows binaries, host-scoped topology |
| [**0.5.2**](0.5.2.md) | 2026-07-10 | PowerStore depth, Veeam plugin jobs, pull-view ratio fix |
| [**0.5.1**](0.5.1.md) | 2026-07-06 | Dell PowerStore probe |
| [**0.5.0**](0.5.0.md) | 2026-07-06 | Security hardening (audit-360), secret store, signed Windows MSI |
| [**0.4.2**](0.4.2.md) | 2026-06-30 | Entity stabilization, Pro catalogue fix, systemd install hardening |
| [**0.4.1**](0.4.1.md) | 2026-06-23 | Auto-update reliability fix |
| [**0.4.0**](0.4.0.md) | 2026-06-22 | The entity model: host nameplate, network interfaces, compute VMs, attribute governance |
| [**0.3.2**](0.3.2.md) | 2026-06-17 | Probe catalog explosion — ~40 new free-tier probes and the first entity/topology model |
| [**0.2.3**](0.2.3.md) | 2026-06-12 | Security wave: signed updates, loopback defaults, OTLP ingress guard, SNMPv3 |
| [**0.2.2**](0.2.2.md) | 2026-06-11 | Active checks, exec + Prometheus scrape, alerting packs |
| [**0.2.1**](0.2.1.md) | 2026-06-10 | Topology-aware edge collector — five free collectors, open source |
| [**0.2.0**](0.2.0.md) | 2026-05-19 | Offline-first, OS-canonical paths — a major housekeeping release |
| 0.1.98 | 2026-05-17 | IBM i probe, multi-file config |
| 0.1.93 | 2026-05-17 | Prometheus output, OTel-first databases |

!!! note "Looking for an older line?"
    The documentation of the 0.1.x series is not published. The table above
    lists its last releases; release notes for every version from 0.2.0 on stay here
    under **latest**.
