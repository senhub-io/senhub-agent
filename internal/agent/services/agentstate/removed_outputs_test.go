package agentstate

import (
	"reflect"
	"testing"
)

func resetRemovedOutputsTestState(t *testing.T) {
	t.Helper()
	ResetRemovedOutputsForTest()
	ResetEventsForTest()
	t.Cleanup(func() {
		ResetRemovedOutputsForTest()
		ResetEventsForTest()
	})
}

func TestRemovedOutputsSetGetSortAndCopy(t *testing.T) {
	resetRemovedOutputsTestState(t)

	input := []RemovedOutput{
		{Output: "senhub", File: "/z", RemovedIn: "0.7.5"},
		{Output: "event", Probe: "p2"},
		{Output: "event", File: "/a"},
		{Output: "event", Probe: "p1"},
	}
	want := []RemovedOutput{
		{Output: "event", Probe: "p1"},
		{Output: "event", Probe: "p2"},
		{Output: "event", File: "/a"},
		{Output: "senhub", File: "/z", RemovedIn: "0.7.5"},
	}

	SetRemovedOutputs(input)
	input[0].Output = "mutated"

	got := GetRemovedOutputs()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("GetRemovedOutputs() = %#v, want %#v", got, want)
	}

	got[0].Probe = "mutated"
	if again := GetRemovedOutputs(); !reflect.DeepEqual(again, want) {
		t.Fatalf("returned slice aliases stored state: %#v", again)
	}
}

func TestRemovedOutputsRecordOnlyNewEntries(t *testing.T) {
	resetRemovedOutputsTestState(t)

	list := []RemovedOutput{
		{
			Output:      "senhub",
			File:        "/etc/agent/senhub.yaml",
			RemovedIn:   "0.7.5",
			Replacement: "otlp metrics",
		},
		{
			Output:      "event",
			Probe:       "cpu",
			RemovedIn:   "0.7.5",
			Replacement: "otlp logs",
		},
	}
	SetRemovedOutputs(list)

	events := GetEvents()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2: %#v", len(events), events)
	}
	bySubject := map[string]Event{}
	for _, event := range events {
		bySubject[event.Subject] = event
		if event.Level != EventWarn || event.Kind != EventKindOutput {
			t.Errorf("unexpected event level/kind: %#v", event)
		}
	}
	if got, want := bySubject["senhub"].Message, "removed in 0.7.5, ignored (/etc/agent/senhub.yaml); use otlp metrics"; got != want {
		t.Errorf("senhub message = %q, want %q", got, want)
	}
	if got, want := bySubject["event"].Message, "removed in 0.7.5, ignored (probe cpu); use otlp logs"; got != want {
		t.Errorf("event message = %q, want %q", got, want)
	}

	SetRemovedOutputs(list)
	if got := len(GetEvents()); got != 2 {
		t.Fatalf("setting the same list added events: got %d, want 2", got)
	}

	updated := append(append([]RemovedOutput(nil), list...), RemovedOutput{
		Output:      "event",
		File:        "/etc/agent/other.yaml",
		RemovedIn:   "0.7.5",
		Replacement: "otlp logs",
	})
	SetRemovedOutputs(updated)
	if got := len(GetEvents()); got != 3 {
		t.Fatalf("setting one new entry produced %d total events, want 3", got)
	}
}

func TestResetRemovedOutputsForTest(t *testing.T) {
	resetRemovedOutputsTestState(t)

	SetRemovedOutputs([]RemovedOutput{{Output: "event", File: "/tmp/event.yaml"}})
	ResetRemovedOutputsForTest()
	if got := GetRemovedOutputs(); got != nil {
		t.Fatalf("GetRemovedOutputs() after reset = %#v, want nil", got)
	}
}
