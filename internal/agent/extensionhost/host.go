// Package extensionhost builds the registered extensions for an agent and
// gives each the Host it reads the agent through.
package extensionhost

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"senhub-agent.go/internal/agent/diagsource"
	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/selfrestart"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/auto_update"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/exporthook"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/instanceid"
	"senhub-agent.go/internal/agent/services/license"
	"senhub-agent.go/internal/agent/services/logger"
)

// ConfigSource is the part of the local configuration a Host reads.
type ConfigSource interface {
	ExtensionBlock(name string) (map[string]interface{}, bool)
	OnConfigChanged(callback func(string))
	GetAuthenticationKey() string
	GetConfigPath() string
	GetConfiguration() configuration.ConfigurationData
	Reload() error
	Restore() error
}

// Deps is what the agent hands the extensions.
type Deps struct {
	Logger    *logger.Logger
	Config    ConfigSource
	Version   string
	StartTime time.Time
	// IsProbeRegistered tells the edition: a build that carries a paid
	// probe is the enterprise edition.
	IsProbeRegistered func(probeType string) bool
}

// Services builds every valid registered extension. An extension whose
// constructor fails is left out with an error line: it must not keep the
// agent from running.
func Services(d Deps) []lifecycle.Service {
	log := logger.NewModuleLogger(d.Logger, "extension")
	for _, p := range extension.Problems() {
		log.Warn().Str("problem", p).Msg("Extension registration ignored")
	}

	var out []lifecycle.Service
	for _, e := range extension.Registered() {
		h := &host{deps: d, name: e.Name, log: log}
		svc, err := e.New(h)
		if err != nil {
			log.Error().Err(err).Str("extension", e.Name).Msg("Extension not started: its constructor failed")
			continue
		}
		if svc == nil {
			log.Error().Str("extension", e.Name).Msg("Extension not started: its constructor returned no service")
			continue
		}
		out = append(out, &service{name: e.Name, svc: svc, budget: e.StopBudget})
	}
	return out
}

type service struct {
	name   string
	svc    extension.Service
	budget time.Duration
}

func (s *service) GetName() string { return "Extension " + s.name }

func (s *service) Start(ctx context.Context) error { return s.svc.Start(ctx) }

func (s *service) Shutdown(ctx context.Context) error {
	defer extension.SetStatus(s.name, nil)
	return s.svc.Shutdown(ctx)
}

func (s *service) StopBudget() time.Duration {
	if s.budget > 0 {
		return s.budget
	}
	return lifecycle.DefaultStopBudget
}

type host struct {
	deps Deps
	name string
	log  *logger.ModuleLogger
}

func (h *host) Logger() *logger.Logger { return h.deps.Logger }

func (h *host) ConfigBlock(name string) (map[string]any, bool) {
	if h.deps.Config == nil {
		return nil, false
	}
	return h.deps.Config.ExtensionBlock(name)
}

func (h *host) OnConfigChange(fn func()) {
	if h.deps.Config != nil && fn != nil {
		h.deps.Config.OnConfigChanged(func(string) { fn() })
	}
	// Configuration observers run in no fixed order, so a reload's call can come
	// before the new licence is in force; the licence call always comes after.
	license.OnChange(fn)
}

func (h *host) Identity() extension.Identity {
	id := extension.Identity{
		Version: h.deps.Version,
		Edition: Edition(h.deps.IsProbeRegistered),
	}
	if h.deps.Config == nil {
		return id
	}
	id.InstanceID = configuration.AgentInstanceID(h.deps.Config.GetAuthenticationKey())
	d := h.deps.Config.GetConfiguration()
	if f, ok := license.Current(); ok {
		// The sensor already validated on change (ent#699); identity must
		// not revalidate on every call.
		id.LicenseTier = string(f.Tier())
		if f.License != nil {
			id.LicenseID = f.License.ID
			id.LicenseExpiresAt = f.License.ExpiresAt
		}
		id.LicenseState = string(f.State)
		if f.Revocations != nil {
			id.LicenseRevocationsVersion = f.Revocations.Version
		}
	} else {
		tier, lic := LicenseInForce(d.Agent.License, d.Agent.AuthenticationKey, func() (license.Validator, error) {
			return license.GetDefaultValidator(7)
		})
		id.LicenseTier = tier
		if lic != nil {
			id.LicenseID = lic.ID
			id.LicenseExpiresAt = lic.ExpiresAt
		}
		if tier == string(license.TierFree) {
			id.LicenseState = "none"
		} else {
			id.LicenseState = "valid"
		}
	}
	id.ReleaseChannel = releaseChannel(d.Agent.IncludeBeta)
	id.ReleaseRing = releaseRing(d.Agent.RegistryUrl)
	return id
}

