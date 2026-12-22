package errpt

import (
	"senhub-agent.go/internal/agent/probes"
)

func init() {
	probes.RegisterProbeSpec(probes.ProbeSpec{
		Type:               "errpt",
		DisplayName:        "AIX error log",
		Category:           "logs",
		Summary:            "Reads new entries of the AIX error log (errpt) and emits them as logs, with counters by class and type (AIX only).",
		DocsPath:           "docs/user-guide/docs/probes/errpt.md",
		MultiInstance:      false,
		Platforms:          []string{"aix"},
		DefaultInterval:    60,
		AmbientCredentials: probes.Ambient(false),
		Params: []probes.ParamSpec{
			{
				Key:         "interval",
				Kind:        probes.KindInt,
				Default:     60,
				Group:       "collection",
				Description: "Polling interval in seconds",
			},
			{
				Key:         "bookmark_path",
				Kind:        probes.KindString,
				Group:       "source",
				Description: "Path of the file used to persist the last processed entry",
			},
			{
				Key:         "start_at",
				Kind:        probes.KindString,
				Default:     "end",
				Enum:        []string{"end", "beginning"},
				Group:       "source",
				Description: "Whether to skip existing entries or publish them on the first poll without a bookmark",
			},
			{
				Key:         "classes",
				Kind:        probes.KindStringList,
				Enum:        []string{"H", "S", "O", "U"},
				Group:       "filter",
				Description: "Entry classes to publish; empty publishes all classes",
			},
			{
				Key:         "types",
				Kind:        probes.KindStringList,
				Enum:        []string{"PERM", "TEMP", "PERF", "PEND", "INFO", "UNKN"},
				Group:       "filter",
				Description: "Entry types to publish; empty publishes all types",
			},
			{
				Key:         "exclude_identifiers",
				Kind:        probes.KindStringList,
				Group:       "filter",
				Description: "Entry identifiers to exclude from publishing",
				Example:     "9DBCFDEE",
			},
		},
	})
}
