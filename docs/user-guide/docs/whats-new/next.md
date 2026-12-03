# Next (unreleased)

Nothing released yet since 0.7.2. Changes land here as they are merged.

- **Before you upgrade: entity attributes take their standard names, and Toise 0.27.0 is required.** The agent now sends the names below. A Toise older than 0.27.0 reads `toise.mac` and `toise.vmid` as new identities: every neighbour and every Hyper-V virtual machine would appear twice, then the old ones would expire. Upgrade Toise to 0.27.0 first; it reads both spellings, and entities keep their identity and history across the change. Metric names and labels do not change (the `vmid` metric label included).

  | Where | Before | Now |
  |---|---|---|
  | `network.interface` (SNMP and host interfaces) | `oper_state` | `network.interface.operational_state` |
  | `network.interface` (host interfaces) | `admin_state` | `network.interface.admin_state` |
  | `network.interface` | `speed` | `network.interface.bandwidth` (bit/s) |
  | `network.interface` | `mac` | `network.interface.physical_address` |
  | `network.interface` | `mtu` | `network.interface.mtu` |
  | `network.interface` | `duplex` | `toise.duplex` |
  | `network.neighbor` identity | `mac` | `toise.mac` |
  | `compute.vm` identity (Hyper-V) | `vmid` | `toise.vmid` |
  | `network.device` | `sys.name` | `toise.sys.name` |
  | `network.device` | `device.role` | `senhub.device.role` |
  | `same_as`, `resolves_to` relations | `basis`, `confidence` | `toise.relationship.basis`, `toise.relationship.confidence` |

  The values are unchanged. A query or dashboard that reads one of the old names in Toise must use the new one.

- **SNMP topology: a link is drawn only toward a port that exists on the map.** An LLDP neighbour the agent does not poll (a device outside the configured fleet) was linked by `connected_to` to a port keyed on its chassis MAC, an interface no one publishes; the consumer dropped that link at every cycle. The same happened when the neighbour announced its port under another name than the `ifName` it publishes (`Gi1/0/1` and `GigabitEthernet1/0/1`). A link is now drawn only when the neighbour is a polled device and the port is one it publishes, matched as for CDP (exact name, then the short form, only when unique). Otherwise the neighbour is reported as a `network.neighbor` attached to the local interface by `neighbor_of`, and that interface carries `senhub.link.peer_state = unread`. After the upgrade, `connected_to` links toward devices the agent does not poll are gone from the map, and these neighbours appear as `network.neighbor`. A polled device no longer sends a `same_as` (basis `lldp_chassis`) toward a key made of its LLDP chassis MAC: no entity was ever published under that key, and no link targets it any more.

- **A fresh install no longer announces key migrations.** When an entity key changed between versions (host services, Windows services, chrony, the database probes), the agent announced the change once: a `same_as` link from the new key to the old one, then the deletion of the old key. A fresh install did the same for keys it had never published: the deletions did nothing, and the `same_as` links pointed at entities that did not exist. These announcements are now made only by an agent that ran before the upgrade, as `snmp_poll` already did. A change of key the agent observes itself is still announced.

- **SNMP topology: an unreadable ambiguous-identity file is reported.** When two devices answer the same identifying value, the agent records that value in `snmp-ambiguous-ids` in its state directory, so no device takes it again after a restart. A file that existed but could not be read (permissions, disk error) was skipped without a trace. The agent now logs a warning once per target. Its in-memory record of which targets published under each identity is also forgotten after an hour without a new publication, instead of being kept for the life of the process.

- **Log files: a last line without a newline no longer restarts the tail.** A writer that appends output without a final newline, such as a scheduled `curl ... >> file`, grows the file by an incomplete line. The agent delivers complete lines only, so it rightly waits for the newline, but its stall check read this as a tail that stopped following its file: it restarted the tail and logged `tail does not follow its file; restarting it` every 2 seconds for as long as the line stayed incomplete, hours in some cases. Growth now counts as a stall only when it holds a complete line. The incomplete line is published once its newline is written. No line was lost before this fix; only the restarts and warnings go away.

- **Entities: the `monitors` link of a target that stops answering expires with the target.** The agent's `monitors` links ride on its own `service.instance`, which the consumer (Toise) receives in full at every cycle. When a target stopped answering, its `monitors` link left that set at once and Toise removed it, while the target itself was kept until its expiry. The same happened at every agent restart, before the probes had answered. The agent now keeps listing the link until the target's announced interval has passed since its last answer, plus one cycle: by then Toise has expired the target and the link went with it, so nothing is removed by the agent. The links are kept in `monitors-hold.json` in the agent's state directory, so a restart, even with the target still unreachable, keeps them too. The file is written only when a link appears, disappears, starts being held or comes back live, and at shutdown. A link is still removed at once when its probe is removed from the configuration or the probe reports the target gone. At the first start after this upgrade there is no saved file yet: the `monitors` link of a target that has not answered yet can disappear once, for one cycle, then comes back. Later restarts keep it.
