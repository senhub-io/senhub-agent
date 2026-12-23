// Package extension is the public face of the agent extension point
// (senhub-agent.go/internal/agent/services/extension), for a build that
// adds an agent-lifetime service from outside the core module.
//
// An extension registers itself from an init function:
//
//	func init() {
//		extension.Register(extension.Extension{
//			Name:        "example",
//			ConfigBlock: "example",
//			New:         newService,
//		})
//	}
//
// The agent calls New once at start with a Host, then the supervisor
// starts the returned Service after the built-in services and stops it
// before them. Self-metrics go through exporthook.RegisterSelfRecordProvider;
// a licence check through Host.Authorized.
package extension

import (
	"senhub-agent.go/internal/agent/services/configuration"
	iextension "senhub-agent.go/internal/agent/services/extension"
)

type (
	Extension    = iextension.Extension
	Service      = iextension.Service
	Host         = iextension.Host
	Identity     = iextension.Identity
	Health       = iextension.Health
	ProbeHealth  = iextension.ProbeHealth
	OutputHealth = iextension.OutputHealth
	OutputQueue  = iextension.OutputQueue
	ConfigFile   = iextension.ConfigFile
	CheckLine    = iextension.CheckLine
	DoctorInput  = iextension.DoctorInput
	DoctorLine   = iextension.DoctorLine
	// OverlayTarget, OverlayProbe and EntitySwitches are what an
	// Extension.Overlay may read and change.
	OverlayTarget  = iextension.OverlayTarget
	OverlayProbe   = iextension.OverlayProbe
	EntitySwitches = iextension.EntitySwitches
	// OverlayRefusals is implemented by an OverlayTarget that can say why
	// it refused an element.
	OverlayRefusals = iextension.OverlayRefusals
	// OverlayOutput is one local output; DetachedFile one file set aside
	// as <file>.detached.
	OverlayOutput = iextension.OverlayOutput
	DetachedFile  = iextension.DetachedFile
	// ManagedProbe and ManagedOutput are whole elements an overlay adds
	// or adopts; CatalogProbe and CatalogParam describe the probe types
	// the agent can run.
	ManagedProbe  = iextension.ManagedProbe
	ManagedOutput = iextension.ManagedOutput
	CatalogProbe  = iextension.CatalogProbe
	CatalogParam  = iextension.CatalogParam
	// FullCatalog and CatalogOutput carry the whole parameter description
	// of every probe and output type (Host.FullCatalog).
	FullCatalog   = iextension.FullCatalog
	CatalogOutput = iextension.CatalogOutput
	// UpdateDirective is the update setting a server pushes through
	// Host.SetUpdateDirective; UpdateStatus is what Host.UpdateStatus
	// reports.
	UpdateDirective = iextension.UpdateDirective
	UpdateStatus    = iextension.UpdateStatus
	// LicenseRefusal is what Host.ApplyLicense and Host.ApplyRevocations
	// return when the token itself is refused.
	LicenseRefusal = iextension.LicenseRefusal
	// Probe test aliases expose one on-demand collection to extensions.
	ProbeTest       = iextension.ProbeTest
	ProbeTestPoint  = iextension.ProbeTestPoint
	ProbeTestResult = iextension.ProbeTestResult
	ProbeTester     = iextension.ProbeTester

	// DebugWindowHost is the optional Host side of a temporary debug log level.
	DebugWindowHost = iextension.DebugWindowHost
	// DetachedOutputHost is the optional Host side for comparing a managed output with the file it replaces.
	DetachedOutputHost = iextension.DetachedOutputHost
	// DetachedProbeHost is the optional Host side for naming the secrets of a probes.d file the agent set aside.
	DetachedProbeHost = iextension.DetachedProbeHost
	// ConfigRestorer is the optional Host side for restoring a previous configuration.
	ConfigRestorer = iextension.ConfigRestorer
)

// ProbeTestMaxSample bounds the point sample returned by a probe test.
const ProbeTestMaxSample = iextension.ProbeTestMaxSample

// Check line levels for `config check`.
const (
	CheckOK    = iextension.CheckOK
	CheckOff   = iextension.CheckOff
	CheckWarn  = iextension.CheckWarn
	CheckError = iextension.CheckError
)

// Doctor line levels.
const (
	DoctorOK   = iextension.DoctorOK
	DoctorWarn = iextension.DoctorWarn
	DoctorFail = iextension.DoctorFail
	DoctorSkip = iextension.DoctorSkip
)

// RegisteredCatalog reads the probe and output registries of this binary.
func RegisteredCatalog() FullCatalog { return iextension.RegisteredCatalog() }

// Register adds an extension. An invalid or duplicate one is left out and
// named in a warning when the agent starts.
// ErrUnavailable says the host has no such source, such as a log file.
var ErrUnavailable = iextension.ErrUnavailable
var ErrNoOutput = iextension.ErrNoOutput

func Register(e Extension) { iextension.Register(e) }

// RedactSecrets masks the credentials a free-form text can carry (the
// password of a URI, DSN password pairs) before it leaves the process.
func RedactSecrets(s string) string { return configuration.RedactSecretsInString(s) }

type (
	// FleetSecretStore is an alias for the host's fleet secret store.
	FleetSecretStore = iextension.FleetSecretStore
)

var ErrFleetSecretNotFound = iextension.ErrFleetSecretNotFound

const FleetSecretPrefix = iextension.FleetSecretPrefix

func ValidFleetSecretName(name string) bool {
	return iextension.ValidFleetSecretName(name)
}
