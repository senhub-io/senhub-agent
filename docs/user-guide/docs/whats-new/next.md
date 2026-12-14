# Next (unreleased)

- **Built with Go 1.26.12 and golang.org/x/net 0.64.0.** They fix GO-2026-7037, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052 in `net/http`, HTTP/2 and `mime/multipart`, the packages that serve the agent's own HTTP endpoints (event receiver, PRTG, Nagios, Prometheus, console). Upgrading is the fix.
- **PostgreSQL before 10: connections per state are read again.** The probe counted backends with a filter on `pg_stat_activity.backend_type`, a column PostgreSQL added in version 10. On 9.x the query failed at every collection and the connections-per-state series never appeared. Before 10 the probe now counts the rows of the view other than autovacuum workers.
- **Swarm: no more false errors in the Docker daemon journal on worker nodes.** The probe asked `GET /swarm` at every collection, which the Engine answers with 503 on a worker and logs at `level=error`. It now reads the node's role from `GET /info` first and asks `/swarm` only on a manager. The series and the reported role (`worker`, `not_in_swarm`) are unchanged.

## Before you upgrade

- **Modbus: the device address on `modbus.up` is now `server.address`.** The OTLP attribute was `modbus.host`, a name outside the OpenTelemetry conventions. Queries or dashboards filtering on `modbus.host` (or `modbus_host` in a Prometheus-style store) must use `server.address` (`server_address`). PRTG and Nagios outputs are unchanged.
