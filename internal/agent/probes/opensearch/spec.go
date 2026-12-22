package opensearch

import "senhub-agent.go/internal/agent/probes"

func init() {
	probes.RegisterProbeSpec(probes.ProbeSpec{
		Testable:           true,
		AmbientCredentials: probes.Ambient(false),
		Type:               "opensearch", DisplayName: "OpenSearch", Category: "database",
		Summary:  "Cluster health, nodes and shards, plus JVM heap, indexing, search and thread pools of the local node of an OpenSearch cluster; one instance per node.",
		DocsPath: "docs/user-guide/docs/probes/opensearch.md", MultiInstance: true, DefaultInterval: 60,
		Params: []probes.ParamSpec{
			{Key: "endpoint", Kind: probes.KindString, Default: "http://localhost:9200", Essential: true, Group: "connection", Description: "Base URL of the node; https:// for a cluster with the security plugin", Example: "https://os01:9200"},
			{Key: "username", Kind: probes.KindString, Essential: true, Group: "auth", Description: "Basic-auth user; empty when the security plugin is disabled"},
			{Key: "password", Kind: probes.KindString, Secret: true, Essential: true, Group: "auth", Description: "Basic-auth password"},
			{Key: "timeout", Kind: probes.KindInt, Default: 10, TestOverridable: true, Group: "collection", Description: "HTTP request timeout in seconds"},
			{Key: "interval", Kind: probes.KindInt, Default: 60, Group: "collection", Description: "Seconds between collections"},
			{Key: "instance_name", Kind: probes.KindString, Group: "identity", Description: "Stable identity override for this node"},
		},
	})
}
