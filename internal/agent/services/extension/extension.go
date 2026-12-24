// Package extension lets a build add an agent-lifetime service the core
// does not know about. An extension registers itself, typically from an
// init function; the agent builds it once at start with a Host that gives
// it the agent's identity, its configuration block, its health and its
// redacted configuration, and the supervisor starts and stops it like the
// built-in services. With nothing registered, the agent runs as before.
package extension

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/logger"
)

// Service is what an extension runs for the agent's lifetime. Start must
// not block and must not fail on a configuration problem: an error from
// Start stops the whole agent, which is reserved for a fault the agent
// cannot run with.
type Service interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

// Extension describes one registered extension.
type Extension struct {
	// Name identifies the extension in logs, in the status channel and
	// as the default doctor check ID. Unique.
	Name string
	// ConfigBlock is the top-level key of agent.yaml this extension
	// reads; empty when it reads none. Unique among extensions. The
	// block is loaded, substituted, shown by `config show` and watched
	// like the built-in blocks.
	ConfigBlock string
	// New builds the service. It is called once per agent start.
	New func(Host) (Service, error)
	// StopBudget is the time Shutdown may take; zero means the
	// supervisor's default.
	StopBudget time.Duration
	// Check adds lines to `config check` for the block. present is false
	// when the configuration has no such block.
	Check func(block map[string]any, present bool) []CheckLine
	// Doctor adds one line to `doctor`. Nil adds none.
	Doctor func(DoctorInput) DoctorLine
	// Overlay adjusts the configuration each time the running agent
	// loads it, after the files are read and before the result is
	// validated and published. The files are never rewritten. Nil
	// changes nothing. A panicking overlay is recovered and its changes
	// are discarded.
	Overlay func(OverlayTarget)
	// OverlayLoaded is called after each load that ran the overlays, with
	// whether the result was put in force; on false the configuration in
	// force is unchanged. Nil is allowed.
	OverlayLoaded func(accepted bool)
	// RunsWithoutOutput reports from the configuration block whether the
	// extension keeps the agent reachable when the configuration has no
	// output, so the agent starts anyway; it runs before the service is
	// built. Nil means no.
	RunsWithoutOutput func(block map[string]any, present bool) bool
}

