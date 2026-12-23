package extension

import "senhub-agent.go/internal/agent/probes/spec"

// OverlayTarget is the loaded configuration as an overlay may change it.
// It exposes only what an overlay is allowed to touch: whether a probe
// runs, its interval, whole managed probes and the entity detection
// switches. A local element's credentials stay out of reach: an adoption may not send them to a new target.
type OverlayTarget interface {
	// Probes lists the probes of the local configuration, in file order.
	Probes() []OverlayProbe
	// Outputs lists the outputs of the local configuration, in file order.
	Outputs() []OverlayOutput
	// SetProbeEnabled turns the named probe on or off. It returns false
	// when no probe has that name, or when it would enable a probe the
	// local file disables: the local file wins.
	SetProbeEnabled(name string, enabled bool) bool
	// SetProbeInterval replaces params.interval of the named probe, in
	// seconds. It returns false when no probe has that name or when
	// seconds is outside 10..3600.
	SetProbeInterval(name string, seconds int) bool
	// AddProbe appends a managed probe. It returns false, changing nothing,
	// when the name is empty or already used by any probe, the type is empty,
	// or Interval is non-zero and outside 10..3600, or Params carries
	// "interval" (the interval goes in Interval only).
	AddProbe(p ManagedProbe) bool
	// AdoptProbe replaces, in memory, the local probe that has p.Name with
	// the managed definition p: same name and same type. A parameter p
	// does not carry keeps its local value, secrets included; Interval,
	// when non-zero, replaces the local interval. The files are never
	// touched, and dropping the overlay brings the local probe back. It
	// returns false, changing nothing, when no local probe has that name,
	// the types differ, the local file disables the probe, the probe is
	// declared by SENHUB_PROBE_* environment variables, Interval is
	// non-zero and outside 10..3600, or Params carries "interval".
	AdoptProbe(p ManagedProbe) bool
	// AddOutput appends a managed output that no local file defines. The
	// configuration runs at most one output per type, keyed by type: it
	// returns false, changing nothing, when the name or the type is empty,
	// or when an output of that type is already configured. An output with
	// Enabled false is recorded as disabled and is not instantiated: no
	// connection, no queue replay.
	AddOutput(o ManagedOutput) bool
	// AdoptOutput replaces, in memory, the local output named o.Name with
	// the managed definition o: same name and same type. A parameter o does
	// not carry keeps its local value, secrets included; a list or an object
	// is replaced whole. With Enabled false the output is taken out of the
	// running configuration and recorded as disabled; its files and its
	// on-disk queue are left alone. It returns false, changing nothing, when
	// no local output has that name, the types differ, or o changes a
	// parameter that says where the output connects (IsTargetParam) while a
	// local secret-bearing parameter is left behind.
	AdoptOutput(o ManagedOutput) bool
	// Entities returns the entity detection switches.
	Entities() EntitySwitches
	// SetEntities replaces the entity detection switches.
	SetEntities(EntitySwitches)
}

// OverlayRefusals is implemented by an OverlayTarget that can say why it
// refused an element. ElementRefusal's kind is "probe" or "output"; the reason
// is "param_invalid:<path>", never the value, and "" when the element was not
// refused for a value.
type OverlayRefusals interface {
	ElementRefusal(kind, name string) string
}

// ManagedProbe is a whole probe defined by the overlay, not by a local file.
type ManagedProbe struct {
	Name     string
	Type     string
	Enabled  bool
	Interval int            // seconds, 0 = probe default; else 10..3600
	Params   map[string]any // JSON-decoded; the only reference allowed is an exact "${secret:fleet.<name>}" string, resolved by the agent
}

// ManagedOutput is a whole output defined by the overlay. Name is the
// element's name; Type selects the strategy.
type ManagedOutput struct {
	Name    string
	Type    string
	Enabled bool
	// Detached reports that the output runs in place of a strategies.d file
	// the agent set aside. AddOutput does not compare its listening and
	// file-only parameters again: the extension did it with DetachedOutputHost
	// before it accepted the definition, so an accepted output does not stop
	// at a later load.
	Detached bool
	Params   map[string]any // JSON-decoded; the only reference allowed is an exact "${secret:fleet.<name>}" string, resolved by the agent
}

// OverlayProbe is one probe of the local configuration.
type OverlayProbe struct {
	Name string
	Type string
	// DisabledLocally is true when the local file says `enabled: false`.
	DisabledLocally bool
	// Interval is params.interval in seconds; zero when unset.
	Interval int
	// EnvDefined is true when SENHUB_PROBE_* environment variables declare
	// the probe or set one of its parameters.
	EnvDefined bool
	// Params are the probe's parameters as the file writes them, masked
	// for a remote reader: a ${...} reference stays a reference (it is
	// never resolved here), a literal under a secret-like name is "***",
	// and any other string goes through the log redaction (URL user
	// part, query values, tokens). Nil when the file cannot be read.
	Params map[string]any
	// SecretParams are the names of the local parameters that carry or may
	// carry a secret: a secret-like name with a value, a reference, or a
	// value the log redaction changes.
	SecretParams []string
	// TargetParams are the sorted names of the reported parameters that say
	// where the probe connects (IsTargetParam).
	TargetParams []string
	// File is the file that defines the probe, relative to the
	// configuration directory with forward slashes ("probes.d/20-redis.yaml").
	// Empty when the probe comes from the main file (a monolithic
	// configuration, or a probe written inline in agent.yaml).
	File string
	// FileProbes is how many probes File defines; 0 when File is empty.
	FileProbes int
}

// OverlayOutput is one output of the local configuration.
type OverlayOutput struct {
	// Name is the output's key in its file. Local outputs are keyed by type, so Name and Type are equal for them.
	Name string
	Type string
	// File is the strategies.d file that defines the output, relative to
	// the configuration directory ("strategies.d/20-otlp.yaml"); empty
	// when the output is written in the main file.
	File string
	// Params are the output's parameters as the file writes them, masked as
	// OverlayProbe.Params are. Nil when the file cannot be read.
	Params map[string]any
	// SecretParams are the names of the local parameters that carry or may
	// carry a secret, as for OverlayProbe.
	SecretParams []string
	// TargetParams are the sorted names of the reported parameters that say
	// where the output connects (IsTargetParam).
	TargetParams []string
	// FileOutputs is how many outputs File defines; 0 when File is empty.
	// The loader refuses more than one, but a server must not set aside a
	// file whose other outputs it would take down with it.
	FileOutputs int
}

// DetachedFile is a configuration file the agent set aside as
// <file>.detached: it is no longer loaded, and can be put back.
type DetachedFile struct {
	// Kind is "probe" for probes.d, "output" for strategies.d.
	Kind string
	// Name and Type are empty when the file cannot be read as the
	// definition of its kind (Unreadable).
	Name string
	Type string
	// File is the .detached file, relative to the configuration
	// directory ("probes.d/20-redis.yaml.detached").
	File       string
	Unreadable bool
}

// EntitySwitches are the entity detection switches an overlay may set.
type EntitySwitches struct {
	Enabled     bool
	DependsOn   bool
	Neighbors   bool
	Aggregation bool
}

// IsTargetParam reports whether a probe parameter says where the probe
// connects. An overlay that adopts a local probe may not change such a
// parameter while the probe keeps a local secret: the secret would go
// to the new target.
func IsTargetParam(key string) bool { return spec.IsTargetParam(key) }
