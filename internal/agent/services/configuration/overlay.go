package configuration

import (
	"encoding/json"
	"maps"
	"regexp"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/logredact"
)

// minOverlayInterval and maxOverlayInterval bound the interval an
// overlay may set, matching the signed overlay whitelist.
const (
	minOverlayInterval = 10
	maxOverlayInterval = 3600
)

// overlayTarget lets an extension overlay change a freshly loaded
// configuration through the narrow extension.OverlayTarget surface.
// Every mutation records how to undo it, so a panicking overlay leaves
// the configuration exactly as it was.
type overlayTarget struct {
	cfg        *LocalConfigurationData
	configPath string
	undo       []func()
	extension  string
	// previous and reported hold the refusals of the last load and this load.
	previous, reported map[string]string
	// refusals records why each element was refused for a value, by kind and name.
	refusals map[string]string
}

// applyOverlays runs the registered overlays on cfg, one extension at a
// time. A panicking overlay is recovered, logged at Error with the
// extension name and rolled back, so it can neither crash the agent
// during a reload nor leave half of its changes behind. Probe
// parameters are copied before the first change so a map shared with
// the previous configuration is never written.
// The returned map contains this load's refusals, keyed by extension,
// so the next load can suppress warnings for unchanged refusals.
func applyOverlays(cfg *LocalConfigurationData, configPath string, previous map[string]string) map[string]string {
	reported := make(map[string]string)
	for _, e := range extension.Registered() {
		if e.Overlay == nil {
			continue
		}
		t := &overlayTarget{
			cfg:        cfg,
			configPath: configPath,
			extension:  e.Name,
			previous:   previous,
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.rollback()
					log.Error().Str("extension", e.Name).Any("panic", r).Msg("Extension overlay panicked; its changes were discarded")
				}
			}()
			e.Overlay(t)
		}()
		maps.Copy(reported, t.reported)
	}
	return reported
}

// notifyOverlaysLoaded tells each extension whether the configuration
// produced by the overlays was put in force.
func notifyOverlaysLoaded(accepted bool) {
	for _, e := range extension.Registered() {
		if e.OverlayLoaded != nil {
			e.OverlayLoaded(accepted)
		}
	}
}

// rollback undoes every change this overlay made, last first.
func (t *overlayTarget) rollback() {
	for i := len(t.undo) - 1; i >= 0; i-- {
		t.undo[i]()
	}
	t.undo = nil
}

func (t *overlayTarget) Probes() []extension.OverlayProbe {
	names := make([]string, len(t.cfg.Probes))
	for i, p := range t.cfg.Probes {
		names[i] = p.Name
	}
	envDefined := EnvProbeSources(names)
	reported, secretBearing, _ := reportedProbes(t.configPath)
	files := probeSourceFiles(t.configPath)
	out := make([]extension.OverlayProbe, 0, len(t.cfg.Probes))
	for _, p := range t.cfg.Probes {
		seconds, _ := wholeSeconds(p.Params["interval"])
		targetParams := []string{}
		for k := range reported[p.Name] {
			if extension.IsTargetParam(k) {
				targetParams = append(targetParams, k)
			}
		}
		if len(targetParams) > 0 {
			sort.Strings(targetParams)
		} else {
			targetParams = nil
		}
		probe := extension.OverlayProbe{
			Name:            p.Name,
			Type:            p.Type,
			DisabledLocally: p.Enabled != nil && !*p.Enabled,
			Interval:        seconds,
			EnvDefined:      len(envDefined[p.Name]) > 0,
			Params:          reported[p.Name],
			SecretParams:    secretBearing[p.Name],
			TargetParams:    targetParams,
		}
		if len(envDefined[p.Name]) == 0 {
			if f, ok := files[p.Name]; ok {
				probe.File = f.File
				probe.FileProbes = f.Count
			}
		}
		out = append(out, probe)
	}
	return out
}

// Outputs lists the outputs of the loaded configuration with the
// strategies.d file of each; an output written in the main file has none.
func (t *overlayTarget) Outputs() []extension.OverlayOutput {
	files := outputSourceFiles(t.configPath)
	out := make([]extension.OverlayOutput, 0, len(t.cfg.Storage))
	for _, s := range t.cfg.Storage {
		out = append(out, extension.OverlayOutput{
			Name:        s.Name,
			Type:        s.Name,
			File:        files[s.Name].File,
			FileOutputs: files[s.Name].Count,
		})
	}
	return t.withReportedParams(out)
}

