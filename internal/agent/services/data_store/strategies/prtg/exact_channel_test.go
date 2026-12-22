package prtg

import (
	"testing"

	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func TestPushChannelNameExactWins(t *testing.T) {
	s := &SyncStrategyPrtg{}
	p := datapoint.DataPoint{
		Name: "a.b",
		Tags: []tags.Tag{
			{Key: "prtg_metric_id", Value: "id_[name]", Private: true},
			{Key: "prtg_channel_exact", Value: "Http Server Errors", Private: true},
		},
	}

	if got := s.channelName(p); got != "Http Server Errors" {
		t.Errorf("channelName = %q, want %q", got, "Http Server Errors")
	}
	if got := metricId(p); got != "Http Server Errors" {
		t.Errorf("metricId = %q, want %q", got, "Http Server Errors")
	}
}

func TestPushChannelNameMetricIDUnchanged(t *testing.T) {
	s := &SyncStrategyPrtg{}
	p := datapoint.DataPoint{
		Name: "packetLoss",
		Tags: []tags.Tag{
			{Key: "prtg_metric_id", Value: "ping_gateway_[name]", Private: true},
		},
	}

	if got := s.channelName(p); got != "ping_gateway_packetLoss" {
		t.Errorf("channelName = %q, want %q", got, "ping_gateway_packetLoss")
	}
	if got := metricId(p); got != "ping_gateway_packetLoss" {
		t.Errorf("metricId = %q, want %q", got, "ping_gateway_packetLoss")
	}
}
