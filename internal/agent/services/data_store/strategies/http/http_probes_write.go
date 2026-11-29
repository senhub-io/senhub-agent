package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gorilla/mux"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/governance"
)

// probeWriteRequest is the body of a create or update: the same shape
// the listing returns, minus the live state.
type probeWriteRequest struct {
	Name    string                 `json:"name"`
	Type    string                 `json:"type"`
	Enabled *bool                  `json:"enabled"`
	Params  map[string]interface{} `json:"params"`
	// Governance is the instance's optional governance block; an empty
	// object means none, so a form with nothing filled in writes nothing.
	Governance map[string]interface{} `json:"governance,omitempty"`
	// CustomTags are stamped on every datapoint of the instance, for
	// filtering in a poller; labels in Governance describe ownership.
	CustomTags map[string]string `json:"custom_tags,omitempty"`
}

type probeWriteResponse struct {
	Status   string   `json:"status"`
	Path     string   `json:"path,omitempty"`
	Applied  string   `json:"applied,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// handleProbeCreate writes a new managed fragment for a probe instance.
// Everything that would make the file useless is refused before it is
// written: an unknown type, a licence that would not run it, a name
// that is invalid or taken, a params map the schema or the constructor
// rejects, and the legacy layout.
func (h *HTTPSyncStrategy) handleProbeCreate(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authManager.AuthenticateAndExtract(w, r)
	if !ok {
		return
	}
	req, ok := h.decodeProbeWrite(w, r)
	if !ok {
		return
	}
	// A probe the fleet server created already holds this name.
	if mf, managed := extension.ManagedFieldsFor(req.Name); managed && mf.Added {
		writeManagedFieldLocked(w, "/managed_probes/"+escapeJSONPointerToken(req.Name))
		return
	}
	ps, warnings, ok := h.checkProbeWrite(w, req, nil)
	if !ok {
		return
	}
	path, err := configuration.CreateProbeFragment(h.agentConfig.GetConfigPath(), req.toConfig(), secretPathsOf(ps))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A probe created disabled is kept with its secrets and never started;
	// saying the agent starts it contradicts the row it lands on.
	applied := fmt.Sprintf("probe %q created; the agent starts it on its own", req.Name)
	if req.Enabled != nil && !*req.Enabled {
		applied = fmt.Sprintf("probe %q created, disabled; enable it when you want the agent to collect", req.Name)
	}
	writeJSON(w, http.StatusCreated, probeWriteResponse{Status: "success", Path: path,
		Applied: applied, Warnings: warnings})
}

// handleProbeUpdate rewrites a managed fragment. The name in the path is
// the identity; the body may carry it too and must then match.
func (h *HTTPSyncStrategy) handleProbeUpdate(w http.ResponseWriter, r *http.Request) {
	_, ok := h.authManager.AuthenticateAndExtract(w, r)
	if !ok {
		return
	}
	name := mux.Vars(r)["name"]
	req, ok := h.decodeProbeWrite(w, r)
	if !ok {
		return
	}
	if req.Name != "" && req.Name != name {
		writeJSONError(w, http.StatusBadRequest, "a probe cannot be renamed; delete it and create it under the new name")
		return
	}
	req.Name = name
	if refuseEnvProbe(w, name) {
		return
	}
	existing, found, err := configuration.ReadProbeFragment(h.agentConfig.GetConfigPath(), name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	stored := existing.Params
	if found {
		if ps, has := spec.For(existing.Type); has {
			if err := credentialsStayWithDestination(ps.Params, ps.SecretPaths(), stored, req.Params); err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	if mf, managed := extension.ManagedFieldsFor(name); managed {
		kept := map[string]bool{}
		if ps, has := spec.For(existing.Type); has {
			for _, sp := range ps.SecretPaths() {
				kept[sp] = true
			}
		}
		cur := probeFields{Type: existing.Type, Enabled: existing.Enabled, Params: existing.Params}
		next := probeFields{Type: req.Type, Enabled: req.Enabled, Params: req.Params, Kept: kept}
		if path := lockedProbeChange(name, mf, cur, next); path != "" {
			writeManagedFieldLocked(w, path)
			return
		}
	}
	// A body that says nothing about enabled asks for a params-only
	// edit: it must not bring back a probe the operator disabled.
	if req.Enabled == nil && found {
		req.Enabled = existing.Enabled
	}
	ps, warnings, ok := h.checkProbeWrite(w, req, stored)
	if !ok {
		return
	}
	path, err := configuration.UpdateProbeFragment(h.agentConfig.GetConfigPath(), req.toConfig(), secretPathsOf(ps))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, probeWriteResponse{Status: "success", Path: path,
		Applied: fmt.Sprintf("probe %q updated; the agent restarts it on its own", name), Warnings: warnings})
}

// handleProbeDelete removes a managed fragment. Prefer disabling: a
// deleted probe loses its credentials and settings.
func (h *HTTPSyncStrategy) handleProbeDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	name := mux.Vars(r)["name"]
	if refuseEnvProbe(w, name) {
		return
	}
	// The fleet server manages this probe: removing its local file would
	// pull the probe from under it.
	if _, managed := extension.ManagedFieldsFor(name); managed {
		writeManagedFieldLocked(w, "/managed_probes/"+escapeJSONPointerToken(name))
		return
	}
	path, err := configuration.DeleteProbeFragment(h.agentConfig.GetConfigPath(), name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, probeWriteResponse{Status: "success", Path: path,
		Applied: fmt.Sprintf("probe %q removed; the agent stops it on its own", name)})
}

// refuseEnvProbe answers 409 for a probe the environment declares or
// adjusts: what the console wrote to a file would be overridden by the
// variables at the next start, so the change is refused instead of lost.
func refuseEnvProbe(w http.ResponseWriter, name string) bool {
	vars := configuration.EnvProbeSources([]string{name})[name]
	if len(vars) == 0 {
		return false
	}
	writeJSONError(w, http.StatusConflict, fmt.Sprintf("probe %q is set by environment variables (%s); change them where the agent is started, not here", name, strings.Join(vars, ", ")))
	return true
}

func (h *HTTPSyncStrategy) decodeProbeWrite(w http.ResponseWriter, r *http.Request) (probeWriteRequest, bool) {
	var req probeWriteRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return req, false
	}
	if h.agentConfig.GetConfigPath() == "" {
		writeJSONError(w, http.StatusInternalServerError, "the agent config path is not known to this strategy")
		return req, false
	}
	if req.Params == nil {
		req.Params = map[string]interface{}{}
	}
	dropRedactedValues(req.Params)
	return req, true
}

// checkProbeWrite applies, in order, the checks that decide whether the
// fragment is worth writing: known type, licence, schema, constructor.
// It returns the schema (for secret paths) and constructor warnings.
// checkProbeWrite validates what the fragment will hold once the values
// the form left out are taken back from the file: a required secret
// already in the store is not missing because the form did not resend
// the reference it only ever displayed as "Stored".
func (h *HTTPSyncStrategy) checkProbeWrite(w http.ResponseWriter, req probeWriteRequest, stored map[string]interface{}) (spec.Probe, []string, bool) {
	ps, has := spec.For(req.Type)
	if !has {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("probe type %q is not in the catalogue of this agent", req.Type))
		return ps, nil, false
	}
	if reason := h.configManager.Console().execRefusal(ps, req.Params, stored); reason != "" {
		writeJSONError(w, http.StatusForbidden, reason)
		return ps, nil, false
	}
	if verdict := annotateCatalogEntry(ps, h.currentLicense(), h.licenseAgentKey()); !verdict.Authorized {
		writeJSONError(w, http.StatusForbidden, fmt.Sprintf("probe type %q: %s", req.Type, verdict.Reason))
		return ps, nil, false
	}
	asWritten := paramsAsWritten(stored, req.Params, secretPathsOf(ps))
	if problems := ps.CheckParams(asWritten); len(problems) > 0 {
		msgs := make([]string, 0, len(problems))
		for _, p := range problems {
			msgs = append(msgs, p.String())
		}
		writeJSONError(w, http.StatusBadRequest, "parameters: "+strings.Join(msgs, "; "))
		return ps, nil, false
	}
	if err := checkGovernanceBlock(req.Governance); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return ps, nil, false
	}
	var warnings []string
	if ProbeChecker != nil {
		issues, err := ProbeChecker(req.Type, asWritten)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "the probe refuses this configuration: "+err.Error())
			return ps, nil, false
		}
		for _, is := range issues {
			warnings = append(warnings, fmt.Sprintf("param %q reads %v, which is not %s; the probe uses its default", is.Key, is.Got, is.Want))
		}
	}
	return ps, warnings, true
}

func (req probeWriteRequest) toConfig() configuration.ProbeConfig {
	cfg := configuration.ProbeConfig{Name: req.Name, Type: req.Type, Enabled: req.Enabled, Params: req.Params}
	if len(req.Governance) > 0 {
		cfg.Governance = req.Governance
	}
	if len(req.CustomTags) > 0 {
		cfg.CustomTags = req.CustomTags
	}
	return cfg
}

// checkGovernanceBlock applies the same two checks `config check` runs:
// the shape against the shared schema, then the values against the
// governance package's closed sets. Nil and empty are fine.
func checkGovernanceBlock(v map[string]interface{}) error {
	if len(v) == 0 {
		return nil
	}
	if problems := spec.CheckGovernance(v); len(problems) > 0 {
		msgs := make([]string, 0, len(problems))
		for _, p := range problems {
			msgs = append(msgs, p.String())
		}
		return errors.New(strings.Join(msgs, "; "))
	}
	if _, err := governance.Parse(v); err != nil {
		return fmt.Errorf("governance: %w", err)
	}
	return nil
}

// secretPathsOf lists the dotted param paths the schema marks secret.
func secretPathsOf(ps spec.Probe) []string { return ps.SecretPaths() }