func reportedProbes(configPath string) (masked map[string]map[string]any, secretBearing map[string][]string, ok bool) {
	if configPath == "" {
		return nil, nil, false
	}
	data, err := loadMerged(configPath, nil)
	if err != nil {
		return nil, nil, false
	}
	masked = make(map[string]map[string]any, len(data.Probes))
	secretBearing = make(map[string][]string, len(data.Probes))
	for _, p := range data.Probes {
		probeSpec, _ := spec.For(p.Type)
		raw := map[string]any(p.Params)
		masked[p.Name] = maskReported(probeSpec.Params, raw)
		secretBearing[p.Name] = secretBearingParams(probeSpec.Params, raw)
	}
	return masked, secretBearing, true
}

func maskReported(params []spec.ParamSpec, raw map[string]any) map[string]any {
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		if p, ok := reportedParam(params, k); ok {
			out[k] = maskReportedEntry(p, k, v)
		} else {
			out[k] = maskReportedValue(k, v)
		}
	}
	return out
}

// wholeReferencePattern matches a value that is one whole reference and
// nothing else, for the schemes the agent can resolve.
var wholeReferencePattern = regexp.MustCompile(`^\$\{(env|secret|file):[^}]+\}$`)

// isAllowedReference reports whether s is a single whole reference of an
// allowed scheme without a default, so it can be reported as-is.
func isAllowedReference(s string) bool {
	return wholeReferencePattern.MatchString(s) && !strings.Contains(s, ":-")
}

func maskReportedValue(key string, v any) any {
	if v != nil && reportSecretKey(key) {
		if s, isString := v.(string); !isString || !isAllowedReference(s) {
			return "***"
		}
	}
	switch value := v.(type) {
	case string:
		if isAllowedReference(value) {
			return value
		}
		if strings.Contains(value, "${") {
			return "***"
		}
		return logredact.String(value)
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, child := range value {
			out[k] = maskReportedValue(k, child)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			out[i] = maskReportedValue(key, child)
		}
		return out
	default:
		return v
	}
}

// reportSecretKeyPattern widens logredact.IsSecretKey for what leaves the
// host: names such as pass, pwd or auth carry secrets too.
var reportSecretKeyPattern = regexp.MustCompile(`(?i)(pass|pwd|private|auth|cookie|session|apikey)`)

func reportSecretKey(key string) bool {
	return logredact.IsSecretKey(key) || reportSecretKeyPattern.MatchString(key)
}