// Host is the agent as an extension sees it.
type Host interface {
	// Logger is the agent's logger.
	Logger() *logger.Logger
	// ConfigBlock returns a copy of the named top-level block of the
	// configuration, references substituted. A block written as something
	// other than a mapping gives a nil map and true. Only a block an
	// extension declared as its ConfigBlock is kept by the loader.
	ConfigBlock(name string) (map[string]any, bool)
	// OnConfigChange registers fn, called after each configuration reload that
	// changed something and after each change of the licence in force, including
	// one caused by time alone. Calls may overlap.
	OnConfigChange(fn func())
	// Identity returns what the agent is.
	Identity() Identity
	// HostAttributes returns the host resource attributes the OTLP
	// output attaches to its resource.
	HostAttributes() (map[string]string, error)
	// Authorized reports whether the licence allows the named feature.
	Authorized(feature string) bool
	// Health returns the agent's current health.
	Health() Health
	// EffectiveConfig returns the redacted configuration file by file,
	// as `config show --redact` masks it.
	EffectiveConfig() ([]ConfigFile, error)
	// PublishStatus replaces what the status channel reports for this
	// extension; doctor receives it as DoctorInput.Status.
	PublishStatus(status map[string]any)
	// ReloadConfig reads the configuration again, overlays included, and
	// applies it as a change on disk would. On error the configuration
	// in force is kept. It must not be called from an Overlay: a reload
	// already running makes it return an error instead of blocking.
	ReloadConfig() error
	// StateDir is the directory where the agent keeps its own state,
	// writable by the account the service runs under. The host creates
	// it, owner-only on Unix, before returning it; it returns "" when
	// the directory cannot be created.
	StateDir() string
	// SetLogLevel sets the level of every module logger: debug, info,
	// warn or error. An empty level puts back the levels the agent
	// started with.
	SetLogLevel(level string) error
	// SetAutoUpdatePaused suspends (true) or resumes (false) the agent's own
	// periodic update check. It does not survive a restart: the caller
	// re-applies it from its persisted state.
	SetAutoUpdatePaused(paused bool)
	// SetUpdateDirective puts in force the update setting a server pushes:
	// it replaces auto_update.enabled and auto_update.version of the local
	// file, while the registry URL and include_beta stay local. nil removes
	// it and the local file rules again, with no restart. A directive that
	// changes the setting triggers a check at once. It does not survive a
	// restart: the caller re-applies it from its persisted state.
	SetUpdateDirective(d *UpdateDirective)
	// UpdateStatus returns what the updater reports now, and how this agent
	// was installed. The install kind is known before the updater starts.
	UpdateStatus() UpdateStatus
	// OnUpdateStatusChange registers fn, called on its own goroutine after
	// each change of the update status; it reads the status again itself.
	OnUpdateStatusChange(fn func())
	// ProbeCatalog lists every registered probe type with its parameter specs.
	ProbeCatalog() []CatalogProbe
	// FullCatalog lists every registered probe and output type with its
	// whole parameter description (RegisteredCatalog).
	FullCatalog() FullCatalog
	// FleetSecrets is the agent's secret store restricted to the names a
	// fleet server may manage: every name is stored under "fleet.". It
	// returns an error when no secret backend is available on this host.
	FleetSecrets() (FleetSecretStore, error)
	// ApplyLicense validates a licence pushed by a server against this agent
	// (signature, tier, binding, expiry beyond grace, held revocation list),
	// writes it as license.jwt and reloads. A refused licence changes nothing.
	ApplyLicense(token string) error
	// ApplyRevocations validates a signed revocation list, refuses one not
	// newer than the list held, writes it and reloads.
	ApplyRevocations(token string) error
	// Restart asks for the agent to be started again: it stops as a
	// service stop would and exits, and systemd or the Windows service
	// recovery starts it. It returns an error, and nothing happens, when
	// no service manager would start it again.
	Restart(reason string) error
	// DoctorReport returns the JSON of `doctor --json`
	// (senhub.cli.doctor/v1), computed in the agent's process.
	DoctorReport() ([]byte, error)
	// StatusReport returns the JSON of `status --json`
	// (senhub.cli.status/v1), computed in the agent's process.
	StatusReport() ([]byte, error)
	// LogTail returns the last lines of the agent's log file at minLevel
	// (debug, info, warn or error) or above, in file order, as written:
	// already masked. ErrUnavailable means the agent writes no log file.
	LogTail(lines int, minLevel string) ([]string, error)
	// DetachedFiles lists the <file>.detached files of probes.d and
	// strategies.d, in name order. Nil for a monolithic configuration.
	DetachedFiles() []DetachedFile
	// RenameElementFile sets a probes.d or strategies.d file aside as
	// <file>.detached (detach true), or puts it back (detach false). file
	// is relative to the configuration directory, without the .detached
	// suffix, directly under probes.d or strategies.d. It never
	// overwrites: it fails when the destination exists or the source
	// does not.
	RenameElementFile(file string, detach bool) error
	// ElementDirWritable returns nil when the agent can create and rename
	// files in dir ("probes.d" or "strategies.d") of the configuration
	// directory.
	ElementDirWritable(dir string) error
}

// DebugWindowHost is implemented by a Host that can raise the log level for a
// while above the level in force and put it back. It is separate from Host so
// existing Host implementations keep compiling.
type DebugWindowHost interface {
	// OpenDebugWindow logs every module at debug, or only the modules of the
	// named probe types, until CloseDebugWindow, replacing a window already
	// open. A probe type must match ^[a-z0-9_]{1,64}$.
	OpenDebugWindow(probeTypes []string) error

	// CloseDebugWindow puts back the levels in force before the window.
	CloseDebugWindow()

	// DebugWindowExcludedModules returns the module prefixes a window never
	// raises, because their debug lines can carry what log masking cannot
	// recognise.
	DebugWindowExcludedModules() []string
}

// ConfigRestorer is the optional Host side for an extension putting back
// the changes in force before. Like Host.ReloadConfig, it reloads the
// configuration, but also accepts one without an output when an extension
// keeps the agent reachable.
type ConfigRestorer interface {
	RestoreConfig() error
}

