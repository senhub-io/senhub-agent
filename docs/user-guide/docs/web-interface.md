# Web console

SenHub Agent ships a web console. It answers the questions an operator asks in the order they ask them: is the agent running, what does it collect, where does the data go, and what URL does the poller need.

## Opening the console

The console is served by the `http` output on the agent's port. Open:

```
http://agent-server:8080/web/{admin-key}/
```

Replace `agent-server` with the address of the machine running the agent and `{admin-key}` with the administration key, the `admin_key` of the `http` output. `senhub-agent console --print`, run as root or administrator, prints the full address with that key in it; on Windows the installer creates a Start Menu shortcut that opens the console directly. `senhub-agent key show` prints the agent key, which only reads metrics and does not open the console. With HTTPS enabled, use `https://` and the HTTPS port (8443 by default).

The console requires the `web` endpoint of the `http` output and an
administration key. **The agent generates that key by itself** on the
first start that finds none, so an upgraded installation keeps working
without anyone touching its configuration:

```yaml
http:
  port: 8080
  bind_address: "127.0.0.1"
  endpoints: ["prtg", "web", "nagios", "prometheus"]
  admin_key: "${secret:http.admin_key}"
```

The agent mints the key at first start and seals it in the operating
system's secret store under the name `http.admin_key`; the `http`
fragment holds only the reference shown above. If you set your own key,
any secret name works. For instance, `senhub-agent secret set
http.admin_key`, then `admin_key: "${secret:http.admin_key}"`.

## The key that reads and the key that changes

The agent key is what you give a monitoring tool to read this agent —
PRTG, Nagios, a Prometheus scrape. It travels in the URL, so it ends up
in the access log of every machine between the poller and the agent.

The console does not read: it edits probes and outputs, tests them with
live credentials, changes log levels and clears the cache. So it answers
`admin_key` and nothing else, and the address you open it with carries
that key: `http://agent-server:8080/web/{admin-key}/dashboard`.

The administration key also reads, so one key is enough to use the
console. The reverse is not true: the key in your PRTG sensor opens the
metrics and stops there.

The Windows desktop and Start Menu shortcuts keep working across the
change: they name the agent, not the key, and `senhub-agent console`
resolves the right one. An address you bookmarked by hand does not — it
carries the old key. Take a fresh one from the shortcut or from
`senhub-agent console --print`.

**Without `admin_key`, the console is not served** — its addresses answer
404 rather than asking for a key nobody has. An agent installed to feed
PRTG or Nagios therefore exposes nothing that can change it. Your
pollers are unaffected either way. If the key is added while the agent runs, the agent serves the console from the next configuration reload.

**Rotating or removing the key.** After a configuration reload, the new key is served at once, with no restart: the old key now answers 401. If you remove `admin_key` and reload, the administration routes are no longer served and answer 404, exactly as on an agent that never had a key. Readers holding the agent key are unaffected in both cases.

**Where the key goes after you open the console.** Opening `/web/{admin-key}/` once sets a cookie named `senhub_console` (`HttpOnly`, `SameSite=Strict`, `Secure` when the console is served over HTTPS) and redirects you to the same page at `/web/_/...`. From then on the address bar, the browser history and any `Referer` header carry `_` instead of the key, and the console calls the agent without the key in the URL. The cookie holds a value derived from the key, not the key itself, and a rotated key invalidates it. Close the browser or clear its cookies and you open the link from `console --print` again. Console pages are sent with `Referrer-Policy: no-referrer`.

A script can do the same with a header instead of a cookie:

```bash
curl -H "Authorization: Bearer $ADMIN_KEY" http://agent-server:8080/api/_/config/probes
```

The older form with the key in the path (`/api/{admin-key}/...`) still works, so existing scripts are unaffected; it is the form to avoid, because the key then appears in logs along the way. A state-changing request that is authenticated only by the cookie is refused with 403 unless the browser says it comes from the console's own origin (`Sec-Fetch-Site` or `Origin`); requests that use the header need no such check. The agent key in PRTG, Nagios and Prometheus URLs is not affected by any of this.

The header of every page shows the host name, the agent's state, its version and its uptime, so you can see that the agent runs without leaving the page you are on. The menu has five entries: Overview, Probes, Outputs, Settings and Docs. Docs opens this documentation on [agent.senhub.io](https://agent.senhub.io/docs); the API reference embedded in the agent remains available at `/web/{admin-key}/docs`.

