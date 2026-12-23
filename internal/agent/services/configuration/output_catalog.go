package configuration

import "senhub-agent.go/internal/agent/probes/spec"

// PublishedOutputParams returns the parameter specification read by a fleet server.
// The console keeps the registry's own specification because it may edit these
// parameters, so only this copy marks host files and listeners as file-only.
func PublishedOutputParams(params []spec.ParamSpec) []spec.ParamSpec {
	return copyPublishedOutputParams(params, params, nil)
}

func copyPublishedOutputParams(root, current []spec.ParamSpec, prefix []string) []spec.ParamSpec {
	if current == nil {
		return nil
	}

	published := make([]spec.ParamSpec, len(current))
	for i, param := range current {
		path := append(append([]string(nil), prefix...), param.Key)
		published[i] = param
		published[i].FileOnly = param.FileOnly || classifyOutputPath(root, path).localOnly()
		published[i].Fields = copyPublishedOutputParams(root, param.Fields, path)
	}
	return published
}