// DetachedOutputHost is implemented by a Host that can compare a managed
// output with the strategies.d file it replaces. It is separate from Host
// so existing Host implementations keep compiling.
//
// DetachedOutputRefusal returns the dotted name of the first protected
// setting refused, "file" when the output would start without a readable
// set-aside file vouching for it, or "" when accepted. A protected setting
// that differs is still refused when o.Enabled is false. The caller skips
// an identical definition.
//
// file is relative to the configuration directory. It names the file before
// it is set aside, such as "strategies.d/00-http.yaml", or after, such as
// "strategies.d/00-http.yaml.detached". It is empty when there is no file.
type DetachedOutputHost interface {
	DetachedOutputRefusal(o ManagedOutput, file string, previous *ManagedOutput) string

	// DetachedOutputSecretParams names each secret header by its path
	// (headers.Authorization), other secrets by their top-level parameter, never
	// their values. An unreadable or missing file is an error; file is as in
	// DetachedOutputRefusal.
	DetachedOutputSecretParams(file, outputType string) ([]string, error)
	// AdoptedOutputRefusal returns the refusal code of an adoption compared with
	// the local files, "" when accepted. A code with a colon already names what it
	// is about.
	AdoptedOutputRefusal(o ManagedOutput) string
}

// DetachedProbeHost is implemented by a Host that can name the secrets of a
// probes.d file the agent set aside. It is separate from Host so existing
// Host implementations keep compiling.
type DetachedProbeHost interface {
	// DetachedProbeSecretParams names the parameters of the probe that carry
	// or may carry a secret, as OverlayProbe.SecretParams does, never their
	// values. file is relative to the configuration directory, such as
	// "probes.d/20-redis.yaml.detached". A missing or unreadable file, or one
	// that does not hold exactly that probe, is an error.
	DetachedProbeSecretParams(file, name, probeType string) ([]string, error)
}

// ErrUnavailable says the host has no such source, such as a log file.
var ErrUnavailable = errors.New("not available on this host")

// UpdateDirective is an update setting pushed by a server.
type UpdateDirective struct {
	// Auto turns the automatic update on or off.
	Auto bool
	// TargetVersion is an exact X.Y.Z or X.Y.Z-beta.N; empty means the
	// latest published stable version.
	TargetVersion string
	// AllowDowngrade permits a target lower than the running version.
	AllowDowngrade bool
	// Retry permits a target that failed to start on this agent, once per
	// Revision.
	Retry bool
	// Revision is the overlay revision the directive comes from; a
	// directive applied again at the same revision does not retry again.
	Revision uint64
}

// UpdateStatus is the state of the updater and the way the agent was
// installed.
type UpdateStatus struct {
	// State is idle, checking, downloading, installing, failed or
	// rolled_back.
	State string
	// Target is the version aimed at, empty when none.
	Target string
	// Reason is the refusal code or failure reason; empty unless State is
	// failed or rolled_back.
	Reason string
	// InstallKind is msi, zip, deb, rpm, tarball or unknown.
	InstallKind string
	// SelfReplace reports whether this install can put a new version in
	// place by itself, or through the privileged path registered for it.
	SelfReplace bool
	// LocalEnabled is auto_update.enabled of the local file, whatever a
	// server directive or a pause makes of it.
	LocalEnabled bool
}

// FleetSecretStore gives an extension access to the secrets a fleet server
// may manage. Every name is stored under the prefix "fleet."; names in
// method arguments and return values do not include that prefix.
type FleetSecretStore interface {
	// Get returns the secret value for the given name.
	// Get returns an error wrapping ErrFleetSecretNotFound for an unknown name.
	Get(name string) (string, error)
	// Set stores the secret value under the given name.
	Set(name, value string) error
	// Delete removes the secret with the given name.
	Delete(name string) error
	// List returns all names currently stored, without the "fleet." prefix,
	// sorted lexicographically.
	List() ([]string, error)
}

// ErrFleetSecretNotFound is returned by FleetSecretStore.Get when the
// requested secret name does not exist.
var ErrFleetSecretNotFound = errors.New("fleet secret not found")

// FleetSecretPrefix is the prefix under which all fleet-managed secrets
// are stored in the agent's secret backend.
const FleetSecretPrefix = "fleet."

