package configuration

import (
	"github.com/rs/zerolog/log"

	"senhub-agent.go/internal/agent/probes/spec"
)

// refusesNetworkPath refuses network paths because on Windows opening one sends the service account's credentials to the server it names.
func (t *overlayTarget) refusesNetworkPath(kind, name string, params []spec.ParamSpec, managed, local map[string]any) bool {
	path := spec.NetworkPath(params, managed, local)
	if path == "" {
		return false
	}
	reason := "param_invalid:" + path
	if t.refusals == nil {
		t.refusals = make(map[string]string)
	}
	t.refusals[elementKey(kind, name)] = reason
	if t.newRefusal(kind, name, reason) {
		log.Warn().
			Str("kind", kind).
			Str("name", name).
			Str("param", path).
			Msg("Managed element not applied: a parameter names a network path")
	}
	return true
}

// ElementRefusal implements extension.OverlayRefusals.
func (t *overlayTarget) ElementRefusal(kind, name string) string {
	return t.refusals[elementKey(kind, name)]
}

func elementKey(kind, name string) string {
	return kind + "\x00" + name
}
