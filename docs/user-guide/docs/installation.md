# Installation

SenHub Agent is a monitoring collector that runs on your infrastructure and collects metrics from various sources (servers, applications, network devices). It installs as a system service and runs in the background.

## Quick install

Install the open source edition from the package repositories on a supported platform.

=== "Debian / Ubuntu"

    ```bash
    sudo install -d -m 0755 /etc/apt/keyrings
    curl -fsSL https://packages.senhub.io/gpg.key | sudo gpg --dearmor --yes -o /etc/apt/keyrings/senhub.gpg
    echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/senhub.gpg] https://packages.senhub.io/apt stable main" | sudo tee /etc/apt/sources.list.d/senhub.list
    sudo apt update && sudo apt install senhub-agent-oss
    ```

    The package enables and starts the service on first install and generates the agent key. The HTTP endpoints listen on `127.0.0.1` only by default.

    ```bash
    curl http://localhost:8080/health
    sudo senhub-agent key show
    ```

=== "RHEL 9"

    RHEL 9, Rocky Linux 9 and AlmaLinux 9:

    ```bash
    sudo curl -fsSLo /etc/yum.repos.d/senhub.repo https://packages.senhub.io/rpm/stable/senhub.repo
    sudo dnf install senhub-agent-oss
    ```

    On version 8, use the archive. See [Linux versions](#linux-versions).

    The package enables and starts the service on first install and generates the agent key. The HTTP endpoints listen on `127.0.0.1` only by default.

    ```bash
    curl http://localhost:8080/health
    sudo senhub-agent key show
    ```

=== "Windows"

    Download `senhub-agent-oss-<version>-amd64.msi` from the [latest release](https://github.com/senhub-io/senhub-agent/releases/latest), then run in an administrator prompt:

    ```powershell
    msiexec /i senhub-agent-oss-<version>-amd64.msi /qn
    ```

    The MSI installs into `C:\Program Files\SenHub Agent\`, registers the service, starts it and generates the agent key. The HTTP endpoints listen on `127.0.0.1` only by default.

    ```powershell
    Invoke-WebRequest -Uri "http://localhost:8080/health"
    & "C:\Program Files\SenHub Agent\senhub-agent.exe" key show
    ```

On a first Linux or Windows installation, if port 8080 is taken and no port was chosen, the installation uses the first free port from 8081 to 8089 on `127.0.0.1`. Linux prints the port. On Windows, the last page of the wizard shows the port written in the configuration when it is not 8080. If it cannot be read, the page says where to find it. Find a Linux port later with `sudo grep port: /etc/senhub-agent/strategies.d/00-http.yaml`. On Windows, check `%ProgramData%\SenHub\strategies.d\00-http.yaml` or run `senhub-agent doctor`. Use the selected port in place of 8080 in the commands on this page. See [When port 8080 is taken](#when-port-8080-is-taken).

To run the agent in a container, see [Running the agent in a container](container.md).

For channel details and the full edition (`senhub-agent`, with paid probes), see [Install from the package repositories](#install-from-the-package-repositories).

## System Requirements

| Platform | Versions | Architecture |
|----------|----------|--------------|
| **Windows** | Server 2016+, Windows 10+ | x64 |
| **Linux** | See [Linux versions](#linux-versions) | x64, ARM64 |
| **Container** | any host running a container runtime | x64, ARM64 |

A container is a supported deployment and has its own page: see [Running the agent in a container](container.md). The rest of this page installs the agent as a system service.

### Linux versions

Package means a package from `packages.senhub.io` or a downloaded `.deb` or `.rpm`. Archive means the ZIP archive.

| Distribution | Package | Archive |
|--------------|---------|---------|
| Debian 10, 12 | Tested | Not tested |
| Debian 11 | Tested | Tested |
| Ubuntu 20.04 | Tested | Tested |
| Ubuntu 22.04, 24.04 | Tested | Not tested |
| Rocky Linux 9 (RHEL 9 and its derivatives) | Tested | Not tested |
| Rocky Linux 8 (RHEL 8 and its derivatives) | Not supported | Tested |
| SLES 15 SP3 and later | Tested on SP3 and SP6 | Tested on SP6 |
| openSUSE Leap 15.5 and later | Tested on 15.5 and 15.6 | Not tested |

On RHEL 8 and its derivatives, the package repository is not supported, because `rpm` there cannot import the signing key. Use the [archive](#linux-installation).

Tested on x64. A version that is not in the table is not tested.

**Resource requirements**: 1 CPU core, 512 MB RAM, 500 MB disk space.

**Network requirements**: outbound HTTPS from the agent host to whichever sink you configure (Prometheus scraper, OTLP collector, vmagent, Grafana Cloud OTLP). For an agent that only exposes data through its local HTTPS endpoint, no outbound connection is required at all. At start the agent also asks the cloud instance metadata address `169.254.169.254` (port 80) once, for at most 800 ms in all, to name the host's provider, region and instance type on AWS, Azure and GCP. Where an egress firewall blocks it, nothing else is affected; to skip the request on a cloud host, set `CLOUD_PROVIDER` (and optionally `CLOUD_REGION`, `CLOUD_AVAILABILITY_ZONE`, `HOST_TYPE`, `CLOUD_ACCOUNT_ID`) in the service environment.

## Obtaining the Agent

Contact SenHub support (support@senhub.io) or download from the [GitHub releases page](https://github.com/senhub-io/senhub-agent/releases). You will receive:

- On Windows, the signed MSI installer (`senhub-agent-<version>-amd64.msi`) or the agent ZIP
- On Linux, the agent ZIP for your architecture (see naming convention below)
- A license token (required for premium probes: Citrix, NetScaler, Redfish, etc.)

### Direct download URLs

For a Dockerfile, an air-gapped copy or a configuration-management
recipe, you need the URL rather than a browser. Two sources serve the
same artifacts:

```bash
# GitHub — public, and the one to prefer for a container build
https://github.com/senhub-io/senhub-agent/releases/latest/download/senhub-agent-linux-amd64.zip

# SenHub release server
https://eu-west-1.intake.senhub.io/download/latest/senhub-agent-linux-amd64.zip
```

These `latest` URLs always serve the current release — the GitHub one by
redirect, the SenHub one directly — so a copied command cannot go stale.
Prefer them for a first install. For a build you need to reproduce
later, pin the version instead:

```bash
https://github.com/senhub-io/senhub-agent/releases/download/0.7.4/senhub-agent-linux-amd64.zip
```

!!! warning "Release tags carry no `v` prefix"

    The tag is `0.7.4`, not `v0.7.4`. A pinned URL built with the `v`
    returns 404, which reads like a missing file rather than a wrong
    name — this is the single most common reason a direct download fails.

Substitute the version you want. To discover what is published:

```bash
curl -s https://eu-west-1.intake.senhub.io/releases/releases.json
```

That endpoint lists every stable version, newest first; `latest` is an
alias for the newest. Beta versions are at
`/releases/beta/releases.json`.

!!! note "`/releases` lists, `/download` serves"

    The two are different paths on purpose: `/releases/...` is the
    index, `/download/<version>/...` is where the files are. Do not put
    either of them into `auto_update.url` — that setting is the **base**
    the agent appends to, so a value carrying one of these paths makes
    every derived URL double it. `agent config check` reports this and
    tells you what to write instead.

### Verifying a download

Every artifact is published with a [minisign](https://jedisct1.github.io/minisign/)
signature next to it. Verify before you run it, especially in an
automated build:

```bash
VERSION=0.7.4
BASE=https://github.com/senhub-io/senhub-agent/releases/download/$VERSION
curl -fsSLO "$BASE/senhub-agent-linux-amd64.zip"
curl -fsSLO "$BASE/senhub-agent-linux-amd64.zip.minisig"

minisign -Vm senhub-agent-linux-amd64.zip \
  -P RWRlfkyeLpjI0MjTSfuvT/bDNHHaVJhRirQN8Z8LTAM+n4LKVbpjrlRh
```

That public key is the one the agent itself embeds to verify its own
auto-updates. It is also published as a minisign key file at
`https://packages.senhub.io/releases/minisign.pub` (key id
`D0C8982E9E4C7E65`), so a script can use `minisign -Vm <file> -p minisign.pub`
after downloading it; compare it once with the key above. A stable release also carries a `SHA256SUMS` file, signed
the same way (`SHA256SUMS.minisig`), for tools that check a digest:
verify the list with minisign first, then the archive against it
(`sha256sum -c --ignore-missing SHA256SUMS`). Each release also publishes a manifest with the
checksum, size and signature address of every file, and a stable address
for the newest release of each channel; see
[Downloading and verifying releases](releases.md).

### Release Artifact Naming

Release artifacts are ZIP archives named with dashes between OS and architecture:

| Platform | ZIP filename | Binary inside ZIP |
|----------|-------------|-------------------|
| Windows x86_64 | `senhub-agent-windows-amd64.zip` | `senhub-agent.exe` |
| Linux x86_64 | `senhub-agent-linux-amd64.zip` | `senhub-agent` |
| Linux ARM64 | `senhub-agent-linux-arm64.zip` | `senhub-agent` |

Each ZIP contains a binary already named `senhub-agent` (or `senhub-agent.exe` on Windows). No renaming is needed after extraction.

These three are the platforms the release publishes. The agent also builds and runs on macOS, but no macOS archive is published: it is a development target, and a build from source is the way to get one.

On Windows, the release also ships a Windows Installer package, `senhub-agent-<version>-amd64.msi` (amd64 only), which is the recommended way to install on servers and managed fleets.

## Windows Installation

Two paths are supported on Windows:

- The **MSI installer** — a guided wizard for interactive installs, and a silent, property-driven install for GPO / SCCM / Intune fleets. This is the recommended path.
- The **ZIP + `install` command** — extract the binary and register the service by hand, useful for quick local setups.

### MSI installer (recommended)

The MSI (built with WiX 5.0.2) installs `senhub-agent.exe` into `%ProgramFiles%\SenHub Agent\`, registers and starts the `senhub-agent` Windows service (display name **SenHub Agent**, running as `LocalSystem`, with restart-on-failure recovery), and provisions the configuration on first install.

On first install the MSI runs `senhub-agent config init`, which writes the default multi-file configuration under `%ProgramData%\SenHub\` (`agent.yaml` + `probes.d\` + `strategies.d\`) with no interactive step, and applies any license key, tags or OTLP endpoint you provide. Provisioning is idempotent: an upgrade never overwrites an existing configuration. A genuine uninstall removes `%ProgramData%\SenHub\` in full (see [Uninstallation](#uninstallation)), so a fresh install starts from the installer's inputs.

!!! note "Data directory permissions"
    `%ProgramData%\SenHub\` holds the administration key, the sealed secret store and the license. The installer, `config init` and every start of the agent restrict it to `SYSTEM` and `BUILTIN\Administrators` (full control, inherited by files and subfolders, inheritance from `%ProgramData%` disabled). Without this, the default `%ProgramData%` permissions would let any local user read the configuration. At every start the agent checks the whole folder, not only its top level, and re-applies the restriction to everything under it when any file or subfolder still grants access to local users, so installs upgraded in place are repaired the first time the upgraded agent starts. The agent logs one `Restricted data directory ACL` line, with the number of paths rewritten, when it does. Only the standard `%ProgramData%\SenHub` folder is managed; a custom `--config-path` elsewhere keeps the permissions you give it. Non-administrator accounts can no longer read the files there; verify with `icacls "%ProgramData%\SenHub"`.

!!! note "Signed installer"
    The MSI, the bundled `senhub-agent.exe` and the installer's PowerShell payload are code-signed with an HSM-backed **Certum** code-signing certificate. Windows shows the `SENSOR FACTORY SAS` publisher, and SmartScreen does not raise an unknown-publisher warning. You can confirm the signature with `Get-AuthenticodeSignature .\senhub-agent-<version>-amd64.msi | Format-List` — status `Valid` with the `SENSOR FACTORY SAS` publisher.

#### Interactive install

Double-click `senhub-agent-<version>-amd64.msi` and follow the guided wizard (Welcome → licence agreement → install directory → agent options → ready → progress → finish). With nothing provided, the agent installs in the Core default (local scrape endpoints only, no push).

#### Silent / unattended install

Public MSI properties drive an unattended install from the `msiexec` command line (or an MST for GPO). All are optional; with none set the agent installs in the Core default (local endpoints only, no push).

| Property | Purpose |
|---|---|
| `LICENSE_FILE` | Path to the licence file (`.jwt`), what the wizard's Browse button fills in (local or UNC path) |
| `LICENSE_KEY` | The licence token itself, for scripted installs |
| `TAGS` | Comma-separated `k=v` list applied as host `global_tags` (e.g. `site=paris,env=prod`) |
| `OTLP_ENDPOINT` | Optional collector `host:port` — writes an OTLP push strategy (`strategies.d\10-otlp.yaml`) |
| `ZABBIX_SERVER` | Optional Zabbix server or proxy `host:port` — writes the Zabbix output (`strategies.d\20-zabbix.yaml`); the host then registers in Zabbix at its first contact |
| `ZABBIX_HOST_METADATA` | Host metadata the Zabbix autoregistration action matches (default `senhub-agent`) |
| `HTTP_PORT` | Port of the local HTTP endpoints, PRTG / Web UI / Nagios / Prometheus (default `8080`). For the MSI, an explicit value, including `8080`, is never replaced. A taken explicit port fails the install. Omit it to search for a free port. |
| `DESKTOP_SHORTCUT` | `1` (default) creates a "SenHub Agent Console" desktop shortcut; `0` skips it |
| `AUTO_UPDATE` | `1` (default) turns automatic updates on: the agent applies each new signed MSI itself. `0` leaves the version to your management tool (Intune, SCCM) |
| `INSTALLFOLDER` | Override the install directory (default `%ProgramFiles%\SenHub Agent\`) |
| `ADOPT` | `ADOPT=1` takes over an agent installed outside the MSI (see below) |

Properties are consumed only on first install; they do not overwrite an existing `agent.yaml`.

The guided install (double-click) asks for the licence file, the port, the desktop shortcut and whether to open the web console at the end, all on one page. The console address carries the administration key, generated on the machine and kept sealed, so the wizard does not print it: the desktop shortcut and `senhub-agent console` open it, and `senhub-agent console --print` (as administrator) prints it. The administration key is not the agent key given to PRTG, Nagios or a Prometheus scrape, which only reads metrics.

```bat
msiexec /i senhub-agent-<version>-amd64.msi /qn ^
  LICENSE_KEY=eyJhbGciOi... ^
  TAGS=site=paris,env=prod ^
  OTLP_ENDPOINT=collector.company.com:4317 ^
  /l* %TEMP%\senhub-agent-install.log
```

Core offer, no provisioning:

```bat
msiexec /i senhub-agent-<version>-amd64.msi /qn
```

!!! warning "The license key is a secret"
    A verbose install log (`/l*v`) records property values and custom-action command lines, so a `LICENSE_KEY` passed on the `msiexec` line can appear in that log. When provisioning a license silently, use a non-verbose log level (`/l*`) or omit logging entirely for the install that carries `LICENSE_KEY`; if you must capture a verbose log for troubleshooting, treat it as sensitive and delete it once the install is confirmed. The token equally lands in the deployment tool's job output — scrub it the same way.

For GPO, SCCM and Intune deployment (including the MST transform GPO needs to pass properties), see [Windows: Intune, GPO and SCCM](deploying/windows-intune-gpo.md). Other tools (Ansible, cloud-init, Docker Compose, Helm, Podman) are in [Deploying at scale](deploying/index.md).

#### Adopting an existing agent

If the machine already runs an agent installed **outside** the MSI (a `senhub-agent install`, ZIP or auto-update deploy), the installer detects the foreign service and, by default, stops with a clear message rather than colliding on service creation. Pass `ADOPT=1` to take it over:

```bat
msiexec /i senhub-agent-<version>-amd64.msi /qn ADOPT=1 /l* %TEMP%\senhub-adopt.log
```

`ADOPT=1` stops and deletes the existing service, then installs the MSI-managed one. Configuration under `%ProgramData%\SenHub\` is preserved, so migrating a fleet from a script or auto-update install to MSI management is a single `ADOPT=1` install. An MSI installed by this MSI upgrades cleanly on its own — `ADOPT` is only for foreign installs.

!!! note "Auto-update on MSI installs"
    An MSI-managed install does **not** self-replace its binary. Auto-update is on by default (`AUTO_UPDATE=1`) and applies a **new signed MSI** instead: when an update is available the agent downloads `senhub-agent-<version>-amd64.msi` (`senhub-agent-oss-<version>-amd64.msi` for the open source edition), verifies its signature and that it holds the same edition, and runs `msiexec /i /qn` (a clean MajorUpgrade that preserves `%ProgramData%\SenHub\` and restarts the service). The agent detects the MSI registry marker and switches to this path automatically; a non-MSI (ZIP / script) install keeps the binary self-replace flow. To manage updates yourself instead, install with `AUTO_UPDATE=0` (or disable `auto_update` later) and push new MSIs through your management tool (Intune / SCCM / WSUS). An update never changes the edition. To change it, install the MSI of the other edition by hand.

### ZIP install

We recommend the [MSI installer](#msi-installer-recommended). Use the ZIP only when the MSI cannot be used, and put it in `C:\Program Files\SenHub Agent`.

#### 1. Prepare the binary

Download `senhub-agent-windows-amd64.zip`. Open a PowerShell terminal as Administrator and use:

```powershell
New-Item -ItemType Directory -Force "C:\Program Files\SenHub Agent" | Out-Null
Expand-Archive .\senhub-agent-windows-amd64.zip -DestinationPath "C:\Program Files\SenHub Agent"
```

The ZIP contains `senhub-agent.exe`, already correctly named.

#### 2. Install the service

In the same terminal, run:

```powershell
cd "C:\Program Files\SenHub Agent"
.\senhub-agent.exe install
```

This registers `SenHub Agent` as a Windows Service with automatic restart on failure. A UUID agent key is generated automatically and saved to the configuration file.

The service name (`senhub-agent`) and the data folder (`%ProgramData%\SenHub`) are fixed, so one machine runs one agent. If a `senhub-agent` service from another install is already registered, `install` stops without changing anything and says which way to go: a newer MSI over an MSI install, or `update` or `uninstall` for an agent installed from another folder. Running `install` again from the folder the service already runs from changes nothing, prints that there is nothing to do and exits `3`. A deployment tool that reads any code other than `0` as a failure replays it with `--ok-if-unchanged`, which exits `0` in that case. In a GPO startup script, an SCCM script or an Intune PowerShell script:

```powershell
& "C:\Program Files\SenHub Agent\senhub-agent.exe" install --ok-if-unchanged
```

The MSI needs no flag: `msiexec` over an installed MSI is an upgrade or a repair, and the installer already treats a kept configuration as a success.

To install with HTTPS enabled on the local API:

```powershell
.\senhub-agent.exe install --enable-https --https-port 8443
```

To move an agent already installed from the ZIP in another folder to the MSI, use `ADOPT=1`; see [Adopting an existing agent](#adopting-an-existing-agent). Its configuration in `%ProgramData%\SenHub\` is kept.

#### 3. Start the service

```powershell
.\senhub-agent.exe start
```

#### 4. Verify the installation

```powershell
.\senhub-agent.exe status
```

You can also check the health endpoint:

```powershell
Invoke-WebRequest -Uri "http://localhost:8080/health"
```

Expected response:
```json
{"status":"ok","timestamp":"2026-12-14T10:42:07+01:00","memory_mb":104.8,"version":"0.7.4"}
```

![Windows service running](images/installation/windows-service-running.webp "Services.msc showing SenHub Agent in Running state")

### Log file location

Windows logs are stored at:
```
%ProgramData%\SenHub\logs\senhubagent.log
```

Typically: `C:\ProgramData\SenHub\logs\senhubagent.log`

Log rotation: 10 MB max per file, 5 backup files, 30-day retention, compressed.

## Linux Installation

### 1. Prepare the binary

The ZIP is extracted with `unzip`, which several Linux images do not
carry by default, a clean Ubuntu Server 24.04 among them. Install it
first, or the extract step below fails with `unzip: command not found`:

```bash
# Debian, Ubuntu
sudo apt update && sudo apt install unzip

# RHEL, Rocky Linux, AlmaLinux
sudo dnf install unzip

# openSUSE, SLES
sudo zypper install unzip
```

Download the ZIP for your architecture (`senhub-agent-linux-amd64.zip` or `senhub-agent-linux-arm64.zip`), then extract it:

```bash
sudo mkdir -p /opt/senhub/bin
sudo unzip senhub-agent-linux-amd64.zip -d /opt/senhub/bin/
sudo chmod +x /opt/senhub/bin/senhub-agent
```

The ZIP contains `senhub-agent`, already correctly named.

### 2. Install the service

```bash
sudo /opt/senhub/bin/senhub-agent install
```

This creates and registers a hardened systemd service (`senhub-agent.service`) that runs the agent as a dedicated unprivileged system user (`senhub`, created during install if missing) with every Linux capability dropped except `CAP_NET_RAW`, which lets the ping probes (`icmp_check`, `ping_gateway`, `ping_webapp`) open raw ICMP sockets on a stock Debian or Ubuntu install. It is the same unit the `.deb` and `.rpm` packages ship. The agent empties its ambient capability set at start, so commands it launches (the `exec` probe, scripts) do not inherit it. A UUID agent key is generated automatically and saved to the configuration file, and the configuration and log directories are handed to the `senhub` user.

`install` copies the binary to `/usr/local/bin/senhub-agent` and the service runs that copy; the one you extracted is no longer used, and you may delete `/opt/senhub/bin` once the install has succeeded. Every later command that touches the service, the secret store or the binary runs as root and calls the installed binary by its full path, `sudo /usr/local/bin/senhub-agent ...`. On RHEL, AlmaLinux and Rocky Linux, `sudo` leaves `/usr/local/bin` out of its search path, so `sudo senhub-agent status` answers "command not found" there while `sudo /usr/local/bin/senhub-agent status` works.

To send to Zabbix, give the agent its server once the service is
installed; the running agent picks the output up and the host registers
in Zabbix at its first contact (see [Zabbix](zabbix.md#deploying)):

```bash
sudo /usr/local/bin/senhub-agent config init --zabbix-server zabbix.example.com:10051
```

If a probe needs a privilege the default unit does not grant (for example `snmp_trap` on UDP/162), grant the single capability with a unit drop-in — see [Running the agent least-privilege](https://github.com/senhub-io/senhub-agent/blob/master/docs/admin-guide/LEAST-PRIVILEGE.md). To keep the previous behavior of running the service as root:

```bash
sudo /opt/senhub/bin/senhub-agent install --user root
```

!!! note "Upgrading from an earlier version"
    `install` never touches an existing `senhub-agent.service` unit; it fails with "Init already exists", and existing installs keep running as before. To move an existing install to the hardened unit, refresh the unit in place:

    ```bash
    sudo /usr/local/bin/senhub-agent refresh-unit
    ```

    `refresh-unit` compares the installed unit with the one embedded in the binary, prints the difference, asks for confirmation (`--yes` skips it), then rewrites `/etc/systemd/system/senhub-agent.service` and reloads systemd. It keeps the `User=` / `Group=` the unit already runs as and its `ExecStart` line while that binary still exists, and creates the service user if it is missing. Restart the service afterwards. On Linux hosts with systemd older than 239, `install`, `refresh-unit`, and the refresh done by `update` omit the unit's `SystemCallFilter=` line and report that this protection is absent. If the version cannot be read, the unit keeps the filter and a warning is printed. Before moving a root install to the `senhub` user, review any probe that relied on root (privileged ports, raw sockets) against the per-probe privilege map in the least-privilege guide.

    Do not use `uninstall` followed by `install` for this: `uninstall` deletes the configuration directory, including the sealed secret store and the agent key. Keep that sequence for a host being re-provisioned from scratch.

To install with HTTPS enabled and a custom certificate hostname:

```bash
sudo /opt/senhub/bin/senhub-agent install \
  --enable-https \
  --https-hosts "agent.company.com,192.168.1.100" \
  --https-port 8443
```

### 3. Start the service

```bash
sudo /usr/local/bin/senhub-agent start
```

### 4. Verify the installation

```bash
sudo /usr/local/bin/senhub-agent status
```

Or check the health endpoint:

```bash
curl http://localhost:8080/health
```

### Log file location

Linux logs are stored at:
```
/var/log/senhub-agent/senhubagent.log
```

If this directory is not writable, logs fall back to the binary directory.

Log rotation: 10 MB max per file, 5 backup files, 30-day retention, compressed.

### Install from packages

The agent is also available as a `.deb` (Debian, Ubuntu) and an `.rpm` (RHEL, Rocky Linux, openSUSE) for amd64 and arm64, in two editions. Download the file for your edition, distribution and architecture, then install it with your package manager:

| Edition | Package name | Choose it when |
|---------|--------------|----------------|
| Open source | `senhub-agent-oss` | You use the Core probes (OS and host, logs, network checks, applications, databases and brokers). Licensed under Apache-2.0. |
| Full | `senhub-agent` | You use the paid probes (Citrix, NetScaler, Veeam, Redfish and the other deep vendor probes), with a license token. |

Both editions install the same files and the same service, so only one can be installed at a time.

```bash
# Debian, Ubuntu
sudo apt install ./senhub-agent-oss_<version>-1_amd64.deb

# RHEL, Rocky Linux, AlmaLinux
sudo dnf install ./senhub-agent-oss-<version>-1.x86_64.rpm

# openSUSE, SLES
sudo zypper install --allow-unsigned-rpm ./senhub-agent-oss-<version>-1.x86_64.rpm
```

For the full edition, use the `senhub-agent` file in the same commands. A beta carries its number after a tilde, for example `senhub-agent-oss_0.6.2~beta.1-1_amd64.deb`: the package manager sorts `0.6.2~beta.1` and `0.6.2~beta.2` before the final `0.6.2`, so the release replaces its betas as an ordinary upgrade.

#### Switching edition

Install the other edition in place of the installed one. The service restarts on the new package, and your configuration, agent key, secrets and data are kept. Switching in either direction works the same way. On Debian and Ubuntu one install command does it; on the rpm distributions the two editions conflict, so the switch is an explicit swap.

```bash
# from the open source edition to the full edition
sudo apt install ./senhub-agent_<version>-1_amd64.deb                          # Debian, Ubuntu
sudo dnf swap senhub-agent-oss ./senhub-agent-<version>-1.x86_64.rpm            # RHEL, Rocky Linux, AlmaLinux
sudo zypper install --force-resolution ./senhub-agent-<version>-1.x86_64.rpm    # openSUSE, SLES
```

From the package repositories, use the package name instead of the file: `sudo dnf swap senhub-agent-oss senhub-agent` or `sudo zypper install --force-resolution senhub-agent`. Going back uses the same commands with the names exchanged.

The package creates the `senhub` service user, installs the binary at `/usr/bin/senhub-agent` and the hardened `senhub-agent.service` unit, writes the default configuration to `/etc/senhub-agent/` with a key of its own for this host, and starts the service. It does not run `senhub-agent install`; do not run both.

- **Upgrade**: install the newer file the same way. Your edits to the configuration are kept and the service restarts on the new binary.
- **Version**: the package manager owns it. `auto_update` is `false` in the packaged configuration, so the agent never replaces itself; leave it that way.
- **Removal**: `sudo apt remove senhub-agent-oss` (or `dnf remove`, `zypper remove`; use the package name of your edition) stops and disables the service and keeps `/etc/senhub-agent`, `/var/lib/senhub-agent` and the logs. `sudo apt purge senhub-agent-oss` also deletes them, and the `senhub` user.

- **Host already installed with `senhub-agent install`**: installing the package takes over. It stops the service, removes the unit in `/etc/systemd/system` and the binary in `/usr/local/bin` (a copy is kept as `/var/lib/senhub-agent/senhub-agent.pre-package`), and starts the packaged service. Your configuration, agent key, secrets and data are not touched. The reverse (going back from a package to `install`) is not supported: remove the package first, then install from the ZIP.

#### When port 8080 is taken

On a first Linux or Windows installation, the agent uses `127.0.0.1:8080` when no port was chosen. If `8080` is taken, it uses the first free port from `8081` to `8089` on the same address. A program listening on `0.0.0.0` or `[::]` also holds the port. Linux prints the port. On Windows, the MSI writes it to `%ProgramData%\SenHub\strategies.d\00-http.yaml` with a comment and records it in the install log. The agent log shows it at each start, and `senhub-agent doctor` shows it too. The last page of the Windows wizard shows the port written in the configuration when it is not `8080`. If it cannot be read, the page says where to find it. The console shortcut opens the correct port.

The port is saved with a comment in `strategies.d/00-http.yaml`.

With `dnf -q` or `zypper -q`, the package manager hides the installer's messages, so the chosen port is not displayed. See it in the agent log (`journalctl -u senhub-agent`) or with `senhub-agent doctor`. If all ten ports are taken on Linux, the installation stops before installing anything. Free a port, or write `/etc/senhub-agent/strategies.d/00-http.yaml` with another port first. On Windows, the MSI fails with exit code `1603` and rolls back. The reason is in the install log.

```bash
sudo grep port: /etc/senhub-agent/strategies.d/00-http.yaml
sudo senhub-agent config set http.port 9080
```

Use the second command to pick another port. Use `senhub-agent config choose-http-port` to run the same search by hand.

An upgrade, reinstallation, or edition switch never changes the port. A file you wrote is never changed. If its port is taken, the installation says so.

If another process takes the port later, the agent cannot start. See [Port already in use](troubleshooting.md#port-already-in-use).

#### Install from the package repositories

Signed APT and YUM/DNF/Zypper repositories are served at `https://packages.senhub.io`. Two channels exist, `stable` (final releases) and `beta` (pre-releases, `X.Y.Z~beta.N`); pick one per machine. The commands below follow `stable`; replace `stable` by `beta` in them to follow pre-releases. The same page, <https://packages.senhub.io>, carries these commands for both channels. The package names are the ones of the table above: `senhub-agent-oss` (open source edition) and `senhub-agent` (full edition).

The signing key is served at `https://packages.senhub.io/gpg.key`; its fingerprint is printed on the repository page. The repository metadata is signed with it. Each `.rpm` is signed too. A `.deb` has no signature of its own. The signed index carries its hash, and apt checks it.

Debian, Ubuntu:

```bash
sudo install -d -m 0755 /etc/apt/keyrings
curl -fsSL https://packages.senhub.io/gpg.key | sudo gpg --dearmor --yes -o /etc/apt/keyrings/senhub.gpg
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/senhub.gpg] https://packages.senhub.io/apt stable main" | sudo tee /etc/apt/sources.list.d/senhub.list
sudo apt update
sudo apt install senhub-agent-oss
```

RHEL, Rocky Linux, AlmaLinux, Fedora:

```bash
sudo curl -fsSLo /etc/yum.repos.d/senhub.repo https://packages.senhub.io/rpm/stable/senhub.repo
sudo dnf install senhub-agent-oss
```

openSUSE, SLES:

```bash
sudo rpm --import https://packages.senhub.io/gpg.key
sudo curl -fsSLo /etc/zypp/repos.d/senhub.repo https://packages.senhub.io/rpm/stable/senhub-zypper.repo
sudo zypper refresh
sudo zypper install senhub-agent-oss
```

For the full edition, install `senhub-agent` instead. Updates then arrive with the system's own updates (`apt upgrade`, `dnf upgrade`, `zypper update`).

#### The root update unit

The `.deb` and `.rpm` packages ship a second, small systemd unit pair, `senhub-agent-update.path` and `senhub-agent-update.service`, enabled at install. The service itself runs as the unprivileged `senhub` user and cannot replace `/usr/bin/senhub-agent`. When a version has to be installed, either because a fleet server asked for it ([updates driven by the server](opamp.md#updates-driven-by-the-server-v2)) or because a new version failed to start and the agent must return to the previous one, the service only writes the wanted version, and nothing else, to `/var/lib/senhub-agent/update-request/request`. The path unit sees the file and starts the root service, which runs `senhub-agent update-apply`.

A unit change that comes with a new version reaches a package install only through the package manager: the root update unit replaces the binary, not the unit file. A deb or rpm install that a fleet server brings to 0.7.4 from an earlier version therefore keeps the previous unit, without `CAP_NET_RAW`, and the ping probes say so in their error. Upgrade the package once (`apt install senhub-agent`, `dnf upgrade senhub-agent`). From 0.7.4 on, the root update unit also writes the unit changes a new version needs as a drop-in, `/etc/systemd/system/senhub-agent.service.d/10-senhub-agent.conf`, then reloads systemd; a file of yours in that directory that sorts later still wins.

What the root service may do:

- It reads the request only when it is a regular file owned by `senhub`, not writable by anyone else, not a symbolic link, and holds nothing but a version in the form `X.Y.Z` or `X.Y.Z-beta.N`. Anything else is refused. The request is deleted whatever the outcome.
- It installs only a version strictly higher than the installed one. Going back to an older version is a package manager operation (`apt install senhub-agent-oss=<version>`, `dnf downgrade`), never a request to this unit; a fleet server asking for a lower version on a `.deb` or `.rpm` install is answered `downgrade_not_allowed`, or `not_replaceable` when it allows the downgrade.
- It picks the archive from the package that owns `/usr/bin/senhub-agent`: `senhub-agent-oss` is updated from the open source archive, `senhub-agent` from the full edition one. A binary no known package owns is refused.
- It fetches the signed version list of the channel from the SenHub release server (the address built into the agent; the `url` setting is not used), checks its signature, channel and freshness, and refuses a version the list does not publish.
- It downloads the archive, checks its minisign signature against the key built into the agent, replaces `/usr/bin/senhub-agent` (keeping the previous binary beside it for the automatic rollback), and restarts the service. If the new version does not start, the previous one is put back. When a new version never confirms itself, the service can also ask for a rollback, which carries no version: the unit honours it only for an install it made itself, within ten minutes, while the boot check of that install is still pending, and puts back the copy it kept.
- It runs with a read-only system except `/usr/bin` and `/var/lib/senhub-agent`, no network family besides IP and Unix sockets, two capabilities, and a generous systemd start limit (120 starts an hour) that a timer clears every hour, so the path unit is never left failed. The real limit is in `update-apply`, which deletes whatever the service put at the request path, a directory and its content included, without following a link, and: more than six attempts in the last hour are refused with the reason `rate_limited`, a rollback request excepted, and the window recovers by itself. Each run reports its outcome to the service in `/var/lib/senhub-agent/update-result.json` (version, `installed`, `refused` or `rolled_back`, reason, time); a refusal then shows as `senhub.update.state=failed` with that reason and one warning in the agent log.

Every request and every refusal is written to the journal: `journalctl -u senhub-agent-update.service`.

The binary is replaced in place, so `dpkg` or `rpm` keeps recording the version that was installed from the package until the next package upgrade, which overwrites the binary. To keep the package manager as the only way to change the version, disable the unit:

```bash
sudo systemctl disable --now senhub-agent-update.path
```

A `.deb` or `.rpm` install then answers a version pushed by a fleet server with `not_replaceable`, and a failed update is not rolled back by itself (the log gives the command to run). An upgrade of the package does not enable the unit again.

## Installation Options

The `install` command accepts the following options:

### Configuration

| Flag | Default | Description |
|------|---------|-------------|
| `--config-path PATH` | OS canonical path | Path to the configuration file |
| `--user USER` | `senhub` | System user the installed Linux service runs as. Use `root` to keep the legacy root unit. Ignored on Windows and macOS. |

### HTTPS / TLS

| Flag | Default | Description |
|------|---------|-------------|
| `--http-port PORT` | `8080` | HTTP listening port (PRTG / Web UI / Nagios / Prometheus endpoints) |
| `--enable-https` | disabled | Enable HTTPS on the agent API |
| `--https-port PORT` | `8443` | HTTPS listening port |
| `--https-hosts HOSTS` | `localhost,127.0.0.1` | Hostnames for the auto-generated certificate (comma-separated) |
| `--cert-file PATH` | auto-generated | Path to a custom TLS certificate file |
| `--key-file PATH` | auto-generated | Path to a custom TLS private key file |
| `--min-tls-version VER` | `1.2` | Minimum TLS version (1.2 or 1.3) |

### Logging

| Flag | Description |
|------|-------------|
| `--verbose` or `-v` | Enable verbose logging for all modules |
| `--filter MODULES` | Filter debug logs by module prefix (implies verbose). Example: `--filter probe.veeam` |

## What Happens During Installation

When you run `senhub-agent install`, the agent:

1. Checks for administrator/root privileges (required on Windows and Linux)
2. On Linux: creates the dedicated `senhub` system user and group if they do not exist (skipped with `--user root`)
3. Registers the system service (`SenHub Agent` on Windows, the hardened `senhub-agent.service` running as `senhub` on Linux)
4. Configures automatic restart on failure
5. Generates the **multi-file configuration layout** at the OS canonical path: a globals-only `agent.yaml` plus sibling `probes.d/` and `strategies.d/` directories prefilled with sane defaults (host probes + HTTP strategy). A fresh UUID is generated for the agent key.
6. If `--enable-https` is specified: creates a `certs/` directory with a self-signed certificate and private key (valid for 365 days), and configures the HTTP strategy fragment to use them.
7. On Linux: hands the configuration, log and certificate files to the service user so the unprivileged daemon can read them.

The Windows MSI installs the same service and configuration layout, driving the provisioning step through `config init` instead of an interactive `install` (see [MSI installer](#msi-installer-recommended) above).

### Files Created

| File | Permissions | Description |
|------|-------------|-------------|
| `agent.yaml` | `0600` (owner only) | Globals only (agent identity, auto-update, cache). At the OS canonical path. |
| `probes.d/00-host.yaml` | `0600` (owner only) | Default host probes: cpu, memory, network, logicaldisk. |
| `strategies.d/00-http.yaml` | `0600` (owner only) | Default HTTP strategy (PRTG / Web / Nagios on 127.0.0.1:8080). |
| `certs/agent-cert.pem` | `0600` (owner only) | TLS certificate (if HTTPS enabled). |
| `certs/agent-key.pem` | `0600` (owner only) | TLS private key (if HTTPS enabled). |

Add additional probes by creating new fragment files under `probes.d/` (e.g. `10-mysql.yaml` — files load alphabetically). Add another strategy by creating a new file under `strategies.d/` with exactly one top-level key (the strategy name). Disable any fragment by renaming it to `*.disabled` — no deletion required. The agent watches both directories with fsnotify, so add/modify/remove reloads automatically without a restart.

### Migrating an existing monolithic install

If you upgraded from a pre-0.2.x agent that used the single-file `agent-config.yaml` layout, the agent keeps loading it transparently — no immediate action required. To move to the multi-file layout cleanly:

```bash
sudo /usr/local/bin/senhub-agent config migrate /etc/senhub-agent/agent-config.yaml
```

The command takes a timestamped backup of the original, splits globals into `agent.yaml`, probes into `probes.d/00-host.yaml`, and strategies into per-strategy files under `strategies.d/`. It then verifies the post-split data matches the original (and restores the backup on any mismatch). Comments from the monolithic file are NOT carried into the fragments — they live in the backup for reference. The command is idempotent: running it on an already-multi-file install reports "nothing to do" and exits 0.

## Service Management Commands

The agent binary provides built-in service management. On Linux, run these as root with the full path of the installed binary (`sudo /usr/local/bin/senhub-agent ...`); on Windows, from an elevated prompt.

| Command | Description |
|---------|-------------|
| `senhub-agent install` | Install the system service |
| `senhub-agent uninstall` | Remove the system service and delete the configuration directory, including the sealed secret store and the agent key (irreversible) |
| `senhub-agent refresh-unit` | Linux: bring the installed systemd unit up to date with this binary (`--yes` skips the confirmation) |
| `senhub-agent start` | Start the service |
| `senhub-agent stop` | Stop the service |
| `senhub-agent restart` | Restart the service |
| `senhub-agent status` | Show service status, health, and resource usage |
| `senhub-agent status --otlp` | Same as above, plus a block showing the OTLP push pipeline self-metrics |
| `senhub-agent version` | Show agent version and build information |
| `senhub-agent run` | Run interactively in console mode (for debugging) |
| `senhub-agent config check` | Validate configuration file |
| `senhub-agent update` | Check for updates |
| `senhub-agent update --list` | List available versions |
| `senhub-agent update VERSION` | Install a specific version |

### Console Mode

The `run` command starts the agent interactively in the foreground (not as a service). This is useful for debugging:

```bash
sudo /usr/local/bin/senhub-agent run
sudo /usr/local/bin/senhub-agent run --verbose
sudo /usr/local/bin/senhub-agent run --filter probe.veeam
```

All logs are printed to the console. Press Ctrl+C to stop.

Use `--filter` to limit debug output to specific modules (see [CLI Reference](cli.md)).

### Reaching the web console on a headless server

`senhub-agent console --print` prints the console address, of the form
`http://localhost:8080/web/{admin-key}/dashboard`:

```bash
sudo /usr/local/bin/senhub-agent console --print
```

The agent binds that HTTP endpoint to 127.0.0.1:8080 on its own host, so
on a server without a desktop the printed address opens nothing. Forward
the port over SSH from the workstation you browse from:

```bash
ssh -L 8080:127.0.0.1:8080 user@agent-host
```

With the tunnel open, paste the printed address into your own browser
unchanged. If port 8080 is already taken on your workstation, forward
any free local port and change the port in the address to match.

!!! warning "The address carries the administration key"

    The printed URL embeds the administration key, which grants access to
    the console — treat it as a credential rather than a bookmark to pass
    around.

### Updating the Agent

Check for available updates:

```bash
sudo /usr/local/bin/senhub-agent update --list
```

Install a specific version, named as `update --list` prints it:

```bash
sudo /usr/local/bin/senhub-agent update <version>
```

!!! warning "A version named by hand can go backwards"

    `update` installs the version you name, older ones included. Copying
    a version number out of a document downgrades an agent that is
    already ahead of it, so take the number from `update --list` on the
    host you are updating. An MSI-managed Windows install cannot go
    backwards in place, so `update` refuses an older version there and
    says so; uninstall the agent, then install the older MSI.

On an MSI-managed Windows install, auto-update applies a new signed MSI rather than swapping the binary in place — see the note under [MSI installer](#msi-installer-recommended).

#### Open source agents in version 0.7.4 or earlier

The updater in version 0.7.4 or earlier downloads the full edition's file. An open source agent becomes the full edition at its next update. From version 0.7.5, an update keeps the edition. The old updater makes the decision. Therefore, an update from 0.7.4 or earlier to 0.7.5 or later still changes the edition.

On Windows with MSI or ZIP, the change happens by itself at the next stable version when `auto_update.enabled` is `true` in `agent.yaml`. It also happens when a user runs `senhub-agent update`. The MSI turns automatic updates on by default from version 0.7.2.

On Linux installed from the ZIP archive, the service never updates by itself. It only reports a new version. The change happens only when a user runs `senhub-agent update`. The package manager updates .deb and .rpm packages, so this problem does not affect them.

To tell which edition runs, run `senhub-agent version` and compare its two commits. In the open source edition, `commit` starts with the value of `Core commit`. In the full edition, the two are different.

**To avoid it**

1. Do not run `senhub-agent update` on the affected agent.
2. Set `auto_update.enabled` to `false` in `C:\ProgramData\SenHub\agent.yaml` on Windows or `/etc/senhub-agent/agent.yaml` on Linux:

    ```yaml
    auto_update:
      enabled: false
    ```

3. Restart the service. On Windows, run `Restart-Service senhub-agent`. On Linux, run `sudo systemctl restart senhub-agent`.
4. Install the open source file of version 0.7.5 or later by hand. Use the matching tab below. Use the MSI way only for an agent installed by MSI. Use the ZIP way only for an agent installed from ZIP. Do not mix them.
5. If you want automatic updates on Windows, set `auto_update.enabled` back to `true` in `agent.yaml` and restart the service.

**To go back to the open source edition**

Install the open source file of the same version as the running agent or of a newer one. Use version 0.7.5 or later. Follow the same steps and use the matching tab below. Never uninstall first: uninstalling deletes the configuration folder.

Replace `<version>` with `0.7.5` or later. Check the signature as in [Verifying a download](#verifying-a-download).

=== "Windows, MSI"

    Run these commands in elevated PowerShell:

    ```powershell
    $version = "<version>"
    $msi = "senhub-agent-oss-$version-amd64.msi"
    Invoke-WebRequest "https://github.com/senhub-io/senhub-agent/releases/download/$version/$msi" -OutFile $msi
    Start-Process msiexec -Wait -ArgumentList "/i", $msi, "/qn", "/l*", "$env:TEMP\senhub-agent-install.log"
    & "$env:ProgramFiles\SenHub Agent\senhub-agent.exe" version
    ```

=== "Windows, ZIP"

    Run these commands in elevated PowerShell, in the folder that holds `senhub-agent.exe`:

    ```powershell
    $version = "<version>"
    Invoke-WebRequest "https://github.com/senhub-io/senhub-agent/releases/download/$version/senhub-agent-oss-windows-amd64.zip" -OutFile senhub-agent-oss.zip
    Expand-Archive senhub-agent-oss.zip -DestinationPath oss
    .\senhub-agent.exe stop
    Copy-Item oss\senhub-agent.exe, oss\senhub-console.exe . -Force
    .\senhub-agent.exe start
    .\senhub-agent.exe version
    ```

=== "Linux, ZIP archive"

    On arm64, replace `amd64` with `arm64`.

    ```bash
    version="<version>"
    curl -fLO "https://github.com/senhub-io/senhub-agent/releases/download/$version/senhub-agent-oss-linux-amd64.zip"
    unzip senhub-agent-oss-linux-amd64.zip -d senhub-agent-oss
    sudo /usr/local/bin/senhub-agent stop
    sudo install -m 0755 -o root -g root senhub-agent-oss/senhub-agent /usr/local/bin/senhub-agent
    sudo /usr/local/bin/senhub-agent start
    sudo /usr/local/bin/senhub-agent version
    ```

The full edition runs with the same configuration. Without a licence, its paid probes stay locked. The change and the return keep configuration, the agent key, the HTTP port and the licence. Neither installation touches the configuration folder.

#### Upgrading from the ZIP

Each ZIP carries a `README.txt` with these commands. A machine installed by the MSI or by a `.deb`/`.rpm` package is upgraded the same way it was installed (a newer MSI over the older one, or the package manager), never from the ZIP. A machine installed from the ZIP without access to the release server is upgraded by replacing the binary while the service is stopped; the configuration is kept.

Windows, from an elevated PowerShell in the install folder:

```powershell
.\senhub-agent.exe stop
# copy the new senhub-agent.exe and senhub-console.exe over the old ones
.\senhub-agent.exe start
.\senhub-agent.exe version
```

Linux:

```bash
sudo /usr/local/bin/senhub-agent stop
sudo install -m 0755 -o root -g root ./senhub-agent /usr/local/bin/senhub-agent
sudo /usr/local/bin/senhub-agent start
sudo /usr/local/bin/senhub-agent version
```

#### Going back to an earlier version on Windows

The MSI does not downgrade. Installing an older MSI over a newer one fails with code 1603 and "A newer version of SenHub Agent is already installed", and leaves the installed agent and `%ProgramData%\SenHub\` untouched. Two ways back exist.

Uninstall, then install the older MSI. Uninstalling deletes `%ProgramData%\SenHub\`, the agent key and the sealed secret store included, so copy that folder first and restore it once the older version is installed:

```powershell
Stop-Service senhub-agent
Copy-Item -Recurse C:\ProgramData\SenHub C:\SenHub-backup
msiexec /x senhub-agent-<newer-version>-amd64.msi /qn
msiexec /i senhub-agent-<older-version>-amd64.msi /qn
Stop-Service senhub-agent
Remove-Item -Recurse -Force C:\ProgramData\SenHub
Copy-Item -Recurse C:\SenHub-backup C:\ProgramData\SenHub
Start-Service senhub-agent
```

The copy holds the agent key and the secrets: delete it once the agent runs. The agent key does not change, so PRTG and the other consumers need no change.

Or replace the binaries with the older version's ZIP. Stop the service, copy the older `senhub-agent.exe` and `senhub-console.exe` over the installed ones in `C:\Program Files\SenHub Agent\`, and start the service again. The configuration is kept. Windows still lists the newer MSI version, so the next upgrade needs an MSI newer than that one. If `auto_update.enabled` is `true`, set it to `false` while the older binary runs, or the agent installs the newer MSI again.

Either way, the older agent loads the configuration only if it supports its `config_version` (see [Config versions](configuration.md#config-versions)).

## Post-Installation Checklist

After installing and starting the agent, verify the following:

1. The service is running: `sudo /usr/local/bin/senhub-agent status` (Linux) or `.\senhub-agent.exe status` from an elevated prompt (Windows)
2. The health endpoint responds: `curl http://localhost:8080/health`
3. The web console is accessible: `sudo /usr/local/bin/senhub-agent console --print` prints its address, `http://localhost:8080/web/{admin-key}/dashboard`, which carries the administration key
4. Probes are collecting metrics: check the probes endpoint `curl http://localhost:8080/api/{key}/info/probes`, where `{key}` is the agent key (`sudo /usr/local/bin/senhub-agent key show`)
5. The log file exists and is being written to

## Next Steps

After installation:

1. Configure your monitoring probes (see [Configuration](configuration.md))
2. Activate your license if you have premium probes (see License section in [Configuration](configuration.md))
3. Set up HTTPS if required (see [HTTP/HTTPS Configuration](http-https.md))
4. Configure your monitoring system (PRTG, Nagios) to collect metrics (see [Web console](web-interface.md))

## Uninstallation

**Windows (MSI install):**
```bat
msiexec /x senhub-agent-<version>-amd64.msi /qn
```

Or use **Apps & features** / **Programs and Features** interactively.

Uninstalling removes the whole `%ProgramData%\SenHub\` tree — configuration, sealed secret store, license, and the transient `logs\` and `update\` folders — so removing the product leaves the machine clean, whether you uninstall from **Apps & features** or with `msiexec /x`. A later fresh install then starts from the installer's inputs (licence, port) rather than a stale kept configuration.

This is not recoverable. To move a host to a newer version while keeping its licence and configuration, **upgrade in place** (install the newer MSI over the older one) instead of uninstalling: an in-place major upgrade preserves everything under `%ProgramData%\SenHub\`.

`PURGE_DATA` is accepted for backward compatibility but no longer changes anything, since a genuine uninstall already removes the full tree.

**Windows (ZIP install):**
```powershell
.\senhub-agent.exe stop
.\senhub-agent.exe uninstall
cd \
Remove-Item -Recurse -Force "C:\Program Files\SenHub Agent"
```

`uninstall` does not delete the folder the ZIP was extracted to: the running binary cannot remove itself. Delete it by hand once the service is gone, as above. Use the folder of your own install if it is another one.

**Linux:**
```bash
sudo /usr/local/bin/senhub-agent stop
sudo /usr/local/bin/senhub-agent uninstall
```

The `uninstall` command asks for confirmation (`--yes` skips it), stops the service, removes the service registration, and deletes the whole configuration directory: `agent.yaml`, `probes.d/`, `strategies.d/`, `certs/`, the logs and the sealed secret store, which holds the agent key and every credential the agent sealed.

!!! warning "Uninstall is irreversible"
    Sealed values cannot be recovered after `uninstall`, and a later `install` generates a new agent key, so PRTG sensors and Nagios checks that carry the old key, and a licence bound to it, stop matching. Use `uninstall` only on a host being re-provisioned. To update the systemd unit of an existing install, use `refresh-unit` instead (see the upgrade note under [Linux Installation](#linux-installation)).
