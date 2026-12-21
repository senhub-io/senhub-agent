package strategyreg

import (
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

func TestOutputSpecsCarryValidFormMetadata(t *testing.T) {
	registered := outputspec.Registered()
	if len(registered) == 0 {
		t.Fatal("no output specs registered")
	}

	for _, o := range registered {
		for _, problem := range spec.SchemaProblems(o.Params) {
			t.Errorf("%s: %s", o.Type, problem)
		}
	}
}
