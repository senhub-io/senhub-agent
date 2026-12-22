# Next (unreleased)

- **`opamp.remote_actions` chooses the actions an agent accepts from its fleet server.** The list names them among `restart`, `diagnostics`, `probe_test`, `debug_window` and `detach`. Without the setting, the agent accepts every action except `detach`; `[]` accepts none. An action left out is not announced to the server, and a request for it is refused: a restart command with the reason `not permitted by opamp.remote_actions`, a diagnostics request with the error code `not_permitted`. `config check` reports an unknown name as an error. See [OpAMP remote management](../opamp.md#configuration).
- **A fleet server can draw the same configuration forms as the agent's console.** The agent announces `io.senhub.catalog/v2` and publishes, beside the v1 catalogue, the full description of every probe and output type: each parameter's kind, default, description, allowed values, nested fields and conditions, with a label, bounds, unit, display order and the fields where a stored credential must be entered again when they change. The console reads the same description, and the agent's own validation checks the declared bounds and patterns. The v1 catalogue is unchanged for fleet servers that do not read v2.

## Azure Monitor

- **An `azure_monitor` instance can take over a SenHub platform Azure Resources or Azure Filtered Metrics sensor without renaming its PRTG channels.** With `legacy_channels: true` and exactly one entry in `resources`, the instance publishes the platform sensor's channels under the same names: a `State` channel, then one channel per Azure metric named by Azure's English display name, with `<name> : <dimension value>` for a metric split into several series. `max_metrics` (50 by default, PRTG's limit) caps the list in the platform's order; a cut is logged once with the names left out. Plugin channels (Service Bus, App Service Plan, VM disk) are not reproduced yet. A `Total` or `Count` channel reads the sum of the last five closed minutes, where the platform published the newest minute alone. See [Keeping the channels of a SenHub platform sensor](../probes/azure_monitor.md#keeping-the-channels-of-a-senhub-platform-sensor-prtg).
- **The probe page states which value is published per metric**: the sum of the closed buckets of the last five minutes for `Total` and `Count`, the newest bucket holding a value otherwise, nothing older than three grains (15 minutes at least). See [Which value is published](../probes/azure_monitor.md#which-value-is-published).

## PRTG output

- **A probe can pin the exact name of a PRTG channel, both on the pull endpoint and in the push output.** In this version, only `azure_monitor` with `legacy_channels: true` does so. Every other probe keeps the channel names it had. In particular, the differing pull and push names of `ping_gateway`, `ping_webapp`, and `load_webapp` are unchanged.

## OTLP output

- **A queued request the collector is slow to acknowledge no longer holds back the queue behind it.** A replayed request first gets 10 seconds, then twice as long at each timeout, up to the export `timeout` (60 seconds by default). After two timeouts at that longest wait, the agent sends the next request first; if the collector acknowledges it, the slow request is tried once more, and dropped if it times out again. The drop is counted in `senhub.agent.otlp.dropped` with `reason="replay_timeout"` and logged once with the request's age and size. When the collector does not acknowledge the next request either, nothing is dropped and the queue keeps its order.

## Before you upgrade

- **Oracle Enterprise no longer collects Active Session History (ASH) by default.** `v$active_session_history` belongs to the separately licensed Oracle Diagnostics Pack; ASH collection is now off unless you set `diagnostics_pack: true`, and even then it runs only when the database's `CONTROL_MANAGEMENT_PACK_ACCESS` enables the pack. Load-profile (`awr.*`, from `v$sysmetric`), RAC and Data Guard metrics are unchanged and need no pack.
