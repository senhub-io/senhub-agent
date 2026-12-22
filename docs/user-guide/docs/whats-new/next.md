# Next (unreleased)

- **`opamp.remote_actions` chooses the actions an agent accepts from its fleet server.** The list names them among `restart`, `diagnostics`, `probe_test`, `debug_window` and `detach`. Without the setting, the agent accepts every action except `detach`; `[]` accepts none. An action left out is not announced to the server, and a request for it is refused: a restart command with the reason `not permitted by opamp.remote_actions`, a diagnostics request with the error code `not_permitted`. `config check` reports an unknown name as an error. See [OpAMP remote management](../opamp.md#configuration).
- **A fleet server can draw the same configuration forms as the agent's console.** The agent announces `io.senhub.catalog/v2` and publishes, beside the v1 catalogue, the full description of every probe and output type: each parameter's kind, default, description, allowed values, nested fields and conditions, with a label, bounds, unit, display order and the fields where a stored credential must be entered again when they change. The console reads the same description, and the agent's own validation checks the declared bounds and patterns. The v1 catalogue is unchanged for fleet servers that do not read v2.

## OTLP output

- **A queued request the collector is slow to acknowledge no longer holds back the queue behind it.** A replayed request first gets 10 seconds, then twice as long at each timeout, up to the export `timeout` (60 seconds by default). After two timeouts at that longest wait, the agent sends the next request first; if the collector acknowledges it, the slow request is tried once more, and dropped if it times out again. The drop is counted in `senhub.agent.otlp.dropped` with `reason="replay_timeout"` and logged once with the request's age and size. When the collector does not acknowledge the next request either, nothing is dropped and the queue keeps its order.

## Before you upgrade

- **Oracle Enterprise no longer collects Active Session History (ASH) by default.** `v$active_session_history` belongs to the separately licensed Oracle Diagnostics Pack; ASH collection is now off unless you set `diagnostics_pack: true`, and even then it runs only when the database's `CONTROL_MANAGEMENT_PACK_ACCESS` enables the pack. Load-profile (`awr.*`, from `v$sysmetric`), RAC and Data Guard metrics are unchanged and need no pack.
- **The `senhub` and `event` outputs are removed.** The `senhub` output pushed metrics to the SenHub cloud intake and the `event` output pushed event and syslog records to an event intake; both are gone from the agent, the console and the fleet catalogue. Their data goes out through an [OTLP output](../otlp.md) instead: metrics on the `metrics` signal, and the records of the [`event` probe](../probes/event.md), which stays, on the `logs` signal, where it has also published since 0.7.3.

    An existing configuration keeps working. At start the agent ignores a `strategies.d/` file or a `storage:` entry that names `senhub` or `event`, logs one warning with the file, the output name and its replacement, and starts every other output as before. `senhub-agent status` lists the ignored entries under **Removed outputs still configured**, the console shows the warning among its recent events, and `senhub-agent config check` reports each one as a warning, not an error. A probe whose `log_strategies` names `event` beside another output has that name ignored and keeps its other outputs. A probe whose `log_strategies` names only `event` keeps its restriction: its logs go to no output until you set `log_strategies` (for example `[otlp]`), and the warning, `senhub-agent status` and `config check` say so. The agent never widens such a probe to every log output on its own. An agent whose only output was one of these two refuses to start and says so: add an output first.

    To move, add an OTLP output with the logs signal (for example `strategies.d/10-otlp.yaml`), check that the events arrive, then delete the `senhub` or `event` file, and `event` from any `log_strategies`:

    ```yaml
    otlp:
      endpoint: "collector.example.com:4317"
      signals:
        metrics: { enabled: true }
        logs: { enabled: true }
    ```
