# PRTG output

The agent answers PRTG in the JSON format read by the HTTP Data Advanced sensor, over HTTP from the agent's REST API. Nothing is installed on the PRTG side beyond one sensor per probe and a set of lookup files.

## Enable the endpoint

The `prtg` endpoint of the HTTP output must be listed. The installer lists it by default, in `strategies.d/00-http.yaml`:

```yaml
http:
  port: 8080
  bind_address: "127.0.0.1"
  endpoints: ["prtg", "web", "nagios", "prometheus"]
```

The installer binds the HTTP output to `127.0.0.1`. That address only answers requests made on the agent's own host, so a PRTG server elsewhere cannot reach it: set `bind_address` to `"0.0.0.0"`, or to the address of the interface PRTG reaches, and open the port in the firewall.

Every URL below carries the agent key, printed by `senhub-agent key show`. See [HTTP / HTTPS](http-https.md) for the port, TLS and the firewall.

## Add a sensor

In PRTG, add an **HTTP Data Advanced** sensor on the device that represents the agent. Each probe of the agent gets its own sensor.

Point the sensor at the metrics route, with the GET method:

```text
http://<agent-host>:8080/api/<agent-key>/prtg/metrics/<probe>
```

To list the probe names the agent exposes for PRTG:

```bash
curl http://<agent-host>:8080/api/<agent-key>/prtg/probes
```

## Filter channels

PRTG metrics can be filtered by tag values with query parameters. This returns metrics only for the specified tagged objects:

```bash
curl "http://<agent-host>:8080/api/<agent-key>/prtg/metrics/NetScaler%20LB?tags=vserver_name:vs_web,vs_api"
```

The `exclude_tags=` parameter removes the metrics whose tag matches. It uses the same syntax as `tags=` (`key:value1,value2`).

```bash
curl "http://<agent-host>:8080/api/<agent-key>/prtg/metrics/<probe>?exclude_tags=env:dev,test"
```

The `metrics=` parameter keeps only the named metrics, as a comma-separated list.

```bash
curl "http://<agent-host>:8080/api/<agent-key>/prtg/metrics/<probe>?metrics=<metric-name>,<metric-name>"
```

## Network rates (speed=native)

PRTG fixes a channel's unit when the sensor creates the channel and does not change it afterwards. The HTTP Data Advanced sensor also ignores `speedsize` and `speedtime`: it reads every `SpeedNet` and `SpeedDisk` value as bytes per second. The agent therefore never sends those two fields, and offers two modes for rates expressed in bits.

| Mode | Request | Bit-based rate channel | Value |
|---|---|---|---|
| Default | `.../prtg/metrics/{probe}` | `"unit": "Custom"`, `"customunit": "Mbit/s"` (or `kbit/s`, `bit/s`, `Gbit/s`, matching the value's scale) | unchanged |
| Native | `.../prtg/metrics/{probe}?speed=native` | `"unit": "SpeedNet"` | converted to bytes per second (Mbit/s x 125000, kbit/s x 125, bit/s / 8), so PRTG scales it (kbit/s, Mbit/s, Gbit/s) on its own |

Byte-based rates (`SpeedNet`, or `SpeedDisk` for disks) carry the byte value in both modes. Any other `speed` value is ignored and gives the default mode. The parameter is accepted on the GET and POST PRTG metrics routes.

Default mode keeps the raw value, which is what channels created by agents 0.1.x expect. Native mode suits a new sensor where you want PRTG's automatic scaling; choose it before the sensor is created, since changing the URL of an existing sensor does not change its channels' units.

Example, a NetScaler interface receiving 1588 Mbit/s, in default mode:

```json
{"channel": "Interface RX Rate (1/1)", "value": 1588, "float": 1, "unit": "Custom", "customunit": "Mbit/s"}
```

And with `?speed=native`:

```json
{"channel": "Interface RX Rate (1/1)", "value": 198500000, "float": 1, "unit": "SpeedNet"}
```

!!! warning "Upgrading from 0.4.0 to 0.6.1"
    Agents 0.4.0 to 0.6.1 sent bit rates as `SpeedNet`, so PRTG created those channels with a wrong scale (for example 1588 Mbit/s shown as 0.01 Mbit/s). After upgrading, delete and recreate the affected channels, or the whole sensor, in either mode: the unit of an existing channel is not updated.

## Install the lookups

Status-type metrics reference PRTG lookups instead of numeric values. Download the lookups as a ZIP file from the agent:

```bash
curl -o prtg-lookups.zip http://<agent-host>:8080/api/<agent-key>/lookups/prtg
```

Extract the `.ovl` files into the custom lookups folder on the PRTG core server:

```text
C:\Program Files (x86)\PRTG Network Monitor\lookups\custom\
```

Then load them in the PRTG web interface: **Setup > Administrative Tools > Load Lookups and File Lists**.

A channel that references a lookup absent from the core server puts the sensor in the Warning state.

## Sensor state

Two options control the sensor state in the HTTP output. They live under the `prtg:` block of `strategies.d/00-http.yaml`.

`prtg.target_down_warning` is `true` by default since 0.7.2. When the last check of a probe fails (an `http_check` on a closed port, a database that refuses the connection), its sensor goes to Warning. The cause appears in the sensor text, for example `Target down: timeout`. No lookup file is required. Set it to `false` to keep these sensors green, as before 0.7.2.

`prtg.check_result_channel` is `false` by default. It adds the Check Result channel (`senhub.probe.check.result`) and the unresolved target channel (`senhub.probe.check.target.unresolved`) to PRTG sensors. These channels reference SenHub lookups. Enable it only after the lookups are installed on the PRTG core server (see [Install the lookups](#install-the-lookups)). A channel that references a lookup missing from the core puts the whole sensor in Warning (PRTG error PE272).

Example:

```yaml
http:
  prtg:
    target_down_warning: true
    check_result_channel: false
```

See [Configuration](configuration.md#http-storage-parameters) for the other HTTP output settings.

## Response format

The answer is a PRTG JSON document. Each probe returns one channel per metric:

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
        "channel": "CPU Queue Length",
        "value": 2,
        "unit": "Count"
      }
    ]
  }
}
```

For status-type metrics, PRTG lookups are used instead of numeric values:

```json
{
  "prtg": {
    "result": [
      {
        "channel": "Service State",
        "value": 1,
        "valuelookup": "senhub.netscaler.lbvserver.state"
      }
    ]
  }
}
```