// fleetSecretNameRE matches a valid fleet secret name: 1 to 64 characters
// from the set [a-z0-9._-], must start with a lowercase letter, digit or
// underscore. An initial underscore is reserved for the agent itself.
var fleetSecretNameRE = regexp.MustCompile(`^[a-z0-9_][a-z0-9._-]{0,63}$`)

// ValidFleetSecretName reports whether name is a valid fleet secret name.
func ValidFleetSecretName(name string) bool {
	return fleetSecretNameRE.MatchString(name)
}

// Identity is what the agent is.
type Identity struct {
	// InstanceID is service.instance.id.
	InstanceID string
	Version    string
	// Edition is "enterprise" when the build carries a probe of the paid
	// catalogue, "oss" otherwise.
	Edition string
	// LicenseTier is the tier of the licence in force: "free" without a
	// valid one.
	LicenseTier string
	// LicenseID is the jti of the licence in force; empty without one.
	LicenseID string
	// LicenseExpiresAt is when the licence in force expires; zero
	// without one.
	LicenseExpiresAt time.Time
	// LicenseState is the licence state in force: valid, grace, expired,
	// revoked, invalid or none.
	LicenseState string
	// LicenseRevocationsVersion is the version of the held signed
	// revocation list, 0 when none is held.
	LicenseRevocationsVersion uint64
	// ReleaseChannel is "beta" when the local `auto_update.include_beta`
	// is true, else "stable".
	ReleaseChannel string
	// ReleaseRing is the `<name>` of a `/ring/<name>` path segment of the
	// configured auto-update registry URL, else "all".
	ReleaseRing string
}

// ErrNoOutput is returned by Host.ReloadConfig, wrapped, when the reload
// would leave the agent without an output.
var ErrNoOutput = errors.New("at least one storage strategy is required")

// Health is the agent's current health, from the state status and doctor
// read.
type Health struct {
	// Healthy is false when an enabled probe or an output has failed, and
	// also when there is no output.
	Healthy bool
	// NoOutput reports that the configuration in force has no output: no probe runs.
	NoOutput  bool
	StartTime time.Time
	Probes    []ProbeHealth
	Outputs   []OutputHealth
}

// ProbeHealth is one configured probe.
type ProbeHealth struct {
	Name    string
	Enabled bool
	Running bool
	// Health is "ok", "failed", "unknown", or "" when the probe is not
	// running and has not failed to start.
	Health    string
	LastError string
	// TargetDown is true when the last check the probe published found
	// its target failing, with TargetError holding the failure class;
	// the probe itself still runs.
	TargetDown  bool
	TargetError string
	// StartedAt is when the probe joined the running set; zero when it
	// is not running.
	StartedAt time.Time
	// LastCycle is when the probe last handed datapoints to the outputs;
	// zero until it has.
	LastCycle time.Time
	// EventDriven is true for a probe whose data arrives through a
	// listener or a callback: a quiet LastCycle is no failure.
	EventDriven bool
}

// OutputHealth is one configured output.
type OutputHealth struct {
	Name string
	// FailureReason and FailureDetail are set when the output is not
	// running.
	FailureReason string
	FailureDetail string
	// Failing is true while the output's exports fail; LastError is the
	// latest export error.
	Failing   bool
	LastError string
	// LastSent is when the output last delivered a batch; zero until it has.
	LastSent time.Time
	// Type is the output's type; Name is the managed element's name when
	// it differs. Singleton is the type's specification flag.
	Type      string
	Singleton bool
	// Disabled is true for an output an overlay keeps out of the running
	// configuration: it is not instantiated and sends nothing.
	Disabled bool
	// Queue is what the output keeps in its on-disk queue; nil for an
	// output that keeps none.
	Queue *OutputQueue
}

// OutputQueue is the content of an output's on-disk queue.
type OutputQueue struct {
	Items int
	// Oldest is when the oldest item was queued; zero when Items is 0.
	Oldest time.Time
}

// ConfigFile is one loaded configuration file, redacted.
type ConfigFile struct {
	// Name is relative to the configuration directory and
	// slash-separated; "environment" holds the probes the environment
	// declares.
	Name string
	Body []byte
}

