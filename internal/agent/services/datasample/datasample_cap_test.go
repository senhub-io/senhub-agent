package datasample

import (
	"fmt"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func TestRecord_CapsTheNumberOfProbes(t *testing.T) {
	b := New()
	record := func(name string) {
		b.Record([]datapoint.DataPoint{{
			Name:      "m",
			Timestamp: time.Now(),
			Value:     1,
			Tags: []tags.Tag{
				{Key: "probe_name", Value: name},
				{Key: "probe_type", Value: "t"},
			},
		}}, nil)
	}

	for i := 0; i < maxProbes+10; i++ {
		record(fmt.Sprintf("p%04d", i))
	}

	if got := len(b.Snapshot("", 1)); got != maxProbes {
		t.Fatalf("Snapshot returned %d probes, want %d", got, maxProbes)
	}

	record("p0000")
	snapshot := b.Snapshot("p0000", 50)
	if len(snapshot) != 1 {
		t.Fatalf("Snapshot returned %d probes, want 1", len(snapshot))
	}
	if got := len(snapshot[0].Points); got != 2 {
		t.Fatalf("Snapshot returned %d points, want 2", got)
	}
}
