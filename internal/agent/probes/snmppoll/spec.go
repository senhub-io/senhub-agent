package snmppoll

import "senhub-agent.go/internal/agent/probes"

func init() {
	probes.RegisterProbeSpec(probes.ProbeSpec{
		AmbientCredentials: probes.Ambient(false),
		Type:               "snmp_poll", DisplayName: "SNMP Poll", Category: "network",
		Summary:  "Polls one network device by SNMP (v2c or v3) and, optionally, crawls its neighbours; one instance per device.",
		DocsPath: "docs/user-guide/docs/probes/snmp-poll.md", MultiInstance: true, DefaultInterval: 60,
		Params: []probes.ParamSpec{
			{Key: "target", Kind: probes.KindString, Required: true, Group: "connection", Description: "Device address or hostname"},
			{Key: "port", Kind: probes.KindInt, Default: 161, Group: "connection", Description: "SNMP UDP port"},
			{Key: "version", Kind: probes.KindString, Default: "v2c", Enum: []string{"v2c", "v3", "2c", "3", "2"}, Essential: true, Group: "connection", Description: "SNMP version; v1 is refused"},
			{Key: "community", Kind: probes.KindString, Default: "public", Secret: true, EssentialWhen: []probes.Condition{{Key: "version", Values: []string{"v2c", "2c", "2"}}}, Group: "auth", Description: "Community string (v2c)"},
			{Key: "v3", Kind: probes.KindBlock, EssentialWhen: []probes.Condition{{Key: "version", Values: []string{"v3", "3"}}}, Group: "auth", Description: "USM credentials, required with version v3", Fields: []probes.ParamSpec{
				{Key: "username", Kind: probes.KindString, Required: true, Description: "USM user"},
				{Key: "auth_protocol", Kind: probes.KindString, Enum: []string{"MD5", "SHA", "SHA224", "SHA256", "SHA384", "SHA512"}, Description: "Authentication protocol; empty for none"},
				{Key: "auth_passphrase", Kind: probes.KindString, Secret: true, Description: "Required with auth_protocol"},
				{Key: "priv_protocol", Kind: probes.KindString, Enum: []string{"DES", "AES", "AES192", "AES256"}, Description: "Privacy protocol; needs auth_protocol"},
				{Key: "priv_passphrase", Kind: probes.KindString, Secret: true, Description: "Required with priv_protocol"},
			}},
			{Key: "retries", Kind: probes.KindInt, Default: 2, TestOverridable: true, Group: "collection", Description: "Retries per request"},
			{Key: "max_routes", Kind: probes.KindInt, Default: 500, TestOverridable: true, Group: "collection", Description: "Maximum number of route entities emitted per device"},
			{Key: "include_system_routes", Kind: probes.KindBool, Default: false, TestOverridable: true, Group: "collection", Description: "Also publish the routes left out by default: reject, blackhole, multicast, loopback, link-local, local routes to the device's published addresses and to subnet broadcast addresses"},
			{Key: "neighbors", Kind: probes.KindBool, Default: false, TestOverridable: true, Group: "collection", Description: "Publish every MAC a device learned (bridge forwarding and ARP tables) as a network.neighbor entity, linked to its port and, when known, to the interface that owns it"},
			{Key: "max_neighbors", Kind: probes.KindInt, Default: 1000, TestOverridable: true, Group: "collection", Description: "Maximum number of network.neighbor entities emitted per device when neighbors is on"},
			{Key: "timeout", Kind: probes.KindDuration, Default: "5s", TestOverridable: true, Group: "collection", Description: "Per-request timeout"},
			{Key: "interval", Kind: probes.KindDuration, Default: "60s", Group: "collection", Description: "Metric polling cadence"},
			{Key: "topology_interval", Kind: probes.KindDuration, Default: "1m", Group: "collection", Description: "Entity and topology sweep cadence"},
			{Key: "mibs", Kind: probes.KindStringList, Enum: []string{"mib-2", "if-mib"}, Essential: true, TestOverridable: true, Group: "metrics", Description: "Built-in MIB modules to poll; this or custom_mappings is required"},
			{Key: "interfaces", Kind: probes.KindBlock, TestOverridable: true, Group: "metrics", Description: "Selects which interfaces get per-interface metric series (if-mib); topology entities always keep every interface", Fields: []probes.ParamSpec{
				{Key: "include", Kind: probes.KindStringList, Description: "Regular expressions; an interface is kept when its ifName or ifDescr matches one. Default: all", FreeText: true},
				{Key: "exclude", Kind: probes.KindStringList, Description: "Regular expressions; an interface whose ifName or ifDescr matches one is dropped", FreeText: true},
				{Key: "types", Kind: probes.KindStringList, Description: "ifType allow-list, by name (ethernetCsmacd, ieee8023adLag, l2vlan...) or IANAifType number"},
				{Key: "admin_up_only", Kind: probes.KindBool, Default: false, Description: "Keep only interfaces whose ifAdminStatus is up; re-read at each topology sweep"},
				{Key: "oper_up_only", Kind: probes.KindBool, Default: false, Description: "Keep only interfaces whose ifOperStatus is up; re-read at each topology sweep"},
				{Key: "max_interfaces", Kind: probes.KindInt, Description: "Cap on the interfaces kept, lowest ifIndex first; a warning is logged when it cuts"},
			}},
			{Key: "mib_paths", Kind: probes.KindStringList, HostFile: true, Group: "metrics", Description: "Local MIB files or folders used to name custom mappings"},
			{Key: "custom_mappings", Kind: probes.KindBlockList, Group: "metrics", Description: "OID to metric mappings", Fields: []probes.ParamSpec{
				{Key: "oid", Kind: probes.KindString, Required: true, Description: "OID, leading dot optional"},
				{Key: "metric", Kind: probes.KindString, Description: "Metric name; resolved from mib_paths when omitted"},
				{Key: "type", Kind: probes.KindString, Default: "gauge", Enum: []string{"gauge", "counter", "auto"}, Description: "How the value is reported: a gauge as read, a counter as a monotonic total, or `auto` to take the type from the configured mib_paths (resolved at startup, fixed for the process; switching an existing mapping to `auto` can change its type and start a new series)"},
				{Key: "index_label", Kind: probes.KindString, Description: "Walk the OID as a table and tag rows with this label"},
			}},
			{Key: "discovery", Kind: probes.KindBlock, Group: "discovery", Description: "Topology crawl from seed devices: every device found through LLDP, within allowed_cidrs, is put on the map (topology only, no metrics)", Fields: []probes.ParamSpec{
				{Key: "seeds", Kind: probes.KindStringList, Description: "Entry-point device addresses; default: the host's default gateways"},
				{Key: "seed_from_host", Kind: probes.KindBool, Default: true, Description: "Add the host's default gateways as crawl seeds"},
				{Key: "profile", Kind: probes.KindBlock, Required: true, Description: "Credentials for crawled devices (v2c only)", Fields: []probes.ParamSpec{
					{Key: "version", Kind: probes.KindString, Default: "v2c", Enum: []string{"v2c", "2c", "2"}, Description: "SNMP version used to probe the discovered devices"},
					{Key: "community", Kind: probes.KindString, Required: true, Secret: true, Description: "Community string used to probe the discovered devices"},
				}},
				{Key: "allowed_cidrs", Kind: probes.KindStringList, Description: "The crawl never leaves these ranges; default: the host's own private networks"},
				{Key: "max_devices", Kind: probes.KindInt, Default: 200, Description: "Hard cap on the number of discovered devices"},
				{Key: "max_hops", Kind: probes.KindInt, Default: 4, Description: "Crawl depth from the seeds"},
				{Key: "interval", Kind: probes.KindDuration, Description: "Crawl cadence; topology_interval by default"},
				{Key: "governance_rules", Kind: probes.KindBlockList, Description: "Per-device governance by match", Fields: []probes.ParamSpec{
					{Key: "match", Kind: probes.KindBlock, Description: "Conditions a device must all meet; an empty match applies to every device", Fields: []probes.ParamSpec{
						{Key: "cidr", Kind: probes.KindString, Description: "Address range the polled address must fall in"},
						{Key: "vendor", Kind: probes.KindString, Description: "Vendor name from sysObjectID, compared case-insensitively"},
						{Key: "sysname", Kind: probes.KindString, Description: "Regular expression the device sysName must match", FreeText: true},
					}},
					{Key: "governance", Kind: probes.KindBlock, Description: "Ownership, criticality and location applied to devices this rule matches", Fields: probes.GovernanceFields()},
				}},
			}},
			{Key: "governance", Kind: probes.KindBlock, Group: "governance", Description: "Ownership, criticality and location of the device", Fields: probes.GovernanceFields()},
		},
	})
}