// Check line levels for `config check`.
const (
	CheckOK    = "ok"
	CheckOff   = "off"
	CheckWarn  = "warn"
	CheckError = "error"
)

// CheckLine is one `config check` line.
type CheckLine struct {
	Level string
	Text  string
}

// Doctor line levels.
const (
	DoctorOK   = "ok"
	DoctorWarn = "warn"
	DoctorFail = "fail"
	DoctorSkip = "skip"
)

// DoctorInput is what doctor knows when it asks an extension for its line.
type DoctorInput struct {
	// ConfigErr is set when doctor could not load the configuration.
	ConfigErr error
	// Block is the extension's configuration block; Present is false
	// when there is none.
	Block   map[string]any
	Present bool
	// AgentAnswered is true when the running agent answered the status
	// request; Status is what the extension published there, nil when it
	// published nothing.
	AgentAnswered bool
	Status        map[string]any
}

// DoctorLine is one doctor line. ID defaults to "config.<Name>".
type DoctorLine struct {
	ID      string
	Level   string
	Message string
	Fix     string
}

var (
	mu         sync.RWMutex
	registered []Extension
	statuses   = map[string]map[string]any{}
)

// Register adds an extension. An extension with an empty name, a nil New,
// or a name or block already taken is not kept; Problems says why.
func Register(e Extension) {
	mu.Lock()
	defer mu.Unlock()
	registered = append(registered, e)
}

// Registered returns the valid extensions, in registration order.
func Registered() []Extension {
	valid, _ := split()
	return valid
}

// Problems describes each registration Registered left out.
func Problems() []string {
	_, problems := split()
	return problems
}

func split() ([]Extension, []string) {
	mu.RLock()
	defer mu.RUnlock()
	var valid []Extension
	var problems []string
	names := map[string]bool{}
	blocks := map[string]bool{}
	for _, e := range registered {
		switch {
		case e.Name == "":
			problems = append(problems, "an extension has no name")
		case e.New == nil:
			problems = append(problems, "extension "+e.Name+" has no constructor")
		case names[e.Name]:
			problems = append(problems, "extension "+e.Name+" is registered twice")
		case e.ConfigBlock != "" && blocks[e.ConfigBlock]:
			problems = append(problems, "extension "+e.Name+" claims block "+e.ConfigBlock+", already claimed")
		default:
			names[e.Name] = true
			if e.ConfigBlock != "" {
				blocks[e.ConfigBlock] = true
			}
			valid = append(valid, e)
		}
	}
	return valid, problems
}

// ConfigBlocks returns the configuration blocks the valid extensions
// claim.
func ConfigBlocks() map[string]bool {
	out := map[string]bool{}
	for _, e := range Registered() {
		if e.ConfigBlock != "" {
			out[e.ConfigBlock] = true
		}
	}
	return out
}

// SetStatus records what the status channel reports for an extension;
// nil removes it.
func SetStatus(name string, status map[string]any) {
	mu.Lock()
	defer mu.Unlock()
	if status == nil {
		delete(statuses, name)
		return
	}
	cp := make(map[string]any, len(status))
	for k, v := range status {
		cp[k] = v
	}
	statuses[name] = cp
}

// Statuses returns a copy of every published status, nil when none.
func Statuses() map[string]map[string]any {
	mu.RLock()
	defer mu.RUnlock()
	if len(statuses) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(statuses))
	for name, st := range statuses {
		cp := make(map[string]any, len(st))
		for k, v := range st {
			cp[k] = v
		}
		out[name] = cp
	}
	return out
}

// ResetForTest clears every registration and status. Tests only.
func ResetForTest() {
	mu.Lock()
	defer mu.Unlock()
	registered = nil
	statuses = map[string]map[string]any{}
}

// LicenseRefusal is the error ApplyLicense and ApplyRevocations return
// when the token itself is refused; Reason is the short word a server
// receives (signature, schema, tier, binding, expired, revoked,
// wrong_type, stale). Any other error is a local failure (write, reload).
type LicenseRefusal struct {
	Reason string
	Err    error
}

func (e *LicenseRefusal) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return "license refused: " + e.Reason
}

func (e *LicenseRefusal) Unwrap() error { return e.Err }
