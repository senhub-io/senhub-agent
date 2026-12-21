package probes_test

import (
	"encoding/json"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
)

func TestProbeSpecsCarryValidFormMetadata(t *testing.T) {
	registered := spec.Registered()
	if len(registered) == 0 {
		t.Fatal("no probe specs registered")
	}

	for _, s := range registered {
		for _, problem := range spec.SchemaProblems(s.Params) {
			t.Errorf("%s: %s", s.Type, problem)
		}
		if _, err := json.Marshal(spec.ProbeEntryV2(s, true)); err != nil {
			t.Errorf("%s: marshal catalog entry: %v", s.Type, err)
		}
	}

	for _, problem := range spec.SchemaProblems(spec.GovernanceFields()) {
		t.Errorf("governance fields: %s", problem)
	}
}
