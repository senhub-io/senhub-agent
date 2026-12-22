package probes_test

import (
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
)

var reviewedNonTargetConnectionParams = map[string]string{
	"database":             "a database on the target already chosen",
	"service_name":         "a name on the target already chosen",
	"protocol":             "how, not where",
	"protocol_version":     "how, not where",
	"version":              "which version to use, not where",
	"mode":                 "how, not where",
	"unit_id":              "a register address on the same device",
	"site":                 "a site on the same controller",
	"http_path":            "a path on the same host",
	"use_sudo":             "a local privilege setting",
	"insecure_skip_verify": "a local setting",
}

// TestEveryProbeSpecDeclaresAmbientCredentials makes ambient credential use an
// explicit decision. This allow-list fails closed, so a new probe cannot ship
// without deciding whether it relies on ambient credentials.
func TestEveryProbeSpecDeclaresAmbientCredentials(t *testing.T) {
	for _, p := range spec.Registered() {
		if p.AmbientCredentials == nil {
			t.Errorf("%s: AmbientCredentials must be set explicitly (true or false)", p.Type)
		}
	}
}

// TestConnectionParamsAreTargets ensures connection parameters identify a
// destination unless they are file paths or explicitly reviewed exceptions.
// The allow-list fails closed, so a new probe cannot ship with an unreviewed
// connection parameter.
func TestConnectionParamsAreTargets(t *testing.T) {
	for _, p := range spec.Registered() {
		for _, param := range p.Params {
			if param.Secret || (param.Group != "connection" && param.Group != "targets") {
				continue
			}
			if p.IsTarget(param.Key) || spec.IsFilePathParam(param.Key) {
				continue
			}
			if _, reviewed := reviewedNonTargetConnectionParams[param.Key]; reviewed {
				continue
			}
			t.Errorf("%s.%s is a connection parameter but not a target: mark it Destination or review it", p.Type, param.Key)
		}
	}
}
