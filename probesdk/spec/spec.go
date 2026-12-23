// Package spec is the public mirror of the agent's probe parameter schema
// (senhub-agent.go/internal/agent/probes/spec). A probe declares its
// parameters once, from an init(), and the web configurator, the
// catalogue and `agent config check` all read that declaration. Probe
// packages from the separate senhub-agent-enterprise module use this
// mirror because Go forbids importing senhub-agent.go/internal/... across
// module boundaries.
package spec

import ispec "senhub-agent.go/internal/agent/probes/spec"

type (
	ParamKind       = ispec.ParamKind
	ParamSpec       = ispec.ParamSpec
	Condition       = ispec.Condition
	Probe           = ispec.Probe
	CatalogProbeV2  = ispec.CatalogProbeV2
	CatalogOutputV2 = ispec.CatalogOutputV2
	SecretRef       = ispec.SecretRef
)

const SchemaVersion = ispec.SchemaVersion

const (
	KindString     = ispec.KindString
	KindInt        = ispec.KindInt
	KindFloat      = ispec.KindFloat
	KindBool       = ispec.KindBool
	KindDuration   = ispec.KindDuration
	KindStringList = ispec.KindStringList
	KindBlock      = ispec.KindBlock
	KindMap        = ispec.KindMap
	KindBlockList  = ispec.KindBlockList
)

// Register declares a probe type's parameters. Call it from the probe's
// init(), next to RegisterProbe.
func Register(p Probe) { ispec.Register(p) }

// For returns the declaration of a probe type, if it has one.
func For(probeType string) (Probe, bool) { return ispec.For(probeType) }

// Registered returns every declared schema, sorted by type.
func Registered() []Probe { return ispec.Registered() }

// GroupLabels returns a fresh copy of the catalogue's group labels.
func GroupLabels() map[string]string { return ispec.GroupLabels() }

// CatalogParams returns a sorted deep copy with destination parameters marked.
func CatalogParams(params []ParamSpec) []ParamSpec { return ispec.CatalogParams(params) }

// ProbeEntryV2 describes a probe type for catalogue v2.
func ProbeEntryV2(p Probe, licensed bool) CatalogProbeV2 {
	return ispec.ProbeEntryV2(p, licensed)
}

// CheckSecretValues returns a problem with the sealed secret values, or "".
func CheckSecretValues(params []ParamSpec, values map[string]any) string {
	return ispec.CheckSecretValues(params, values)
}

// SecretRefs returns references to the sealed secret values in params.
func SecretRefs(params []ParamSpec, values map[string]any) []SecretRef {
	return ispec.SecretRefs(params, values)
}

// ValidSecretValue reports whether s is a valid sealed secret value.
func ValidSecretValue(s string) bool {
	return ispec.ValidSecretValue(s)
}

// HoldsSecretValues reports whether p holds independently sealed entries.
func HoldsSecretValues(p ParamSpec) bool {
	return ispec.HoldsSecretValues(p)
}

// ParamNamed returns the parameter named key.
func ParamNamed(params []ParamSpec, key string) (ParamSpec, bool) {
	return ispec.ParamNamed(params, key)
}

// IsTargetParam reports whether a parameter key says where a probe connects.
func IsTargetParam(key string) bool { return ispec.IsTargetParam(key) }

// IsFilePathParam reports whether a parameter key names a file or a socket on the host.
func IsFilePathParam(key string) bool { return ispec.IsFilePathParam(key) }

// Ambient returns a pointer to v, for Probe.AmbientCredentials.
func Ambient(v bool) *bool { return ispec.Ambient(v) }

// NetworkPath returns the dotted path of the first managed value that names a network path.
// Values identical at the same place in known are skipped. FreeText and secret parameters
// that do not name a file are not checked. It returns "" when no value qualifies.
func NetworkPath(params []ParamSpec, managed map[string]any, known ...map[string]any) string {
	return ispec.NetworkPath(params, managed, known...)
}

// SealedNetworkPath reports whether an opened sealed value is a network path set on a parameter that names a file.
func SealedNetworkPath(params []ParamSpec, path, value string) bool {
	return ispec.SealedNetworkPath(params, path, value)
}
