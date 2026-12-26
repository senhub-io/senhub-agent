package agentmetrics

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
)

type fakeUncovered struct {
	v  int
	ok bool
}

func (f fakeUncovered) Value() (int, bool) { return f.v, f.ok }

// findUncoveredRecord recherche la jauge des services non couverts dans records.
func findUncoveredRecord(records []otelmapper.OtelRecord) *otelmapper.OtelRecord {
	for i := range records {
		if records[i].Name == "senhub.agent.services.uncovered" {
			return &records[i]
		}
	}
	return nil
}

func TestUncoveredServicesGaugePresent(t *testing.T) {
	SetUncoveredServicesSource(fakeUncovered{v: 7, ok: true})
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})
	rec := findUncoveredRecord(records)
	if rec == nil {
		t.Fatal("gauge senhub.agent.services.uncovered absente, attendue présente")
	}
	if rec.Value != 7 {
		t.Errorf("Value = %v, attendu 7", rec.Value)
	}
}

func TestUncoveredServicesGaugeAbsentWhenStale(t *testing.T) {
	SetUncoveredServicesSource(fakeUncovered{ok: false})
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})
	if rec := findUncoveredRecord(records); rec != nil {
		t.Errorf("gauge senhub.agent.services.uncovered présente (Value=%v), attendue absente", rec.Value)
	}
}

func TestUncoveredServicesGaugeAbsentWhenNoSource(t *testing.T) {
	SetUncoveredServicesSource(nil)
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})
	if rec := findUncoveredRecord(records); rec != nil {
		t.Errorf("gauge senhub.agent.services.uncovered présente (Value=%v), attendue absente sans source", rec.Value)
	}
}
