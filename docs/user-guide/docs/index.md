---
hide:
  - navigation
  - toc
---

# SenHub Agent documentation

SenHub Agent is installed on a server you control. It collects the state of
your infrastructure and exposes it to the monitoring tool you already operate
(PRTG, Nagios, Zabbix, Prometheus, OTLP).

[Get started](installation.md){ .md-button .amber }
[What's new](whats-new/index.md){ .md-button }

## Install

Debian/Ubuntu:

```bash
sudo install -d -m 0755 /etc/apt/keyrings
curl -fsSL https://packages.senhub.io/gpg.key | sudo gpg --dearmor --yes -o /etc/apt/keyrings/senhub.gpg
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/senhub.gpg] https://packages.senhub.io/apt stable main" | sudo tee /etc/apt/sources.list.d/senhub.list
sudo apt update && sudo apt install senhub-agent-oss
```

Windows (administrator prompt, after downloading the MSI from the latest release):

```bat
msiexec /i senhub-agent-oss-<version>-amd64.msi /qn
```

For RHEL, the container image and the full detail, see
[Installation](installation.md#quick-install). For tested versions, see
[Linux versions](installation.md#linux-versions).

## Connect your tool

<div class="grid cards" markdown>

-   :material-pulse: __PRTG__

    ---

    One HTTP Data Advanced sensor per probe, with the lookup files provided.

    [:octicons-arrow-right-24: PRTG](prtg.md)

-   :material-eye-check-outline: __Nagios__

    ---

    A plugin calls the agent over HTTP, with the check definitions provided.

    [:octicons-arrow-right-24: Nagios](nagios.md)

-   :material-chart-areaspline: __Zabbix__

    ---

    The agent runs as a native active Zabbix agent, with templates and
    autoregistration.

    [:octicons-arrow-right-24: Zabbix](zabbix.md)

-   :material-fire: __Prometheus / VictoriaMetrics__

    ---

    The agent exposes a `/metrics` endpoint to scrape, with alert rules and
    dashboards provided.

    [:octicons-arrow-right-24: Prometheus](prometheus/index.md)

-   :material-swap-horizontal: __OTLP / OpenTelemetry__

    ---

    The agent pushes metrics, logs and entities to an OpenTelemetry collector.

    [:octicons-arrow-right-24: OTLP](otlp.md)

</div>

## Go further

<div class="grid cards" markdown>

-   :material-radar: __Probes__

    ---

    CPU, memory, disk, network, databases, Citrix, NetScaler, Veeam and more.

    [:octicons-arrow-right-24: Browse probes](probes/index.md)

-   :material-cog: __Configuration__

    ---

    Probes, storage strategies, licensing and auto-updates, from YAML.

    [:octicons-arrow-right-24: Configuration](configuration.md)

-   :material-docker: __Container__

    ---

    One required variable and one mount; the configuration is written from the
    environment and checked before the agent starts.

    [:octicons-arrow-right-24: Running in a container](container.md)

-   :material-monitor-dashboard: __Web console__

    ---

    Overview, probe and output editors, and the sensor URLs for your poller.

    [:octicons-arrow-right-24: Web console](web-interface.md)

</div>

!!! note "Which version am I reading?"
    Use the version selector in the top bar to switch between **latest** (the
    current release) and **dev** (unreleased changes).

---

Need a hand? Email [support@senhub.io](mailto:support@senhub.io) or visit
[senhub.io](https://senhub.io).
