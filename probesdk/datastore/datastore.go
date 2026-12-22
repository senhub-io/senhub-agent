// Package data_store is the public mirror of the small slice of the
// agent data store that probe code references directly
// (senhub-agent.go/internal/agent/services/data_store). The bulk of the
// data store (buffer, otelmapper, transformers, strategies) stays
// internal — probes only need the datapoint type, the strategy router
// interface, and the PRTG tag helpers.
package data_store

import (
	ids "senhub-agent.go/internal/agent/services/data_store"
	itags "senhub-agent.go/internal/agent/tags"
)

type (
	// DataPoint is an alias of datapoint.DataPoint, kept here because
	// most probe code historically refers to it through the data_store
	// qualifier.
	DataPoint = ids.DataPoint
	// StrategyRouter is the sink-routing interface a probe may consult
	// to learn which strategies are active.
	StrategyRouter = ids.StrategyRouter
)

// CreatePrtgMetricIdTag builds the discriminant tag PRTG uses to key a
// metric channel.
func CreatePrtgMetricIdTag(metricID string) itags.Tag {
	return ids.CreatePrtgMetricIdTag(metricID)
}

// CreatePrtgChannelExactTag builds a tag whose value is used as the
// exact PRTG channel name by both the pull and push PRTG outputs.
// Unlike prtg_metric_id it is honoured by the pull endpoint too, so
// only set it where channel names must match byte for byte; renaming a
// channel this way loses its history in PRTG.
func CreatePrtgChannelExactTag(channel string) itags.Tag {
	return ids.CreatePrtgChannelExactTag(channel)
}
