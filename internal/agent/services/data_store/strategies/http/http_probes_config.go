package http

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
)

// configuredProbe is one probe instance as the configurator lists it:
// what the file says, whether the console owns that file, and what the
// agent is doing with it right now.
type configuredProbe struct {
	Name       string                 `json:"name"`
	Type       string                 `json:"type"`
	Enabled    bool                   `json:"enabled"`
	Params     map[string]interface{} `json:"params"`
	Governance map[string]interface{} `json:"governance,omitempty"`
	CustomTags map[string]string      `json:"custom_tags,omitempty"`
	Managed    bool                   `json:"managed"`
	// EnvVariables names the SENHUB_PROBE_* variables that declare this
	// probe or set one of its parameters. Such a probe is read-only here:
	// a change saved to a file would be overridden at the next start.
	EnvVariables []string `json:"env_variables,omitempty"`
	Running      bool     `json:"running"`
	Health       string   `json:"health,omitempty"`
	// LastError says why the last cycle failed while Health is "failed".
	LastError  string `json:"last_error,omitempty"`
	Tier       string `json:"tier"`
	Authorized bool   `json:"authorized"`
	Reason     string `json:"reason,omitempty"`
	HasSchema  bool   `json:"has_schema"`
	// Interval is the collection cadence in seconds as configured, or
	// the type's default; 0 when neither is known (a listener probe).
	Interval int `json:"interval,omitempty"`
	// IntervalRemote is true when the probe runs at an interval a remote
	// management overlay set, and FileInterval is then what the file says.
	IntervalRemote bool `json:"interval_remote,omitempty"`
	FileInterval   int  `json:"file_interval,omitempty"`
	// MetricsCount and LastUpdate come from the metric cache: how many
	// series this probe holds and when it last wrote one.
	MetricsCount int        `json:"metrics_count"`
	LastUpdate   *time.Time `json:"last_update,omitempty"`
	// TargetUp is the probe's own verdict on what it watches, read from
	// its `senhub.<area>.up` series. Nil for a probe that measures this
	// host and reaches out to nothing. It is not Health: a database that
	// refuses the connection is a successful collection reporting a down
	// target, so Health stays "ok" and this carries the other half.
	TargetUp *bool `json:"target_up,omitempty"`
	// TargetMetric names the series TargetUp was read from.
	TargetMetric string `json:"target_metric,omitempty"`
	// TargetError is the class of the last failing check (timeout,
	// auth_denied, ...), set while the probe reports its target down.
	TargetError string `json:"target_error,omitempty"`
	// Fleet is set when a fleet server manages this probe.
	Fleet *fleetFields `json:"fleet,omitempty"`
}

type configuredProbesResponse struct {
	Probes []configuredProbe `json:"probes"`
	Count  int               `json:"count"`
}