// secretBearingParams returns the sorted names of the top-level parameters
// that carry or may carry a secret: a value the specification marks secret
// at any depth, a secret-like name with a value, a reference, or a value
// the log redaction changes.
func secretBearingParams(params []spec.ParamSpec, raw map[string]any) []string {
	var out []string
	for k, v := range raw {
		if v == nil {
			continue
		}
		p, specified := reportedParam(params, k)
		if valueHasSecret(k, v) || (specified && specHasSecret(p, v)) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func valueHasSecret(key string, v any) bool {
	if v == nil {
		return false
	}
	if reportSecretKey(key) {
		return true
	}
	switch value := v.(type) {
	case string:
		return strings.Contains(value, "${") || logredact.String(value) != value
	case map[string]any:
		for k, child := range value {
			if valueHasSecret(k, child) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if valueHasSecret(key, child) {
				return true
			}
		}
	}
	return false
}

func (t *overlayTarget) SetProbeEnabled(name string, enabled bool) bool {
	i := t.probeIndex(name)
	if i < 0 {
		return false
	}
	// The local file wins: a probe it disables stays disabled.
	if enabled && t.cfg.Probes[i].Enabled != nil && !*t.cfg.Probes[i].Enabled {
		return false
	}
	prev := t.cfg.Probes[i].Enabled
	t.undo = append(t.undo, func() { t.cfg.Probes[i].Enabled = prev })
	t.cfg.Probes[i].Enabled = &enabled
	return true
}

func (t *overlayTarget) SetProbeInterval(name string, seconds int) bool {
	i := t.probeIndex(name)
	if i < 0 || seconds < minOverlayInterval || seconds > maxOverlayInterval {
		return false
	}
	prev := t.cfg.Probes[i].Params
	t.undo = append(t.undo, func() { t.cfg.Probes[i].Params = prev })
	params := maps.Clone(prev)
	if params == nil {
		params = ProbeConfigParams{}
	}
	params["interval"] = seconds
	t.cfg.Probes[i].Params = params
	return true
}

func (t *overlayTarget) AddProbe(p extension.ManagedProbe) bool {
	if p.Name == "" || p.Type == "" {
		return false
	}
	if p.Interval != 0 && (p.Interval < minOverlayInterval || p.Interval > maxOverlayInterval) {
		return false
	}
	if t.probeIndex(p.Name) >= 0 {
		return false
	}
	if _, ok := p.Params["interval"]; ok {
		return false
	}
	params, err := resolveManagedParams(p.Params)
	if err != nil {
		if t.newRefusal("probe", p.Name, err.Error()) {
			log.Warn().Str("probe", p.Name).Err(err).Msg("Managed probe not added")
		}
		return false
	}
	probeSpec, _ := spec.For(p.Type)
	if t.refusesNetworkPath("probe", p.Name, probeSpec.Params, params, nil) {
		return false
	}
	if p.Interval != 0 {
		params["interval"] = p.Interval
	}
	idx := len(t.cfg.Probes)
	t.undo = append(t.undo, func() {
		t.cfg.Probes = append(t.cfg.Probes[:idx], t.cfg.Probes[idx+1:]...)
	})
	t.cfg.Probes = append(t.cfg.Probes, ProbeConfig{
		Name:    p.Name,
		Type:    p.Type,
		Enabled: &p.Enabled,
		Params:  params,
	})
	return true
}

func (t *overlayTarget) AdoptProbe(p extension.ManagedProbe) bool {
	i := t.probeIndex(p.Name)
	if i < 0 {
		return false
	}
	local := t.cfg.Probes[i]
	if AdoptionRefusal(local, p, t.configPath) != "" {
		return false
	}
	// Same rule as AddProbe: only ${secret:fleet.<name>} is resolved, any
	// other ${…} refuses the adoption.
	resolved, err := resolveManagedParams(p.Params)
	if err != nil {
		if t.newRefusal("probe", p.Name, err.Error()) {
			log.Warn().Str("probe", p.Name).Err(err).Msg("Adoption not applied")
		}
		return false
	}
	probeSpec, _ := spec.For(p.Type)
	if t.refusesNetworkPath("probe", p.Name, probeSpec.Params, resolved, map[string]any(local.Params)) {
		if p.Enabled {
			return false
		}
		// A refused pause still holds: disable the local element with its own
		// parameters, ignoring managed values and any interval.
		resolved = nil
		p.Interval = 0
	}
	prev := t.cfg.Probes[i]
	t.undo = append(t.undo, func() { t.cfg.Probes[i] = prev })
	params := spec.WithoutOtherNames(probeSpec.Params, map[string]any(prev.Params), resolved)
	for k, v := range resolved {
		params[k] = v
	}
	if p.Interval != 0 {
		params["interval"] = p.Interval
	}
	adopted := prev
	enabled := p.Enabled
	adopted.Enabled = &enabled
	adopted.Params = params
	t.cfg.Probes[i] = adopted
	return true
}

func sameParamValue(a, b any) bool {
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(aj) == string(bj)
}

func (t *overlayTarget) Entities() extension.EntitySwitches {
	e := t.cfg.Entities
	if e == nil {
		return extension.EntitySwitches{}
	}
	return extension.EntitySwitches{
		Enabled:     e.Enabled,
		DependsOn:   e.DependsOn != nil && e.DependsOn.Enabled,
		Neighbors:   e.Neighbors != nil && e.Neighbors.Enabled,
		Aggregation: e.Aggregation != nil && e.Aggregation.Enabled,
	}
}

func (t *overlayTarget) SetEntities(s extension.EntitySwitches) {
	prev := t.cfg.Entities
	t.undo = append(t.undo, func() { t.cfg.Entities = prev })
	var e EntitiesConfig
	if t.cfg.Entities != nil {
		e = *t.cfg.Entities
	}
	e.Enabled = s.Enabled
	e.DependsOn = withDependsOn(e.DependsOn, s.DependsOn)
	e.Neighbors = withNeighbors(e.Neighbors, s.Neighbors)
	e.Aggregation = withAggregation(e.Aggregation, s.Aggregation)
	t.cfg.Entities = &e
}

func (t *overlayTarget) probeIndex(name string) int {
	for i, p := range t.cfg.Probes {
		if p.Name == name {
			return i
		}
	}
	return -1
}

func withDependsOn(c *EntitiesDependsOnConfig, enabled bool) *EntitiesDependsOnConfig {
	var out EntitiesDependsOnConfig
	if c != nil {
		out = *c
	}
	out.Enabled = enabled
	return &out
}

func withNeighbors(c *EntitiesNeighborsConfig, enabled bool) *EntitiesNeighborsConfig {
	var out EntitiesNeighborsConfig
	if c != nil {
		out = *c
	}
	out.Enabled = enabled
	return &out
}

func withAggregation(c *EntitiesAggregationConfig, enabled bool) *EntitiesAggregationConfig {
	var out EntitiesAggregationConfig
	if c != nil {
		out = *c
	}
	out.Enabled = enabled
	return &out
}

// wholeSeconds reads an interval written as a whole number, whatever
// numeric type the YAML decoder gave it.
func wholeSeconds(v interface{}) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		if float64(int(n)) == n {
			return int(n), true
		}
	}
	return 0, false
}