func (h *host) HostAttributes() (map[string]string, error) {
	return common.GetHostResourceAttributes()
}

func (h *host) Authorized(feature string) bool { return exporthook.Authorized(feature) }

func (h *host) Health() extension.Health {
	if h.deps.Config == nil {
		return extension.Health{Healthy: true, StartTime: h.deps.StartTime}
	}
	return CollectHealth(h.deps.Config.GetConfiguration(), h.deps.StartTime)
}

func (h *host) EffectiveConfig() ([]extension.ConfigFile, error) {
	if h.deps.Config == nil {
		return nil, nil
	}
	files, err := configuration.RedactedConfigFiles(h.deps.Config.GetConfigPath(), h.log)
	if err != nil {
		return nil, err
	}
	out := make([]extension.ConfigFile, len(files))
	for i, f := range files {
		out[i] = extension.ConfigFile{Name: f.Name, Body: f.Body}
	}
	return out, nil
}

func (h *host) PublishStatus(status map[string]any) { extension.SetStatus(h.name, status) }

func (h *host) ReloadConfig() error {
	if h.deps.Config == nil {
		return nil
	}
	return h.deps.Config.Reload()
}

func (h *host) RestoreConfig() error {
	if h.deps.Config == nil {
		return nil
	}
	return h.deps.Config.Restore()
}

func (h *host) StateDir() string {
	dir := instanceid.OwnStateDir()
	if dir == "" {
		return ""
	}
	// 0700 on Unix; Windows ignores the mode and inherits the data
	// folder ACL, so the same call is right there too.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		if h.log != nil {
			h.log.Warn().Err(err).Str("path", dir).Msg("Extension state directory could not be created")
		}
		return ""
	}
	return dir
}

func (h *host) SetLogLevel(level string) error {
	if level == "" {
		logger.ClearOverallLevel()
		return nil
	}
	return logger.SetOverallLevel(level)
}

func (h *host) SetAutoUpdatePaused(paused bool) {
	was := auto_update.Paused()
	auto_update.SetPaused(paused)
	if was != paused && h.log != nil {
		h.log.Info().Bool("paused", paused).Msg("Auto-update pause state changed by an extension")
	}
}

func (h *host) SetUpdateDirective(d *extension.UpdateDirective) {
	if d == nil {
		auto_update.SetDirective(nil)
		return
	}
	auto_update.SetDirective(&auto_update.Directive{
		Auto:           d.Auto,
		TargetVersion:  d.TargetVersion,
		AllowDowngrade: d.AllowDowngrade,
		Retry:          d.Retry,
		Revision:       d.Revision,
	})
}

func (h *host) UpdateStatus() extension.UpdateStatus {
	st := auto_update.CurrentStatus()
	localEnabled := false
	if h.deps.Config != nil {
		localEnabled = h.deps.Config.GetConfiguration().Agent.UpdateEnabled
	}
	return extension.UpdateStatus{
		State:        st.State,
		Target:       st.Target,
		Reason:       st.Reason,
		InstallKind:  auto_update.InstallKind(),
		SelfReplace:  auto_update.CanReplaceSelf(),
		LocalEnabled: localEnabled,
	}
}

func (h *host) OnUpdateStatusChange(fn func()) { auto_update.OnStatusChange(fn) }

func (h *host) ProbeCatalog() []extension.CatalogProbe {
	specs := probes.RegisteredProbeSpecs()
	out := make([]extension.CatalogProbe, 0, len(specs))
	for _, s := range specs {
		cp := extension.CatalogProbe{Type: s.Type}
		for _, p := range s.Params {
			cp.Params = append(cp.Params, extension.CatalogParam{
				Name:     p.Key,
				Kind:     string(p.Kind),
				Required: p.Required,
				Secret:   p.Secret,
			})
		}
		out = append(out, cp)
	}
	return out
}