// handleConfiguredProbes lists the probes the configuration on disk
// declares, with their live state. It replaces a listing derived from
// the metric cache, which could only name probes that had emitted
// something and knew nothing about a probe that failed to start.
func (h *HTTPSyncStrategy) handleConfiguredProbes(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authManager.AuthenticateAndExtract(w, r)
	if !ok {
		return
	}
	configPath := h.agentConfig.GetConfigPath()
	if configPath == "" {
		writeJSONError(w, http.StatusInternalServerError, "the agent config path is not known to this strategy")
		return
	}
	cfg, err := configuration.LoadFromDisk(configPath, nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "loading the configuration: "+err.Error())
		return
	}
	lic := h.currentLicense()
	stats := map[string]ProbeStatistics{}
	if h.cache != nil {
		stats = h.cache.GetProbeStatistics()
	}
	names := make([]string, 0, len(cfg.Probes))
	for _, p := range cfg.Probes {
		names = append(names, p.Name)
	}
	envSources := configuration.EnvProbeSources(names)
	out := make([]configuredProbe, 0, len(cfg.Probes))
	for _, p := range cfg.Probes {
		state := agentstate.GetProbeRunState(p.ID())
		// A probe whose parameters a remote overlay changed runs under another ID; its name still finds it.
		if !state.Running {
			if s, ok := agentstate.ProbeRunStateByName(p.Name); ok {
				state = s
			}
		}
		ps, hasSpec := spec.For(p.Type)
		var secretPaths []string
		if hasSpec {
			secretPaths = secretPathsOf(ps)
		}
		// The loaded configuration has its references resolved; the form
		// needs the file's own words, where a stored secret is a
		// ${secret:...} reference it can show as such.
		params := p.Params
		managed := configuration.IsManagedProbeFragment(configuration.ProbeFragmentPath(configPath, p.Name))
		if managed {
			if raw, err := configuration.ReadProbeFragmentParams(configPath, p.Name); err == nil && raw != nil {
				params = raw
			}
		}
		entry := configuredProbe{
			Name:       p.Name,
			Type:       p.Type,
			Enabled:    p.IsEnabled(),
			Params:     sanitizeForConsole(params, secretPaths),
			Governance: p.Governance,
			CustomTags: p.CustomTags,
			Managed:    managed,

			EnvVariables: envSources[p.Name],
			Running:      state.Running,
			Health:       state.Health,
			LastError:    state.LastError,
			Tier:         "free",
			Authorized:   true,
		}
		if st, seen := stats[p.Name]; seen {

			entry.MetricsCount = st.MetricsCount
			if !st.LastUpdate.IsZero() {
				t := st.LastUpdate
				entry.LastUpdate = &t
			}
			entry.TargetUp = st.TargetUp
			entry.TargetMetric = st.TargetMetric
		}
		if state.Running && state.TargetDown {
			down := false
			entry.TargetUp = &down
			entry.TargetError = state.TargetError
		}
		known := ps
		if !hasSpec {
			known = spec.Probe{Type: p.Type}
		}
		entry.HasSchema = hasSpec
		entry.Interval = intervalOf(p.Params, known.DefaultInterval)
		if live, ok := agentstate.ProbeIntervalByName(p.Name); ok && live > 0 && live != entry.Interval {
			entry.FileInterval = entry.Interval
			entry.Interval = live
			entry.IntervalRemote = true
		}
		verdict := annotateCatalogEntry(known, lic, h.licenseAgentKey())
		entry.Tier, entry.Authorized, entry.Reason = verdict.Tier, verdict.Authorized, verdict.Reason
		out = append(out, entry)
	}
	out = withFleetProbes(out)
	writeJSON(w, http.StatusOK, configuredProbesResponse{Probes: out, Count: len(out)})
}

// intervalOf reads the interval of a params map in seconds: a number,
// or a duration string ("30s", "5m"); fallback when absent or unreadable.
func intervalOf(params map[string]interface{}, fallback int) int {
	switch v := params["interval"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if d, err := time.ParseDuration(v); err == nil {
			return int(d.Seconds())
		}
	}
	return fallback
}

// fleetFields is what a fleet server sets on a probe it manages and what
// it leaves open to local settings. Added marks a probe the server created,
// which has no local file and is read-only here.
type fleetFields struct {
	Added bool     `json:"added,omitempty"`
	Set   []string `json:"set"`
	Open  []string `json:"open"`
}

// withFleetProbes marks the probes a fleet server manages and appends,
// read-only, the ones it added that no local file declares.
func withFleetProbes(list []configuredProbe) []configuredProbe {
	present := make(map[string]bool, len(list))
	for _, entry := range list {
		present[strings.ToLower(entry.Name)] = true
	}
	for i := range list {
		mf, ok := extension.ManagedFieldsFor(list[i].Name)
		if !ok {
			continue
		}
		list[i].Fleet = &fleetFields{Added: mf.Added, Set: mf.Set, Open: mf.Open}
	}
	all := extension.AllManagedFields()
	names := make([]string, 0, len(all))
	for name, mf := range all {
		if !mf.Added {
			continue
		}
		if present[strings.ToLower(name)] {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		mf := all[name]
		list = append(list, configuredProbe{
			Name:       name,
			Type:       mf.Type,
			Enabled:    true,
			Params:     map[string]interface{}{},
			Managed:    false,
			Tier:       "free",
			Authorized: true,
			Fleet:      &fleetFields{Added: true, Set: mf.Set, Open: mf.Open},
		})
	}
	return list
}