## Locking the console

The administration key can change anything the console can. Where the
configuration is managed elsewhere (Ansible, a deployment pipeline, a
fleet manager), you can take that away from the console while keeping it
for reading. Two settings of the `http` output do it, in
`strategies.d/00-http.yaml`:

```yaml
http:
  console:
    read_only: false    # true: the console and its API change nothing
    allow_exec: true    # false: no write may make the agent run a program
```

Both defaults are the behaviour of earlier versions.

| Setting | Effect |
|---|---|
| `read_only: true` | Every route that changes the agent answers `403` with the code `console_read_only`: probe create, update and delete, output create, update and delete, the settings (port, bind address, licence), the governance block, log levels and the cache clear. Reading stays open, and so does checking a configuration against its schema and its parser. A test that connects (the output and probe Test buttons, connectivity validation) is refused as well: it would make the agent reach a destination the caller chose. The pages hide their Save, Add, Enable and Delete controls and show a note saying why. |
| `allow_exec: false` | Writes work as usual except those that make the agent run a program: a probe of type `exec`, and a program path such as `smartctl_path` of `smart`, `ipmitool_path` of `ipmi`, `chronyc_path`, `varnishstat_path` or `nvidia_smi_path` that differs from its default. A path the file already sets stays in place: you can edit the rest of that probe, not the path. The connectivity and metric tests of such a probe are refused too, because they start it. A refused write answers `403` and says which setting. |


A read-only console also refuses to start a probe the caller describes,
since that is how a program path would otherwise be reached.

In every mode, a stored credential stays with the address it was saved
with. When a connection test, or a save of an existing probe or output,
changes the address (endpoint, server, URL, host and the like) from what the
file holds, the stored secrets are not reused: the request must carry the
credentials itself, otherwise the output test and both saves answer `400`
saying so, and the probe test reports the error. The forms show a hint next
to the stored credential as soon as an address field is edited. With the
address unchanged, stored secrets are kept as before.

The `console` block can only be set in the file. The console and its API
refuse to change it: a request that rewrites the `http` output with a
different block answers `403` (`console_policy_file_only`), and one that
leaves it out keeps what the file holds. Removing the block from the file
restores the defaults at the next reload. A block that cannot be read, a
misspelt key or a value that is not `true` or `false`, leaves the console
read-only until it is corrected, and `senhub-agent config check` reports it
as an error.

`senhub-agent config check` prints the effective mode (`Console mode:
full`, `no-exec` or `read-only`), and `senhub-agent doctor` repeats it as
`config.console`. The running agent also reports it in `console` of
`/api/{key}/info/system`.

## Overview

The Overview is the landing page.

![Overview](images/web-interface/overview.webp "Overview with the getting-started steps, the probe and output summaries, the agent, the licence and the recent events")

- **Getting started** lists four steps and computes their state from the agent: the agent runs, probes are configured, data is sent somewhere, the poller has its sensor URL. The current step is highlighted and carries the link that resolves it. Hide it once you are done; it disappears on its own when every step is complete.
- **Probes** is a compact table of the configured probes, the ones needing attention first, with their state, the number of series they hold and the time of their last collection. Probes whose target is down are counted on their own, not under "running". A probe whose interval a remote management server changed shows the interval it runs at, marked remote, with the file's value beside it.
- **Outputs** lists every output with its state and the action that matters: build a sensor URL for the HTTP output, edit a push output, enable a disabled one.
- **Agent** merges the former status, health and resources cards: version, host, instance ID, uptime, port, configuration path, memory, CPU, goroutines and cache size. Memory is the resident set the operating system charges to the agent, CPU its share of the whole machine over the last interval; both are asked of the operating system at each refresh. A warning appears when the configuration watch is off, because edits made by hand then need a restart.
- **Licence** shows the tier, the expiry date, how many probe types are available and how many need a licence, and the agent key with a copy button. The Settings page gathers the identifiers and the licence in full.
- **Recent events** shows the last transitions: a probe that started failing or recovered, an output that could not start, a save made from the console, a configuration reloaded from disk. The agent keeps the last fifty in memory; they do not survive a restart.
- **Series exported** appears with a build that meters series. It gives the series exported within the last hour, which is what a time-series backend sizes and bills on: the total per output, the ten probes holding the most, and the series created since the agent started. When the tracker has reached its memory bound the counts are a floor, and a warning says so. Series are counted on OTLP outputs only: when none has exported within the hour, for instance on an agent that only answers PRTG or Prometheus, the card says so in one line; a build without metering shows a line naming the edition. Both give the number of series in the cache.

