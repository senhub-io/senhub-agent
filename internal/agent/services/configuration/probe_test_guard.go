package configuration

import (
	"sync"

	"senhub-agent.go/internal/agent/services/extension"

	"senhub-agent.go/internal/agent/services/logger"
)

// RefusedInheritedSecret: a probe test would run with a secret of the local
// (or overlay-adopted) probe that the test request did not carry sealed.
const RefusedInheritedSecret = "retarget_local_secret" // #nosec G101 - a refusal code, not a credential

// ProbeTestAdoptionRefusal is AdoptionRefusal plus the rule of a probe test: a test
// never runs with an inherited secret. Every parameter of local that carries a
// secret must be a key of p.Params. The secret-bearing parameters are those the
// local files list (reportedProbes) and those of specSecretKeys present in
// local.Params (an overlay may have supplied them). When the files cannot be
// read or do not list the probe, the list is unknown: refuse.
func ProbeTestAdoptionRefusal(local ProbeConfig, p extension.ManagedProbe, configPath string, specSecretKeys []string) string {
	if refusal := AdoptionRefusal(local, p, configPath); refusal != "" {
		return refusal
	}

	masked, secretBearing, ok := reportedProbes(configPath)
	if !ok {
		return RefusedInheritedSecret
	}
	if _, listed := masked[local.Name]; !listed {
		return RefusedInheritedSecret
	}

	for _, key := range secretBearing[local.Name] {
		if _, supplied := p.Params[key]; !supplied {
			return RefusedInheritedSecret
		}
	}
	for _, key := range specSecretKeys {
		if _, carriesSecret := local.Params[key]; !carriesSecret {
			continue
		}
		if _, supplied := p.Params[key]; !supplied {
			return RefusedInheritedSecret
		}
	}

	return ""
}

// MaskSubstituted masks, in s, every value configuration references resolved
// to and every value held by MaskTransient.
func MaskSubstituted(s string) string {
	return maskSubstituted(s)
}

var installLogMaskingOnce sync.Once

// InstallLogMasking makes the agent's log writer mask those values in every
// line. Idempotent.
func InstallLogMasking() {
	installLogMaskingOnce.Do(func() {
		logger.SetValueMasker(maskSubstituted)
	})
}
