package zabbix

import (
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

func init() {
	outputspec.Register(outputspec.Output{
		Type: "zabbix", DisplayName: "Zabbix (active agent)", Mode: outputspec.ModePush,
		Summary:  "Registers this host on a Zabbix server or proxy and pushes the collected values as an active agent.",
		DocsPath: "docs/user-guide/docs/zabbix.md",
		Params: []spec.ParamSpec{
			{Key: "server", Kind: spec.KindString, Required: true, Group: "connection", Description: "Zabbix server or proxy, host:port; 10051 when the port is omitted. Several addresses separated by commas name a proxy group, whose members redirect the agent to whichever holds this host", Example: "zabbix.example.com:10051", Destination: true, CommaList: true},
			{Key: "hostname", Kind: spec.KindString, Group: "connection", Description: "Name this host registers under; the machine's host name by default", Destination: true, LocalName: true},
			{Key: "host_metadata", Kind: spec.KindString, Default: defaultHostMetadata, Group: "connection", Description: "Sent with every check-list request; the autoregistration action matches on it to pick groups and templates. The agent appends its operating system, so \"senhub-agent\" registers as \"senhub-agent linux\", which is how the per-platform templates are chosen", Destination: true},
			{Key: "interval", Kind: spec.KindDuration, Default: "60s", Group: "delivery", Description: "Push cadence of the collected values", AdoptOverridable: true},
			{Key: "refresh_interval", Kind: spec.KindDuration, Default: "120s", Group: "delivery", Description: "How often the item list is asked again", AdoptOverridable: true},
			{Key: "heartbeat_interval", Kind: spec.KindDuration, Default: "60s", Group: "delivery", Description: "Heartbeat cadence; the server declares the host unavailable after twice that", AdoptOverridable: true},
			{Key: "timeout", Kind: spec.KindDuration, Default: "10s", Group: "delivery", Description: "Bound on one connection, request and reply", AdoptOverridable: true},
			{Key: "key_prefix", Kind: spec.KindString, Default: defaultKeyPrefix, Group: "delivery", Description: "First segment of every item key", AdoptOverridable: true},
			{Key: "passive", Kind: spec.KindBlock, Group: "passive", Description: "Listener the server polls like a classic agent: answers agent.ping and the same item keys", Inbound: true, Fields: []spec.ParamSpec{
				{Key: "enabled", Kind: spec.KindBool, Default: false, Description: "Answer the server's polls on the passive port", Inbound: true},
				{Key: "bind_address", Kind: spec.KindString, Default: defaultPassiveBind, Description: "Address the listener binds to", Inbound: true},
				{Key: "port", Kind: spec.KindInt, Default: defaultPassivePort, Description: "Port the listener binds to; sent to the server so autoregistration creates the interface on it", Inbound: true},
				{Key: "allow", Kind: spec.KindStringList, Description: "Addresses or CIDR ranges allowed to poll the passive port; every configured server address when empty, since any member of a proxy group may be the one polling", Inbound: true},
				{Key: "advertise", Kind: spec.KindString, Description: "Address or name the server should poll, sent with the registration; without it Zabbix records where the packets came from, which is the translation behind NAT", Example: "web-01.example.com", Inbound: true},
				{Key: "tls", Kind: spec.KindBlock, Description: "Encryption of the polled port, by certificate or pre-shared key, configured apart from the outbound connection because the roles are opposite", Inbound: true, Fields: []spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool, Default: false, Description: "Encrypt what the server polls; needs cert_file and key_file, or psk_identity and psk_file", Inbound: true},
					{Key: "cert_file", Kind: spec.KindString, Description: "Certificate the agent presents to whoever polls it", Inbound: true},
					{Key: "key_file", Kind: spec.KindString, Secret: true, Description: "Private key of that certificate", Inbound: true},
					{Key: "ca_file", Kind: spec.KindString, Description: "Authority that signed the server's certificate; when set, a poller must present one it signed", Inbound: true},
					{Key: "psk_identity", Kind: spec.KindString, Description: "Pre-shared key identity, the one set on the host in Zabbix; instead of a certificate", Inbound: true},
					{Key: "psk_file", Kind: spec.KindString, Description: "File holding the pre-shared key, hex-encoded as Zabbix writes it; readable by the service account", Inbound: true},
				}},
			}},
			{Key: "tls", Kind: spec.KindBlock, Group: "tls", Description: "Encryption of the connection to the server, by certificate or pre-shared key (PSK)", Destination: true, Fields: []spec.ParamSpec{
				{Key: "enabled", Kind: spec.KindBool, Default: false, Description: "Encrypt the connection with TLS", Destination: true},
				{Key: "ca_file", Kind: spec.KindString, Description: "CA certificate that signed the server's certificate", Destination: true},
				{Key: "cert_file", Kind: spec.KindString, Description: "Client certificate presented to the server", Destination: true},
				{Key: "key_file", Kind: spec.KindString, Secret: true, Description: "Private key of the client certificate", Destination: true},
				{Key: "server_name", Kind: spec.KindString, Description: "Name expected in the server's certificate when it differs from the address", Destination: true},
				{Key: "insecure_skip_verify", Kind: spec.KindBool, Default: false, Description: "Skip the server certificate check", Destination: true},
				{Key: "psk_identity", Kind: spec.KindString, Description: "Pre-shared key identity, as set on the host or in autoregistration in Zabbix; instead of a certificate", Destination: true},
				{Key: "psk_file", Kind: spec.KindString, Description: "File holding the pre-shared key, hex-encoded as Zabbix writes it; readable by the service account", Destination: true},
			}},
		},
	})
}
