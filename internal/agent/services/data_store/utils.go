// senhub-agent/internal/agent/services/data_store/utils.go

package data_store

import (
	"senhub-agent.go/internal/agent/tags"
)

// PRTG utility functions

var (
	// Value of the tag with this name will be used as PRTG metric id.
	// The placeholder [name] will be replaced by the metric name.
	PrtgTagName = "prtg_metric_id"
	// Value of the tag with this name is used verbatim as the PRTG
	// channel name. Unlike PrtgTagName it is honoured by the pull
	// endpoint too, so renaming via this tag rewrites channel history.
	PrtgChannelExactTagName = "prtg_channel_exact"
)

// CreatePrtgMetricIdTag creates a PRTG metric ID tag for probes to use
func CreatePrtgMetricIdTag(metricId string) tags.Tag {
	return tags.Tag{
		Key:     PrtgTagName,
		Value:   metricId,
		Private: true,
	}
}

// CreatePrtgChannelExactTag creates a tag whose value is used as the
// exact PRTG channel name, with no template substitution.
func CreatePrtgChannelExactTag(channel string) tags.Tag {
	return tags.Tag{
		Key:     PrtgChannelExactTagName,
		Value:   channel,
		Private: true,
	}
}
