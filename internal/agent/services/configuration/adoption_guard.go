package configuration

import (
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

// Refusal codes of AdoptionRefusal; they are the overlay's adoption codes.
const (
	AdoptRefusedTypeMismatch   = "adopt_type_mismatch"
	AdoptRefusedDisabled       = "target_disabled_locally"
	AdoptRefusedEnvDefined     = "adopt_env_defined"
	AdoptRefusedBounds         = "bounds"
	AdoptRefusedRetargetSecret = "adopt_retarget_with_local_secret" // #nosec G101 - a refusal code, not a credential
)

// AdoptionRefusal reports why the managed definition p may not replace the
// local probe local, or "" when it may. configPath locates the local files
// that say which parameters of the probe carry a secret.
//
// A remote overlay must not retarget a local probe while a local secret-bearing
// parameter is left behind: the secret would be sent to the new target. When
// the file cannot be read or does not list the probe, the secret-bearing list
// is unknown, so a retarget cannot be proven safe and is refused.
func AdoptionRefusal(local ProbeConfig, p extension.ManagedProbe, configPath string) string {
	if local.Type != p.Type {
		return AdoptRefusedTypeMismatch
	}
	if local.Enabled != nil && !*local.Enabled {
		return AdoptRefusedDisabled
	}
	if len(EnvProbeSources([]string{p.Name})[p.Name]) > 0 {
		return AdoptRefusedEnvDefined
	}
	if p.Interval != 0 && (p.Interval < minOverlayInterval || p.Interval > maxOverlayInterval) {
		return AdoptRefusedBounds
	}
	if _, ok := p.Params["interval"]; ok {
		return AdoptRefusedBounds
	}

	retargets := false
	for k := range p.Params {
		if isAdoptionTarget(p.Type, k) {
			if _, exists := local.Params[k]; !exists || !sameParamValue(p.Params[k], local.Params[k]) {
				retargets = true
				break
			}
		}
	}
	if !retargets {
		return ""
	}

	_, secretBearing, ok := reportedProbes(configPath)
	// A probe the file report does not list has an unknown secret list too.
	if _, listed := secretBearing[p.Name]; !ok || !listed {
		return AdoptRefusedRetargetSecret
	}
	for _, name := range secretBearing[p.Name] {
		if _, ok := p.Params[name]; !ok {
			return AdoptRefusedRetargetSecret
		}
	}
	return ""
}

// isAdoptionTarget reports whether key says where a probe of that type
// connects: declared Destination in its spec, or recognised by name.
func isAdoptionTarget(probeType, key string) bool {
	if p, ok := spec.For(probeType); ok {
		return p.IsTarget(key)
	}
	return extension.IsTargetParam(key)
}
