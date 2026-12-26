package agentmetrics

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
)

// fakeServices is a test double for ServicesMetricsSource.
type fakeServices struct {
	unc   int
	uncOK bool
	unk   int
	unkOK bool
}

func (f *fakeServices) Uncovered() (int, bool) { return f.unc, f.uncOK }
func (f *fakeServices) Unknown() (int, bool)   { return f.unk, f.unkOK }

// findRecord returns the record with the given name, or nil if absent.
func findRecord(records []otelmapper.OtelRecord, name string) *otelmapper.OtelRecord {
	for i := range records {
		if records[i].Name == name {
			return &records[i]
		}
	}
	return nil
}

func TestServicesMetricsBothPresent(t *testing.T) {
	SetUncoveredServicesSource(&fakeServices{unc: 7, uncOK: true, unk: 3, unkOK: true})
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})

	unc := findRecord(records, "senhub.agent.services.uncovered")
	if unc == nil {
		t.Fatal("uncovered gauge missing, want present")
	}
	if unc.Value != 7 {
		t.Errorf("uncovered Value = %v, want 7", unc.Value)
	}
	unk := findRecord(records, "senhub.agent.services.unknown")
	if unk == nil {
		t.Fatal("unknown gauge missing, want present")
	}
	if unk.Value != 3 {
		t.Errorf("unknown Value = %v, want 3", unk.Value)
	}
}

func TestServicesMetricsBothStale(t *testing.T) {
	SetUncoveredServicesSource(&fakeServices{uncOK: false, unkOK: false})
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})

	if r := findRecord(records, "senhub.agent.services.uncovered"); r != nil {
		t.Errorf("uncovered gauge present, want absent")
	}
	if r := findRecord(records, "senhub.agent.services.unknown"); r != nil {
		t.Errorf("unknown gauge present, want absent")
	}
}

func TestServicesMetricsUnknownOnly(t *testing.T) {
	// No-privilege case: uncovered is stale/absent but the blind spot
	// is still visible through the unknown gauge.
	SetUncoveredServicesSource(&fakeServices{uncOK: false, unk: 5, unkOK: true})
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})

	if r := findRecord(records, "senhub.agent.services.uncovered"); r != nil {
		t.Errorf("uncovered gauge present, want absent")
	}
	unk := findRecord(records, "senhub.agent.services.unknown")
	if unk == nil {
		t.Fatal("unknown gauge missing, want present")
	}
	if unk.Value != 5 {
		t.Errorf("unknown Value = %v, want 5", unk.Value)
	}
}

func TestServicesMetricsNoSource(t *testing.T) {
	SetUncoveredServicesSource(nil)
	t.Cleanup(func() { SetUncoveredServicesSource(nil) })

	records := BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()})

	if r := findRecord(records, "senhub.agent.services.uncovered"); r != nil {
		t.Errorf("uncovered gauge present, want absent")
	}
	if r := findRecord(records, "senhub.agent.services.unknown"); r != nil {
		t.Errorf("unknown gauge present, want absent")
	}
}