func maskReportedEntry(p spec.ParamSpec, key string, v any) any {
	if p.Secret {
		if v == nil {
			return nil
		}
		if m, ok := v.(map[string]any); ok {
			out := make(map[string]any, len(m))
			for name, value := range m {
				if keptKey(name, p.ReadableKeys) {
					if reportedScalar(value) {
						out[name] = maskReportedValue(name, value)
					} else {
						out[name] = maskReportedSecret(value)
					}
				} else {
					out[name] = maskReportedSecret(value)
				}
			}
			return out
		}
		return maskReportedSecret(v)
	}

	// A secret-like key keeps its whole value masked, including blocks.
	if reportSecretKey(key) {
		return maskReportedValue(key, v)
	}

	if len(p.Fields) != 0 {
		switch value := v.(type) {
		case map[string]any:
			return maskReported(p.Fields, value)
		case []any:
			out := make([]any, len(value))
			for i, element := range value {
				if m, ok := element.(map[string]any); ok {
					out[i] = maskReported(p.Fields, m)
				} else if declaresSecret(p) {
					out[i] = maskReportedSecret(element)
				} else {
					out[i] = maskReportedValue(key, element)
				}
			}
			return out
		default:
			if declaresSecret(p) {
				return maskReportedSecret(v)
			}
			return maskReportedValue(key, v)
		}
	}

	return maskReportedValue(key, v)
}

func maskReportedSecret(v any) any {
	if v == nil {
		return nil
	}
	if s, ok := v.(string); ok && isAllowedReference(s) {
		return s
	}
	return "***"
}

func specHasSecret(p spec.ParamSpec, v any) bool {
	if v == nil {
		return false
	}

	if p.Secret {
		if m, ok := v.(map[string]any); ok {
			for name, value := range m {
				if keptKey(name, p.ReadableKeys) {
					if !reportedScalar(value) {
						return true
					}
				} else if value != nil {
					return true
				}
			}
			return false
		}
		return true
	}

	mapHasSecret := func(m map[string]any) bool {
		for key, value := range m {
			field, ok := reportedParam(p.Fields, key)
			if ok && specHasSecret(field, value) {
				return true
			}
		}
		return false
	}

	switch value := v.(type) {
	case map[string]any:
		return mapHasSecret(value)
	case []any:
		for _, element := range value {
			if m, ok := element.(map[string]any); ok {
				if mapHasSecret(m) {
					return true
				}
			} else if element != nil && declaresSecret(p) {
				return true
			}
		}
	default:
		return declaresSecret(p)
	}
	return false
}

func reportedParam(params []spec.ParamSpec, key string) (spec.ParamSpec, bool) {
	for _, p := range params {
		if p.Key == key {
			return p, true
		}
		for _, accepted := range p.AlsoAccepts {
			if accepted == key {
				return p, true
			}
		}
	}
	return spec.ParamSpec{}, false
}

func declaresSecret(p spec.ParamSpec) bool {
	if p.Secret {
		return true
	}
	for _, field := range p.Fields {
		if declaresSecret(field) {
			return true
		}
	}
	return false
}

func reportedScalar(v any) bool {
	switch v.(type) {
	case nil, string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64:
		return true
	default:
		return false
	}
}
