package extension

import (
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

// CatalogParam is one parameter of a probe type in the catalogue.
type CatalogParam struct {
	Name     string
	Kind     string // "string","int","float","bool","duration","string_list","block","map","block_list"
	Required bool
	Secret   bool
}

// CatalogProbe is one registered probe type with its parameter specs.
type CatalogProbe struct {
	Type   string
	Params []CatalogParam
}

// CatalogOutput is one registered output type with its whole parameter
// description.
type CatalogOutput struct {
	Type        string
	DisplayName string
	Summary     string
	Mode        string // "pull" or "push"
	Singleton   bool
	Params      []spec.ParamSpec
}

// FullCatalog is every registered probe and output type with the whole
// parameter description each declares: kinds unmerged, nested fields,
// defaults, conditions and form metadata. Licence and platform verdicts
// are not part of it; the caller asks Host.Authorized and Probe.RunsOn.
type FullCatalog struct {
	Probes  []spec.Probe
	Outputs []CatalogOutput
}

// RegisteredCatalog reads the probe and output registries. Both lists are
// sorted by type. The specs are shared with the registry: callers must not
// modify them (spec.CatalogParams returns a copy to work on).
func RegisteredCatalog() FullCatalog {
	registeredProbes := spec.Registered()
	probes := make([]spec.Probe, len(registeredProbes))
	copy(probes, registeredProbes)

	registeredOutputs := outputspec.Registered()
	outputs := make([]CatalogOutput, len(registeredOutputs))
	for i, output := range registeredOutputs {
		outputs[i] = CatalogOutput{
			Type:        output.Type,
			DisplayName: output.DisplayName,
			Summary:     output.Summary,
			Mode:        string(output.Mode),
			Singleton:   output.Singleton,
			Params:      output.Params,
		}
	}

	return FullCatalog{
		Probes:  probes,
		Outputs: outputs,
	}
}