The page refreshes every thirty seconds.

## Probes

The Probes page lists what the agent collects and lets you add, edit, enable, disable and delete probe instances without editing YAML on the server.

![Probes list](images/web-interface/probes.webp "Probes list with states, intervals, series counts and last runs")

### The list

Each row shows the probe's name, its type, its state (running, target down, failing with the reason, starting, disabled, not licensed, or not on this platform), its interval, the number of series it holds and the time of its last collection. A probe that collects while the system it reads does not answer is shown as **target down**, naming the `up` series that reads zero: the collection succeeded, the target is what is missing. Failing and target-down rows come first and keep their actions visible; other rows show them on hover: Edit, Sensor URL, Enable or Disable, Delete. Chips filter the list by state and a search box filters by name or type.

Probes declared in files written by hand carry a `file` pill: they are listed but left to the file. Only the fragments the console wrote, one file per instance under `probes.d` with a header comment, are edited from the page.

On a fresh install the page shows four starters instead of an empty table: **This host** creates the CPU, memory, disk and network probes in one click; **A database**, **A network device** and **A web endpoint** open the editor on the matching type.

### The probe page

Click a probe name, or anywhere on its row on the Overview or the Probes list, to open `probes?view={name}`. The page gathers what is needed to run one probe: its state with the full reason when it fails, its target is down, or it is locked or unsupported; the last collection, interval and number of series; the current series with their values and units (filtered by name when there are more than twenty); its configuration, read-only, with secrets shown as stored; and its recent events. Edit, Sensor URL, Enable or Disable and Delete are in the page header. A probe declared in a file or set by environment variables says where to change it instead of offering Edit. The page refreshes every thirty seconds.

### The editor

![Probe editor](images/web-interface/probe-editor.webp "Probe editor with the block of parameters required to start, the sticky action bar and the collapsed optional sections")

The editor puts first what the probe needs to start, and folds everything else.

![Probe types](images/web-interface/probe-types.webp "The type grid, filterable by name and by category, with a picture per category")