func (h *host) FullCatalog() extension.FullCatalog {
	catalog := extension.RegisteredCatalog()
	for i := range catalog.Outputs {
		catalog.Outputs[i].Params = configuration.PublishedOutputParams(catalog.Outputs[i].Params)
	}
	return catalog
}

// releaseChannel names the update channel the local configuration asks
// for: "beta" when include_beta is set, "stable" otherwise.
func releaseChannel(includeBeta bool) string {
	if includeBeta {
		return "beta"
	}
	return "stable"
}

// releaseRing reads the ring name out of a `/ring/<name>` path segment of
// the registry URL; "all" when the URL has none or cannot be parsed.
func releaseRing(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "all"
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, seg := range segs {
		if seg == "ring" && i+1 < len(segs) && segs[i+1] != "" {
			return segs[i+1]
		}
	}
	return "all"
}

// CollectHealth reads the probe run state, the start failures, the output
// failures and the export activity: what status and doctor read.
func CollectHealth(cfg configuration.ConfigurationData, start time.Time) extension.Health {
	health := extension.Health{Healthy: !cfg.NoOutput, NoOutput: cfg.NoOutput, StartTime: start}

	for _, p := range cfg.Probes {
		rs := agentstate.GetProbeRunState(p.ID())
		ph := extension.ProbeHealth{
			Name:        p.Name,
			Enabled:     p.IsEnabled(),
			Running:     rs.Running,
			Health:      rs.Health,
			LastError:   rs.LastError,
			TargetDown:  rs.TargetDown,
			TargetError: rs.TargetError,
			StartedAt:   rs.StartedAt,
			LastCycle:   rs.LastCycle,
			EventDriven: rs.EventDriven,
		}
		if ph.Enabled && ph.Health == "failed" {
			health.Healthy = false
		}
		health.Probes = append(health.Probes, ph)
	}

	failures := agentstate.GetStrategyFailures()
	failing := agentstate.FailingExports()
	for _, sc := range cfg.StorageConfig {
		oh := outputHealthBase(sc)
		if items, oldest, ok := agentstate.OutputQueue(sc.Name); ok {
			oh.Queue = &extension.OutputQueue{Items: items, Oldest: oldest}
		}
		if f, ok := failures[sc.Name]; ok {
			oh.FailureReason, oh.FailureDetail = f.Reason, f.Detail
			health.Healthy = false
		}
		if slices.Contains(failing, sc.Name) {
			oh.Failing = true
			health.Healthy = false
		}
		activities := agentstate.GetExportActivities(sc.Name)
		oh.LastError = latestExportError(activities)
		oh.LastSent = latestExportSuccess(activities)
		health.Outputs = append(health.Outputs, oh)
	}
	for _, sc := range cfg.DisabledStorage {
		oh := outputHealthBase(sc)
		oh.Disabled = true
		if items, oldest, ok := agentstate.ScanOutputQueue(sc.Name, sc.Params); ok {
			oh.Queue = &extension.OutputQueue{Items: items, Oldest: oldest}
		}
		health.Outputs = append(health.Outputs, oh)
	}
	return health
}

// outputHealthBase names an output by its managed element when it has one,
// and carries its type.
func outputHealthBase(sc configuration.StorageConfig) extension.OutputHealth {
	oh := extension.OutputHealth{Name: sc.Name, Type: sc.Name}
	if sc.Label != "" {
		oh.Name = sc.Label
	}
	if out, ok := outputspec.For(sc.Name); ok {
		oh.Singleton = out.Singleton
	}
	return oh
}

func latestExportError(activities map[string]agentstate.ExportActivity) string {
	var latest time.Time
	var lastError string
	for _, activity := range activities {
		if activity.LastFailure.After(latest) {
			latest = activity.LastFailure
			lastError = activity.LastError
		}
	}
	return lastError
}

func latestExportSuccess(activities map[string]agentstate.ExportActivity) time.Time {
	var latest time.Time
	for _, activity := range activities {
		if activity.LastSuccess.After(latest) {
			latest = activity.LastSuccess
		}
	}
	return latest
}

