package configuration

import (
	"reflect"
	"testing"
)

func TestDropRemovedLogStrategiesFailClosed(t *testing.T) {
	probes := []ProbeConfig{
		{Name: "a", LogStrategies: []string{"event"}},
		{Name: "b", LogStrategies: []string{"event", "otlp"}},
		{Name: "c"},
	}

	notices := dropRemovedLogStrategies(probes, nil)

	if got := probes[0].LogStrategies; got == nil || len(got) == 0 {
		t.Fatalf("a LogStrategies = %#v, want the original non-empty list", got)
	}
	if want := []string{"event"}; !reflect.DeepEqual(probes[0].LogStrategies, want) {
		t.Errorf("a LogStrategies = %#v, want %#v", probes[0].LogStrategies, want)
	}
	if want := []string{"otlp"}; !reflect.DeepEqual(probes[1].LogStrategies, want) {
		t.Errorf("b LogStrategies = %#v, want %#v", probes[1].LogStrategies, want)
	}
	if probes[2].LogStrategies != nil {
		t.Errorf("c LogStrategies = %#v, want nil", probes[2].LogStrategies)
	}

	if len(notices) != 2 {
		t.Fatalf("notices = %#v, want notices for a and b only", notices)
	}
	byProbe := make(map[string]RemovedOutputNotice, len(notices))
	for _, notice := range notices {
		byProbe[notice.Probe] = notice
	}
	a, ok := byProbe["a"]
	if !ok {
		t.Fatal("missing notice for probe a")
	}
	if !a.NoLogOutput {
		t.Error("a notice NoLogOutput = false, want true")
	}
	b, ok := byProbe["b"]
	if !ok {
		t.Fatal("missing notice for probe b")
	}
	if b.NoLogOutput {
		t.Error("b notice NoLogOutput = true, want false")
	}
	if _, ok := byProbe["c"]; ok {
		t.Error("unexpected notice for probe c")
	}
}
