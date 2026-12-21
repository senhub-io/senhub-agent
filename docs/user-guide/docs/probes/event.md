<img src="../../assets/probe-logos/event.svg" alt="" class="probe-page-logo probe-page-logo-mdi">

!!! info
    **License: Free** — part of the universal collection tier.

# Event Probe

The Event probe exposes an HTTP endpoint that accepts custom events from applications, scripts, or external systems. Each event is validated, timestamped, and sent as one log record to the outputs that take logs: the `event` output and the [OTLP output](../otlp.md) (`signals.logs`). See [Where events go](#where-events-go).

Use cases:
- Application lifecycle events (deployment, restart, upgrade)
- Custom business events (user login, transaction, alert)
- Scripted health checks from cron jobs
- Bridging third-party tooling that cannot push directly to SenHub

## Quick Start

```yaml
# probes.d/10-event.yaml — each file under probes.d/ is a YAML array of probes
- name: event
  type: event
  params:
    address: 127.0.0.1   # Bind address (default: 127.0.0.1)
    port: 5656           # Listening port (default: 5656)
```

Once started, the probe listens on `http://<address>:<port>/event` and accepts `POST` requests with a JSON body.

## Configuration Parameters

<!-- schema:params:start -->
<!-- Generated from the probe's schema. Run `make docs-params` after changing it. -->
<!-- sha256:61d6931e8650193829a7f2ff595b3734819b816bbd70cf0e71c9be7100758f8c -->

| Parameter | Must set | Default | Description |
|---|---|---|---|
| `address` | In practice | `127.0.0.1` | Interface address to listen on; loopback when empty, so remote senders need 0.0.0.0 or an interface address. Example: `0.0.0.0` |
| `port` | In practice | `5656` | HTTP port to listen on |
| `protocol` | No | `tcp` | Transport of the listener. The listener serves HTTP, so tcp is the only transport it can take. One of `tcp` |

<!-- schema:params:end -->

## Event Format

Events are sent as JSON via `POST /event`.

### Required Fields

| Field | Type | Description |
|-------|------|-------------|
| `host` | string | Source host or service name (non-empty) |
| `message` | string | Human-readable event description (non-empty) |
| `severity` | string | Severity level (see values below) |

### Optional Fields

| Field | Type | Description |
|-------|------|-------------|
| `timestamp` | string | ISO 8601 / RFC 3339 timestamp. If omitted, the agent's clock is used |
| any custom key | string / number / array / object | Custom metadata (stored as tags) |

**Maximum fields per event: 20** (including required and custom).

### Supported Severity Values

| Value | Description |
|-------|-------------|
| `EMERG` | System is unusable |
| `ALERT` | Action must be taken immediately |
| `CRIT` | Critical conditions |
| `ERR` | Error conditions |
| `WARNING` | Warning conditions |
| `NOTICE` | Normal but significant |
| `INFO` | Informational |
| `DEBUG` | Debug-level messages |

Values match RFC 5424 syslog severities in upper-case.

## Example Requests

### Minimal Event

```bash
curl -X POST http://localhost:5656/event \
  -H "Content-Type: application/json" \
  -d '{
    "host": "app-01",
    "severity": "INFO",
    "message": "Service started"
  }'
```

### Event with Custom Tags and Timestamp

```bash
curl -X POST http://localhost:5656/event \
  -H "Content-Type: application/json" \
  -d '{
    "host": "web-frontend-03",
    "severity": "ERR",
    "message": "Database connection failed",
    "timestamp": "2026-04-14T15:04:05Z",
    "service": "checkout-api",
    "environment": "production",
    "user_id": "12345"
  }'
```

### Event with Complex Metadata

Arrays and nested objects are preserved and stored in a `_complex_values` tag as JSON:

```bash
curl -X POST http://localhost:5656/event \
  -H "Content-Type: application/json" \
  -d '{
    "host": "ingest-01",
    "severity": "WARNING",
    "message": "Batch processing delayed",
    "queue": "orders",
    "pending": [101, 102, 103],
    "context": {"retry": 2, "backoff": "exponential"}
  }'
```

## Where events go

An event is a log record. It goes to every log output configured on the agent, `event` and `otlp`, unless the probe entry names its outputs with `log_strategies`:

```yaml
# probes.d/10-event.yaml
- name: event
  type: event
  log_strategies: [event, otlp]   # both outputs; [otlp] for OTLP only, [event] for the event output only
  params:
    port: 5656
```

With both outputs listed, each event is received once and delivered to each of them, so the two destinations can be compared event for event while moving from the `event` output to OTLP logs. Removing `event` from the list then sends the events to OTLP only. The same setting can come from the environment: `SENHUB_PROBE_<NAME>_LOG_STRATEGIES=event,otlp`.

Only outputs that take logs are accepted. `agent config check` reports `logs routed to event, otlp` for the example above, and refuses any other value (`prometheus`, `prtg`, `http`) instead of letting the events go nowhere.

### On the `event` output

The record is sent to the intake as one JSON object per event:

| Field | Source | Description |
|-------|--------|-------------|
| `host` | request body | Source host (required field) |
| `severity` | agent | `notice` for every event: this output does not carry the severity sent, OTLP does |
| `message` | request body | Event message (required field) |
| `timestamp` | request body or agent clock | Event time |
| `<custom>` | request body | Any additional field sent in the JSON body |
| `senhub_event_id` | agent | Random identifier set once when the event is queued, kept on every resend so the intake can recognise a copy |

Arrays and nested objects keep their structure.

### On the OTLP output

The record follows the agent's [log conventions](../otlp.md):

| OTLP field | Value |
|------------|-------|
| Body | `message` |
| Timestamp | `timestamp`, or the agent clock when absent |
| SeverityText | `severity` as sent (`ERR`, `WARNING`, ...) |
| SeverityNumber | `severity` mapped to the OpenTelemetry scale: `EMERG`, `ALERT`, `CRIT` 21 (FATAL), `ERR` 17 (ERROR), `WARNING` 13 (WARN), `NOTICE` and `INFO` 9 (INFO), `DEBUG` 5 (DEBUG) |
| `event.host` | `host` from the request body |
| `event.severity` | `severity` from the request body |
| `senhub.event.<key>` | each custom field, as a string |
| `senhub.probe.name`, `senhub.probe.type` | the probe instance name and `event` |

The agent's own host is on the resource (`host.name`, `host.id`), not on the record. `senhub_event_id` belongs to the `event` output's delivery and is not sent on OTLP.

## HTTP Responses

| Status | When |
|--------|------|
| `200 OK` | Event accepted and forwarded |
| `400 Bad Request` | Invalid JSON, missing required field, invalid severity, invalid timestamp, or more than 20 fields |
| `405 Method Not Allowed` | Request method is not `POST` |
| `500 Internal Server Error` | Event could not be forwarded to the data store |

## PRTG Integration

Query event metrics via the agent's PRTG endpoint:

```
http://<agent-ip>:<http-port>/api/<agent-key>/prtg/metrics/event
```

Filter by severity or custom tags using the `?tags=` query parameter:

```
http://<agent-ip>:<http-port>/api/<agent-key>/prtg/metrics/event?tags=severity:ERR
```

## Troubleshooting

### `400 Bad Request` — missing required field

All three of `host`, `message`, `severity` must be present and non-empty strings. Check your request body with `jq`.

### `400 Bad Request` — invalid severity value

Severity must be upper-case and exactly match one of: `EMERG`, `ALERT`, `CRIT`, `ERR`, `WARNING`, `NOTICE`, `INFO`, `DEBUG`.

### `400 Bad Request` — invalid timestamp format

Timestamps must be ISO 8601 / RFC 3339 (e.g. `2026-04-14T15:04:05Z` or `2026-04-14T15:04:05+02:00`).

### Port already in use

If another process occupies the default port, change `port` in the probe config. On Linux, ports below 1024 require the agent to run as root or with `CAP_NET_BIND_SERVICE`.

### Event received but not visible in PRTG

Verify the event strategy is enabled in your agent config and that the PRTG query filters (tags, probe name) match the events you are sending.

## Debug Logging

```bash
curl -X POST http://localhost:8080/api/{key}/debug/logs \
  -H "Content-Type: application/json" \
  -d '{"module_levels": [{"module": "probe.event", "level": "debug"}]}'
```

Or start the agent with:

```bash
senhub-agent run --filter probe.event
```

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
| - | `event_event` | Custom Event | # | Custom event received via HTTP POST (RFC 5424-style severity, host, message + arbitrary fields) |

<!-- schema:metrics:end -->
