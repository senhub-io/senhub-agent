package event

import (
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

func init() {
	outputspec.Register(outputspec.Output{
		Type: "event", DisplayName: "Events (syslog and Windows events)", Mode: outputspec.ModePush,
		Summary:  "Pushes syslog and Windows event records to an event intake as batches.",
		DocsPath: "docs/user-guide/docs/configuration.md", TestURLKey: "server_url",
		Params: []spec.ParamSpec{
			{Key: "server_url", Kind: spec.KindString, Required: true, Group: "connection", Description: "Base URL of the event intake; /event/insert is appended", Example: "https://events.example.com", Destination: true},
			{Key: "queue_size", Kind: spec.KindInt, Default: 1000, Group: "delivery", Description: "Records held before the oldest are dropped", AdoptOverridable: true},
			{Key: "sync_interval", Kind: spec.KindDuration, Default: "30s", Group: "delivery", Description: "Push cadence", AdoptOverridable: true},
			{Key: "backlog_path", Kind: spec.KindString, Group: "delivery", Description: "Directory holding events the intake has not acknowledged; empty means event-queue under the agent state directory", Destination: true},
			{Key: "backlog_max_bytes", Kind: spec.KindInt, Default: 134217728, Group: "delivery", Description: "Disk cap of the undelivered events, in bytes; the oldest are dropped past it", AdoptOverridable: true},
			{Key: "backlog_max_age", Kind: spec.KindDuration, Default: "24h", Group: "delivery", Description: "Undelivered events older than this are dropped", AdoptOverridable: true},
		},
	})
}