// Edition names the build: "enterprise" when it carries a probe of the
// paid catalogue, "oss" otherwise.
func Edition(isRegistered func(probeType string) bool) string {
	if isRegistered == nil {
		return ""
	}
	for _, probeType := range license.KnownPaidProbes() {
		if isRegistered(probeType) {
			return "enterprise"
		}
	}
	return "oss"
}

// LicenseTier is the tier the licence token grants this agent: "free"
// without a token, or with one that is invalid, bound to another agent
// or expired past its grace period; "" when no validator is available.
func LicenseTier(token, agentKey string, newValidator func() (license.Validator, error)) string {
	tier, _ := LicenseInForce(token, agentKey, newValidator)
	return tier
}

// LicenseInForce is LicenseTier with the licence that grants it, nil
// when the tier is "free" or unknown.
func LicenseInForce(token, agentKey string, newValidator func() (license.Validator, error)) (string, *license.License) {
	if token == "" {
		return string(license.TierFree), nil
	}
	if newValidator == nil {
		return "", nil
	}
	validator, err := newValidator()
	if err != nil {
		return "", nil
	}
	lic, err := validator.ValidateLicense(token)
	if err != nil || lic == nil {
		return string(license.TierFree), nil
	}
	if agentKey != "" && !license.VerifyBinding(token, agentKey, lic) {
		return string(license.TierFree), nil
	}
	if lic.IsExpired && !validator.IsInGracePeriod(lic) {
		return string(license.TierFree), nil
	}
	return string(lic.Tier), lic
}

// newLicenseValidator is a seam: production uses the embedded key, tests
// swap it for a generated one so they can sign tokens.
var newLicenseValidator = func() (license.Validator, error) {
	return license.GetDefaultValidator(7)
}

// heldRevocationList reads the sidecar; an unreadable or invalid list
// counts as absent rather than blocking a licence push.
func heldRevocationList(path string, v *license.JWTValidator) (string, *license.RevocationList) {
	raw, err := configuration.ReadRevocationsSidecar(path)
	if err != nil || raw == "" {
		return "", nil
	}
	list, err := v.ValidateRevocationList(raw)
	if err != nil {
		return raw, nil
	}
	return raw, list
}

// applyMu serialises ApplyLicense and ApplyRevocations: each reads what is
// held, checks against it and writes, and two at once could put an older
// revocation list back over a newer one.
var applyMu sync.Mutex

func (h *host) ApplyLicense(token string) error {
	applyMu.Lock()
	defer applyMu.Unlock()
	if h.deps.Config == nil {
		return errors.New("no configuration")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return &extension.LicenseRefusal{Reason: "schema"}
	}
	validator, err := newLicenseValidator()
	if err != nil {
		return err
	}
	jwtValidator, _ := validator.(*license.JWTValidator)
	path := h.deps.Config.GetConfigPath()
	var held *license.RevocationList
	if jwtValidator != nil {
		_, held = heldRevocationList(path, jwtValidator)
	}
	cfg := h.deps.Config.GetConfiguration()
	f := license.Evaluate(validator, token, cfg.Agent.AuthenticationKey, held)
	switch f.State {
	case license.StateInvalid:
		reason := license.RefusalReason(f.Err)
		if f.Reason == license.ReasonBindingMismatch {
			reason = "binding"
		}
		return &extension.LicenseRefusal{Reason: reason, Err: f.Err}
	case license.StateExpired:
		return &extension.LicenseRefusal{Reason: "expired"}
	case license.StateRevoked:
		return &extension.LicenseRefusal{Reason: "revoked"}
	}
	if token == cfg.Agent.License {
		// A server resends the licence on every reconnection; the one in
		// force is neither rewritten nor reloaded.
		return nil
	}
	if err := configuration.WriteLicenseSidecar(path, token); err != nil {
		return fmt.Errorf("write license sidecar: %w", err)
	}
	if err := h.deps.Config.Reload(); err != nil {
		return fmt.Errorf("reload configuration: %w", err)
	}
	return nil
}

