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

// IsTargetParam reports whether a parameter key says where a probe connects.
func IsTargetParam(key string) bool { return ispec.IsTargetParam(key) }

// IsFilePathParam reports whether a parameter key names a file or a socket on the host.
func IsFilePathParam(key string) bool { return ispec.IsFilePathParam(key) }

// Ambient returns a pointer to v, for Probe.AmbientCredentials.
func Ambient(v bool) *bool { return ispec.Ambient(v) }