- **Type** is chosen in a grid of cards, filterable by name and by category. Each card carries a picture of its category, so a database, a queue and a web server are told apart before the words are read. Enterprise types show a lock until a licence is activated; a type that does not run on this operating system says so instead (Windows only, Linux only), so a lock always means a licence and never a platform. Once chosen, the type collapses to one line with a Change link.
- **Required to start** holds the name, the enabled switch and the parameters the probe does nothing useful without: for MySQL the host, port, user and password; for SNMP the target, version and community, replaced by the v3 credentials when the version is v3; for an HTTP check the URLs. Everything below this block has a working default.
- The **action bar** stays visible while you scroll: Validate checks the values against the schema and asks the probe what it would refuse; Test runs one real collection from this host and shows the first metrics that came back; Save (Save and start for a new probe) writes the file, and the agent starts, restarts or stops the probe on its own. Save stays disabled until the name and every required value are present, and the bar says what is missing.
- **Optional settings** are one collapsed section per group of the schema. A section whose values are all at their default says so in grey; a section with a value set shows a count and the values, so you know what is set without opening it. A section holding an error opens on its own with a red mark.
- **Governance and tags** is one section: owning team and contact, criticality, lifecycle, location, the application chain (the `application` label) and other labels. It is stamped on the entities, metrics and logs of this probe only; see [Governance per probe](configuration.md#governance-per-probe).
- **Edit as YAML** shows the fragment as it will be written and accepts edits, checked with the same rules as the form.
- The right column shows the result of the last Validate or Test, the file that will be written with a live YAML preview, and a link to the probe's documentation.

Validation and test errors are anchored: the banner lists them, each one is a link to its field, and the message is repeated under the field. When a test fails, the raw message of the probe is shown together with a plain-language explanation for the common cases (refused credentials, a host that does not answer, an untrusted certificate).

### Secrets

A password typed in the form goes to the agent's secret store; the file holds a `${secret:...}` reference. A stored secret is shown as a state, not as a value: the word Stored, the reference, and a Replace button. Leaving it alone keeps it; the form never sends a stored value back to the agent. Replace clears the field: type a new value to change the secret, or leave the field empty and save to drop it. This holds for a secret inside a block and inside a list of blocks, such as the users of an SNMP v3 device. A field can also take a reference you already have, `${secret:...}` or `${env:...}`. Without a usable secret store the save is refused with the alternative rather than writing a password in clear.

Delete removes the file and its stored secrets; Disable keeps them, which is the better choice during an incident. Every deletion is confirmed in the page itself, not in a browser dialog: Escape cancels, Enter confirms, and the focus starts on Cancel.

## Outputs

The Outputs page shows where the collected data goes. Pull outputs wait for a poller; push outputs send on their own.

![Outputs](images/web-interface/outputs.webp "Outputs list with the HTTP output listening and an OTLP output kept disabled")

Each output is one file under `strategies.d`. The list shows, per output, its state and a line of life: which poller last read an endpoint and when, or when the last export succeeded and when the last one failed and why.

| State | Meaning |
|---|---|
| listening | The HTTP output serves its endpoints; the life line says which poller came and when. |
| exporting | A push output delivered its last batch. |
| idle | A push output is enabled and has delivered nothing yet, for instance traces without an `otlp_receiver` probe. |
| failing | The last delivery failed, or the output could not start; the reason is on the line. |
| disabled | The file is renamed `.disabled`; nothing is lost. |

Add an output picks a type: OTLP push, PRTG push, SenHub cloud, or events. The HTTP output exists once per agent and is created by the installer; PRTG pull, Nagios and Prometheus are endpoints of that one output.

The switch at the top of the editor, Starts as soon as saved, can be turned off before the first save: the file is then written as `.disabled` from the start, so an output can be prepared before its collector exists and enabled later from the list.

A file under `strategies.d` the agent cannot read, because of a YAML error or because it holds more than one output, is listed as failing with that error rather than left out, so the list shows every file on disk.

### OTLP output

The OTLP editor follows the probe editor: the endpoint, the transport, TLS and the authorization header in the block at the top; signals, authentication and routing, TLS details, resource attributes, delivery, memory and persistence in collapsed sections; the YAML at the bottom.

![OTLP editor](images/web-interface/output-editor.webp "OTLP editor with two stored headers, their Replace and remove buttons, and the file that will be written")

A header's value never comes back to the page. A stored one shows as
**Stored** with **Replace**, and the file keeps it when the page is
saved without touching it; the **×** of its row removes it from the file
and from the secret store. A header written in clear in the file is
moved into the secret store at the first save, as the schema says, and
the **What will be written** panel shows the reference it will get.

**Test connection** opens a fresh connection with the values on the page, saved or not, and reports each step: name resolution, TCP, the TLS handshake with the certificate's subject and expiry, and the export of one test metric the receiver has to accept. A failing step is shown with its error, so a dead collector is diagnosed from the page.

The right column carries the counters of the OTLP pipeline (exports, errors, dropped points, mean export time, log queue, store size) that used to live on the dashboard.

### HTTP output

The HTTP output page has two tabs.

**Settings** holds the port, whether the console is reachable from this machine only or from other machines, and which endpoints answer: PRTG, Nagios, Prometheus and the web console itself. TLS and the cache are collapsed sections. The right column says who is reading: the last request per endpoint, or that a poller has never come, which is the usual sign that the URL is not yet in its sensor.

**Sensor URLs** replaces the former Sensor Builder. Three choices, one URL:

1. The poller: PRTG, Nagios or Prometheus.
2. The probe.
3. An optional filter on the probe's tags, for probes that return many components.

Copy pastes the URL into the poller's sensor. Below it, a preview reads the URL on screen and follows it: change the poller, the probe or the filter and the panel refreshes on its own, and the Refresh button re-reads the same URL on demand. It opens on the raw response — what the poller actually receives — with the channel table one click away; whichever view you pick is the one you get next time. The page also offers the PRTG lookups for download and lists the steps on the PRTG side. The old address `/web/{admin-key}/explorer` redirects here.

![Sensor URLs](images/web-interface/sensor-urls.webp "Sensor URLs tab with a PRTG URL and its preview")

## Settings

The Settings page changes the agent's own configuration from the browser, so a Windows operator does not have to edit YAML on the server.

![Settings](images/web-interface/settings.webp "Settings with the identity, licence, connection and HTTPS cards")

- **Identity** gathers the agent's three identifiers. The **agent key** is the one PRTG, Nagios and Prometheus read with and a licence is bound to: give it to Sensor Factory when ordering one. The **instance ID** is the `service.instance.id` the agent's telemetry and topology entity carry, derived from the agent key; it is not a credential. The **administration key** opens the console and the configuration API; it stays masked until you choose Reveal, and you should give it to nobody who only needs to read.
- **Licence** shows the tier, the scope and the expiry of the active licence, uploads the licence file you received, or takes the pasted token. A customer licence is valid across the whole fleet, so the same file activates every agent; a licence issued for one specific agent is checked against that agent's key. The card shows how many Enterprise probe types are locked and links to the catalogue.
- **Connection** changes the port and bind address of the HTTP output, the same values the Outputs page edits. Changing the port moves the console to the new address; the page tells you where to reconnect. The change is applied live, with no restart.
- **HTTPS** shows whether the console and the endpoints are served over TLS, the certificate and key files, the certificate's subject and expiry read from the file, and the minimum TLS version. **Configure HTTPS** opens the TLS section of the HTTP output, where TLS is switched on and the files are set.
- **Governance** describes the host the agent runs on: owning team and contact, criticality, lifecycle, location and free labels, with the same fields and values as the "Governance and tags" section of a probe. It is written to the top-level `governance:` block of `agent.yaml`, stamped on the entities the agent reports and inherited by what runs on the host; a probe's own governance wins over it. A refused value (a criticality outside `critical`, `high`, `medium`, `low`, an unknown key) is marked on its field and nothing is written. The running agent follows a saved change without a restart. When a value is a `${env:...}` or `${file:...}` reference the card is read-only and says so: change the variable where the agent is started. The block can also be read and written with `GET` and `PUT /api/{key}/config/governance`.

These changes are written to the multi-file configuration and picked up by the running agent, exactly as the `senhub-agent config set` command does.

## Monitoring system integration

### PRTG Network Monitor

#### Sensor type

Use the **HTTP Data Advanced** sensor type in PRTG. This sensor sends an HTTP request to the agent and parses the JSON response.

#### Creating a PRTG sensor

For each probe you want to monitor in PRTG:

1. In PRTG, right-click a device and select **Add Sensor**.
2. Search for **HTTP Data Advanced** and select it.
3. Configure the sensor:
   - **URL**: `http://agent-server:8080/api/{key}/prtg/metrics/{probe-name}`, as built by the Sensor URLs tab.
   - **Request Method**: GET.
   - **Content Type**: leave the default.

![PRTG HTTP Data Advanced sensor](images/web-interface/prtg-sensor-setup.webp "PRTG sensor creation dialog pointing to the agent URL")

The agent returns metrics in the PRTG JSON format:

```json
{
  "prtg": {
    "result": [
      {
        "channel": "CPU Usage",
        "value": 45.2,
        "float": 1,
        "unit": "Percent"
      },
      {
        "channel": "Memory Available",
        "value": 8192,
        "float": 1,
        "unit": "BytesMemory"
      }
    ]
  }
}
```

Each channel becomes a separate metric in PRTG with its own graph and alerting thresholds.

PRTG keeps one value per channel name, so no two channels of one result share a name: when two series would, the agent appends the tag value that tells them apart (a CPU number, a container name), or a number when no tag does. PRTG takes at most 50 channels per sensor; narrow a larger result with a tag or `metrics=` filter.

#### Finding available probe names

To see which probe names are available for PRTG sensors:

```bash
curl http://agent-server:8080/api/{key}/prtg/probes
```

Or open the Sensor URLs tab of the HTTP output in the console.

#### Filtering metrics by tags

Some probes (Citrix, NetScaler, SNMP) return metrics for multiple components. You can filter by tags:

```
http://agent-server:8080/api/{key}/prtg/metrics/{probe}?tags=vserver_name:vs_web
```

This returns only the metrics for the virtual server named `vs_web`. The Sensor URLs tab builds this filter from the tags the probe reports.

#### Right after the agent restarts

Right after the agent starts, a probe has not collected yet. For the first two minutes, a request for a probe that has no data waits up to 10 seconds for the probe's first collection and answers as soon as it has data, so the sensor reads normally. This also holds for a reading that arrives in the first seconds, before the agent has started the probe, as long as the probe is configured and enabled. A probe whose first collection takes longer than 10 seconds, or that has not started by then, still answers with no channel, normally and without the connection being cut: PRTG shows that one reading as "The returned JSON does not match the expected structure (No channel found). (code: PE231)", and the sensor is back to normal at the next reading. Once the two minutes have passed, a probe with no data answers at once. A probe that receives its data as events (syslog, event log, OTLP receiver) has no first collection to wait for, and a probe whose first collection finished with nothing to report answers at once too. A probe that is configured but never starts (an Enterprise probe without a licence, or a syslog probe whose port another process still holds) makes every reading of its sensor wait the 10 seconds during those two minutes, then answer with no channel; PRTG's default request timeout is longer, so the sensor only reads late, and the agent log says why the probe did not start. No action is needed.

#### Installing PRTG value lookups

SenHub Agent provides custom PRTG lookup files that translate numeric status values into meaningful text (for instance "Up" instead of "1"):

1. Download the lookups from the agent API:
   ```bash
   curl -o senhub-prtg-lookups.zip http://agent-server:8080/api/{key}/lookups/prtg
   ```
   Or use the download link of the Sensor URLs tab.

2. Extract the ZIP file to the PRTG custom lookups directory on your PRTG server:
   ```powershell
   Expand-Archive senhub-prtg-lookups.zip `
     -DestinationPath "C:\Program Files (x86)\PRTG Network Monitor\lookups\custom\"
   ```

3. In the PRTG web interface, go to **Administration > Administrative Tools** and click **Load Lookups and File Lists**.

After loading the lookups, PRTG sensors display human-readable status values instead of raw numbers.

A channel that names a lookup the PRTG core does not have turns the whole sensor Warning (PE272). This is why the Check Result channel, which every database, application and active-check probe can report, and the unresolved-target channel of `http_check` and `tcp_dial` are off by default. Service channels (`systemd`, `winservices`) never use a lookup: they show 1 when the service runs, 0 when it does not, with an error limit below 1 so a stopped service turns the sensor Error. Up to 0.6.3 the "Service X Running" channel of `winservices` was a plain number, and PRTG cannot add a lookup to a channel it created that way. Install the lookups first, then turn it on in the `http` output. With the multi-file layout (the default since 0.1.93, and what the MSI and the packages install), add it in `strategies.d/00-http.yaml`, at the same level as `port`:

```yaml
http:
  port: 8080
  prtg:
    check_result_channel: true
```

With a single `agent.yaml` (legacy layout), it goes under the output's `params`:

```yaml
storage:
  - name: http
    params:
      prtg:
        check_result_channel: true
```

Before 0.6.5 the agent ignores the key, so it can be added ahead of an automatic update. Only `config check` on 0.6.4 or earlier reports it, as a parameter the `http` output does not read.

The Check Result channel then references the `senhub.probe.check.result` lookup, and the unresolved-target channel `senhub.probe.check.target.unresolved`. PRTG applies a channel's lookup and limits only when it creates the channel: a service channel created by 0.6.4 keeps the `host.service.running` lookup it was created with and has no error limit. Re-add the sensor to get the limit. The ZIP file contains lookup files in the PRTG `.ovl` format:

```
senhub-prtg-lookups.zip
  netscaler.lbvserver.state.ovl
  netscaler.service.state.ovl
  netscaler.ha.node.state.ovl
  ...
```

### Nagios

For Nagios, use the Nagios-formatted endpoints:

```
http://agent-server:8080/api/{key}/nagios/metrics/{probe-name}
```

The response follows the standard Nagios plugin output format:

```
OK - Probe cpu healthy - 3 metrics collected | CPU_Total_Usage=12.00 CPU_System=5.00 CPU_User=10.00
```

Nagios reads the status from the plugin's exit code, which an HTTP answer does not carry. The `check_senhub` script in [Call the agent from Nagios](nagios.md#call-the-agent-from-nagios) turns the first word of the answer into that exit code, with the matching command and service definitions.

To list available checks:

```bash
curl http://agent-server:8080/api/{key}/nagios/checks
```

### Prometheus

Prometheus scrapes every probe from one URL, `/metrics` on the agent's port, with the agent key as bearer token. See [Prometheus](prometheus/index.md).

## The console's API

Everything the console does goes through the agent's JSON API, so scripts can do the same.

The routes marked **admin** answer the administration key alone and exist only when `admin_key` is set on the `http` output; without it they answer 404. The catalog, `config/outputs`, `config/settings` and the probe create, update and delete routes also need the `web` endpoint, as the console does. The other routes answer the agent key or the administration key.

| Route | Key | Purpose |
|---|---|---|
| `GET /api/{key}/catalog/probes` | admin | Probe types with their parameter schema, tier and licence verdict |
| `GET /api/{key}/config/probes` | admin | Configured probes with their live state, interval, series count and last update |
| `POST /api/{key}/config/probes`, `PUT` and `DELETE` on `.../{name}` | admin | Create, update, delete a probe fragment |
| `POST /api/{key}/config/validate`, `POST /api/{key}/config/preview`, `POST /api/{key}/config/test` | admin | Check values against the schema; preview; run one real collection |
| `GET /api/{key}/catalog/outputs` | admin | Output types with their parameter schema |
| `GET /api/{key}/config/outputs` | admin | Configured outputs with their state, delivery record and, for HTTP, the last poller per endpoint |
| `POST /api/{key}/config/outputs`, `PUT` and `DELETE` on `.../{name}` | admin | Create (with `enabled: false` to write the file as `.disabled`), update, delete an output file |
| `POST /api/{key}/config/outputs/validate`, `POST /api/{key}/config/outputs/test` | admin | Check values; test the connection step by step |
| `GET /api/{key}/config/settings`, `POST` | admin | Port, bind address, licence; the GET also returns the instance ID and the TLS state (certificate subject and expiry) |
| `GET /api/{key}/config/governance`, `PUT` | admin | The agent-level governance block; the PUT refuses an invalid value with the field named (400) and a block set from references with 409 |
| `POST /api/{key}/admin/cache/clear` | admin | Empty the metric cache |
| `GET /api/{key}/debug/logs`, `POST` | admin | Read the agent's recent logs; change log levels |
| `GET /api/{key}/debug/pprof/...` | admin | Go runtime profiler |
| `GET /api/{key}/info/events` | agent or admin | The recent events shown on the Overview |
| `GET /api/{key}/info/self-records` | agent or admin | The records a build adds to the agent's own metrics (`{"records": [...]}`); an empty list when the build adds none |

An update sends only what it changes. A `PUT` on an output without `enabled` keeps it in its current state, so a parameter edit never re-enables what an operator disabled. A stored secret the body does not mention is kept, for probes and outputs alike; to drop one, send its key with the value `null`, inside a block or a list of blocks as well.

## Useful API queries

### Check agent health

```bash
curl http://agent-server:8080/health
```

The route is public: it takes no key. Response:
```json
{
  "status": "ok",
  "timestamp": "2026-09-29T10:15:00+02:00",
  "memory_mb": 104.8,
  "version": "0.6.0"
}
```

`memory_mb` is the agent's resident memory at the time of the request, as the operating system counts it. `version` is the agent release.

### List collected probes

```bash
curl http://agent-server:8080/api/{key}/info/probes
```

Response:
```json
{
  "probes": ["cpu", "memory", "core-sw-01", "mysql-prod"],
  "probe_metrics": {
    "cpu": 4,
    "memory": 3,
    "core-sw-01": 85,
    "mysql-prod": 64
  },
  "total_metrics": 156
}
```

### View system information

```bash
curl http://agent-server:8080/api/{key}/info/system
```

Returns the host name, version, uptime, memory usage, CPU usage, cache statistics, service health and the outputs that are not running.

### Check licence status

```bash
curl http://agent-server:8080/api/{key}/license/status
```

Response:
```json
{
  "status": "active",
  "tier": "pro",
  "expires_at": "2026-06-30T23:59:59Z",
  "days_remaining": 120,
  "authorized_probes": ["cpu", "memory", "citrix", "netscaler", "redfish"],
  "free_tier_probes": ["cpu", "memory", "logicaldisk", "network"]
}
```

### OTLP counters

```bash
curl http://agent-server:8080/api/{key}/info/otlp
```

Returns the counters of the OTLP pipeline shown on the OTLP output page; see [Monitoring the OTLP pipeline](otlp.md#monitoring-the-otlp-pipeline).

### Cache statistics

```bash
curl http://agent-server:8080/api/{key}/stats/cache
```

Returns the number of cached metrics, memory usage, and the cache's time to live.

### Clear the cache

If you need to force a fresh collection:

```bash
curl -X POST http://agent-server:8080/api/{admin-key}/admin/cache/clear
```

This route answers the administration key only; the agent key gets 401. It clears all cached metrics. The next collection cycle repopulates the cache.