func (h *host) ApplyRevocations(token string) error {
	applyMu.Lock()
	defer applyMu.Unlock()
	if h.deps.Config == nil {
		return errors.New("no configuration")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return &extension.LicenseRefusal{Reason: "schema"}
	}
	validator, err := newLicenseValidator()
	if err != nil {
		return err
	}
	jwtValidator, ok := validator.(*license.JWTValidator)
	if !ok {
		return errors.New("license validator does not support revocation lists")
	}
	next, err := jwtValidator.ValidateRevocationList(token)
	if err != nil {
		return &extension.LicenseRefusal{Reason: license.RefusalReason(err), Err: err}
	}
	path := h.deps.Config.GetConfigPath()
	heldToken, held := heldRevocationList(path, jwtValidator)
	if held != nil {
		if next.Version == held.Version && token == heldToken {
			// Same list replayed: nothing to write or reload.
			return nil
		}
		if err := license.CheckNewer(next, held); err != nil {
			return &extension.LicenseRefusal{Reason: "stale", Err: err}
		}
	}
	if err := configuration.WriteRevocationsSidecar(path, token); err != nil {
		return fmt.Errorf("write revocations sidecar: %w", err)
	}
	if err := h.deps.Config.Reload(); err != nil {
		return fmt.Errorf("reload configuration: %w", err)
	}
	return nil
}

func (h *host) Restart(reason string) error {
	if h.log != nil {
		h.log.Warn().Str("reason", reason).Msg("Restart requested by an extension")
	}
	if err := selfrestart.Request(reason); err != nil {
		if h.log != nil {
			h.log.Info().Err(err).Msg("Restart refused")
		}
		return err
	}
	return nil
}

func (h *host) DoctorReport() ([]byte, error) { return diagsource.Doctor() }

func (h *host) StatusReport() ([]byte, error) { return diagsource.Status() }

var logTailLevels = map[string]zerolog.Level{
	"debug": zerolog.DebugLevel,
	"info":  zerolog.InfoLevel,
	"warn":  zerolog.WarnLevel,
	"error": zerolog.ErrorLevel,
}

func (h *host) LogTail(lines int, minLevel string) ([]string, error) {
	min, ok := logTailLevels[minLevel]
	if !ok {
		return nil, fmt.Errorf("unknown log level %q", minLevel)
	}
	path, jsonFormat, ok := logger.ActiveLogFile()
	if !ok {
		return nil, extension.ErrUnavailable
	}
	return logger.TailFile(path, jsonFormat, lines, min)
}

func (h *host) DetachedFiles() []extension.DetachedFile {
	if h.deps.Config == nil {
		return nil
	}
	return configuration.ListDetachedFiles(h.deps.Config.GetConfigPath())
}

func (h *host) RenameElementFile(file string, detach bool) error {
	if h.deps.Config == nil {
		return errors.New("no configuration")
	}
	return configuration.RenameElementFile(h.deps.Config.GetConfigPath(), file, detach)
}

func (h *host) ElementDirWritable(dir string) error {
	if h.deps.Config == nil {
		return errors.New("no configuration")
	}
	return configuration.ElementDirWritable(h.deps.Config.GetConfigPath(), dir)
}

var _ extension.DetachedOutputHost = (*host)(nil)

func (h *host) DetachedOutputRefusal(o extension.ManagedOutput, file string, previous *extension.ManagedOutput) string {
	if h.deps.Config == nil {
		return "file"
	}
	return configuration.DetachedOutputRefusal(h.deps.Config.GetConfigPath(), file, o, previous)
}

func (h *host) AdoptedOutputRefusal(o extension.ManagedOutput) string {
	if h.deps.Config == nil {
		return "param_file_only"
	}
	return configuration.AdoptedOutputRefusal(h.deps.Config.GetConfigPath(), o)
}

func (h *host) DetachedOutputSecretParams(file, outputType string) ([]string, error) {
	if h.deps.Config == nil {
		return nil, errors.New("no configuration")
	}
	return configuration.DetachedOutputSecretParams(h.deps.Config.GetConfigPath(), file, outputType)
}

var _ extension.DetachedProbeHost = (*host)(nil)

func (h *host) DetachedProbeSecretParams(file, name, probeType string) ([]string, error) {
	if h.deps.Config == nil {
		return nil, errors.New("no configuration")
	}
	return configuration.DetachedProbeSecretParams(h.deps.Config.GetConfigPath(), file, name, probeType)
}
