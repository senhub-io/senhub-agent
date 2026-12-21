package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gorilla/mux"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/data_store/strategies/otlp"
	"senhub-agent.go/internal/agent/services/data_store/strategies/zabbix"
)

// The outputs API is the strategies.d counterpart of the probes API:
// one file per output, the same schema model for the forms, and the
// live state next to what the file says. An output is named by its
// strategy type, because the loader keeps one per type.

// outputCatalogEntry is one output type the console can offer.
type outputCatalogEntry struct {
	outputspec.Output
	// Configured says a file already exists for this type; a singleton
	// or an already configured output is edited, not added.
	Configured bool `json:"configured"`
}

type outputCatalogResponse struct {
	Outputs       []outputCatalogEntry `json:"outputs"`
	SchemaVersion int                  `json:"schema_version"`
	GroupLabels   map[string]string    `json:"group_labels"`
}

// outputActivity is the delivery record of a push output.
type outputActivity struct {
	LastSuccess *time.Time `json:"last_success,omitempty"`
	LastFailure *time.Time `json:"last_failure,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	Successes   uint64     `json:"successes"`
	Failures    uint64     `json:"failures"`
}

// outputReader is the last poller seen on one endpoint family of the
// http output.
type outputReader struct {
	Endpoint string     `json:"endpoint"`
	Enabled  bool       `json:"enabled"`
	Last     *time.Time `json:"last,omitempty"`
	From     string     `json:"from,omitempty"`
	Total    uint64     `json:"total"`
}

// configuredOutput is one output as the console lists it.
type configuredOutput struct {
	Name        string                 `json:"name"`
	Type        string                 `json:"type"`
	DisplayName string                 `json:"display_name"`
	Mode        string                 `json:"mode"`
	Enabled     bool                   `json:"enabled"`
	Managed     bool                   `json:"managed"`
	Path        string                 `json:"path"`
	Params      map[string]interface{} `json:"params"`
	HasSchema   bool                   `json:"has_schema"`
	// State is one of listening, exporting, idle, failing, disabled.
	State    string          `json:"state"`
	Reason   string          `json:"reason,omitempty"`
	Activity *outputActivity `json:"activity,omitempty"`
	Readers  []outputReader  `json:"readers,omitempty"`
}

type configuredOutputsResponse struct {
	Outputs []configuredOutput `json:"outputs"`
	Count   int                `json:"count"`
}

// outputWriteRequest is the body of a create or update.
type outputWriteRequest struct {
	Name    string                 `json:"name"`
	Type    string                 `json:"type"`
	Enabled *bool                  `json:"enabled"`
	Params  map[string]interface{} `json:"params"`
}

type outputWriteResponse struct {
	Status  string `json:"status"`
	Path    string `json:"path,omitempty"`
	Applied string `json:"applied,omitempty"`
}

type outputValidateResponse struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
	Field  string   `json:"field,omitempty"`
}

type outputTestResponse struct {
	Valid    bool                  `json:"valid"`
	Steps    []otlp.ConnectionStep `json:"steps"`
	Errors   []string              `json:"errors,omitempty"`
	Duration int64                 `json:"duration_ms"`
}

func (h *HTTPSyncStrategy) handleCatalogOutputs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	configured := map[string]bool{}
	if path := h.agentConfig.GetConfigPath(); path != "" {
		frags, err := configuration.ListStrategyFragments(path)
		if err != nil {
			h.logger.Warn().Err(err).Msg("Listing strategies.d for the outputs catalogue")
		}
		for _, f := range frags {
			configured[f.Name] = true
		}
	}
	entries := make([]outputCatalogEntry, 0, 8)
	for _, o := range outputspec.Registered() {
		entries = append(entries, outputCatalogEntry{Output: o, Configured: configured[o.Type]})
	}
	writeJSON(w, http.StatusOK, outputCatalogResponse{Outputs: entries, SchemaVersion: spec.SchemaVersion, GroupLabels: spec.GroupLabels()})
}

func (h *HTTPSyncStrategy) handleConfiguredOutputs(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	configPath := h.agentConfig.GetConfigPath()
	if configPath == "" {
		writeJSONError(w, http.StatusInternalServerError, "the agent config path is not known to this strategy")
		return
	}
	frags, err := configuration.ListStrategyFragments(configPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	failures := agentstate.GetStrategyFailures()
	out := make([]configuredOutput, 0, len(frags))
	for _, f := range frags {
		out = append(out, h.describeOutput(f, failures))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, configuredOutputsResponse{Outputs: out, Count: len(out)})
}

// describeOutput joins what the file says with what the agent is doing.
func (h *HTTPSyncStrategy) describeOutput(f configuration.StrategyFragment, failures map[string]agentstate.StrategyFailure) configuredOutput {
	entry := configuredOutput{
		Name: f.Name, Type: f.Name, DisplayName: f.Name, Mode: string(outputspec.ModePush),
		Enabled: f.Enabled, Managed: f.Managed, Path: f.Path,
	}
	var secretPaths []string
	if spec, has := outputspec.For(f.Name); has {
		entry.HasSchema = true
		entry.DisplayName = spec.DisplayName
		entry.Mode = string(spec.Mode)
		secretPaths = spec.SecretPaths()
	}
	entry.Params = sanitizeForConsole(f.Params, secretPaths)
	if entry.Params == nil {
		entry.Params = map[string]interface{}{}
	}
	if f.Error != "" {
		entry.State, entry.Reason = "failing", "the file cannot be read: "+f.Error
		return entry
	}
	if !f.Enabled {
		entry.State = "disabled"
		return entry
	}
	if failure, failing := failures[f.Name]; failing {
		entry.State, entry.Reason = "failing", failure.Detail
		if entry.Reason == "" {
			entry.Reason = failure.Reason
		}
		return entry
	}
	if f.Name == "http" {
		entry.State = "listening"
		entry.Readers = h.describeReaders()
		return entry
	}
	// A strategy that exports several signals records each on its own
	// key; the listing shows them as one output: failing when any signal
	// is, with that signal's reason, exporting when one delivered.
	entry.Activity = &outputActivity{}
	var failing []string
	for key, act := range agentstate.GetExportActivities(f.Name) {
		entry.Activity.Successes += act.Successes
		entry.Activity.Failures += act.Failures
		if !act.LastSuccess.IsZero() && (entry.Activity.LastSuccess == nil || act.LastSuccess.After(*entry.Activity.LastSuccess)) {
			t := act.LastSuccess
			entry.Activity.LastSuccess = &t
		}
		if !act.LastFailure.IsZero() && (entry.Activity.LastFailure == nil || act.LastFailure.After(*entry.Activity.LastFailure)) {
			t := act.LastFailure
			entry.Activity.LastFailure = &t
			entry.Activity.LastError = act.LastError
		}
		if !act.LastFailure.IsZero() && act.LastFailure.After(act.LastSuccess) {
			msg := act.LastError
			if i := strings.Index(key, "/"); i >= 0 {
				msg = key[i+1:] + ": " + msg
			}
			failing = append(failing, msg)
		}
	}
	sort.Strings(failing)
	switch {
	case len(failing) > 0:
		entry.State, entry.Reason = "failing", strings.Join(failing, "; ")
	case entry.Activity.LastSuccess != nil:
		entry.State = "exporting"
	default:
		entry.State = "idle"
	}
	return entry
}

// describeReaders lists the endpoint families of the http output with
// the last poller that read each.
func (h *HTTPSyncStrategy) describeReaders() []outputReader {
	activity := GetRequestActivity()
	out := make([]outputReader, 0, 4)
	for _, family := range []string{"prtg", "nagios", "prometheus", "web"} {
		reader := outputReader{Endpoint: family, Enabled: h.configManager.IsEndpointEnabled(family)}
		if a, seen := activity[family]; seen {
			t := a.Last
			reader.Last, reader.From, reader.Total = &t, a.From, a.Total
		}
		out = append(out, reader)
	}
	return out
}

func (h *HTTPSyncStrategy) handleOutputCreate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	req, ok := h.decodeOutputWrite(w, r)
	if !ok {
		return
	}
	if !pinConsolePolicy(w, req.Type, req.Params, nil) {
		return
	}
	spec, ok := h.checkOutputWrite(w, req, nil)
	if !ok {
		return
	}
	if spec.Singleton {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("output %q exists once and is created by the install; edit it instead", req.Type))
		return
	}
	enabled := req.Enabled == nil || *req.Enabled
	path, err := configuration.CreateStrategyFragment(h.agentConfig.GetConfigPath(), req.Type, req.Params, enabled, spec.SecretPaths())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	agentstate.RecordEvent(agentstate.EventInfo, agentstate.EventKindConsole, req.Type, "output created from the console")
	// An output created disabled is written as a .disabled file and the
	// agent leaves it alone; saying otherwise contradicts the row the
	// operator is looking at right under the message.
	applied := fmt.Sprintf("output %q created; the agent starts it on its own", req.Type)
	if !enabled {
		applied = fmt.Sprintf("output %q created, disabled; enable it when you want the agent to start it", req.Type)
	}
	writeJSON(w, http.StatusCreated, outputWriteResponse{Status: "success", Path: path,
		Applied: applied})
}

func (h *HTTPSyncStrategy) handleOutputUpdate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	name := mux.Vars(r)["name"]
	req, ok := h.decodeOutputWrite(w, r)
	if !ok {
		return
	}
	if req.Type != "" && req.Type != name {
		writeJSONError(w, http.StatusBadRequest, "an output is named by its type; it cannot be renamed")
		return
	}
	req.Type = name
	stored, err := configuration.StrategyFragmentParams(h.agentConfig.GetConfigPath(), name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !pinConsolePolicy(w, name, req.Params, stored) {
		return
	}
	if ospec, has := outputspec.For(name); has {
		if err := credentialsStayWithDestination(ospec.Params, ospec.SecretPaths(), stored, req.Params); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	spec, ok := h.checkOutputWrite(w, req, stored)
	if !ok {
		return
	}
	// A body that says nothing about enabled asks for a params-only edit:
	// it must not bring back an output the operator disabled.
	enabled, err := configuration.StrategyFragmentEnabled(h.agentConfig.GetConfigPath(), name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if name == "http" && !enabled {
		writeJSONError(w, http.StatusBadRequest, "the http output serves this console; it cannot be disabled from here")
		return
	}
	path, err := configuration.UpdateStrategyFragment(h.agentConfig.GetConfigPath(), name, req.Params, enabled, spec.SecretPaths())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	what := "updated; the agent restarts it on its own"
	if !enabled {
		what = "disabled; its file is kept as " + path
	}
	agentstate.RecordEvent(agentstate.EventInfo, agentstate.EventKindConsole, name, "output "+strings.SplitN(what, ";", 2)[0]+" from the console")
	writeJSON(w, http.StatusOK, outputWriteResponse{Status: "success", Path: path, Applied: fmt.Sprintf("output %q %s", name, what)})
}

func (h *HTTPSyncStrategy) handleOutputDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	name := mux.Vars(r)["name"]
	if name == "http" {
		writeJSONError(w, http.StatusBadRequest, "the http output serves this console; it cannot be removed from here")
		return
	}
	if h.agentConfig.GetConfigPath() == "" {
		writeJSONError(w, http.StatusInternalServerError, "the agent config path is not known to this strategy")
		return
	}
	path, err := configuration.DeleteStrategyFragment(h.agentConfig.GetConfigPath(), name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	agentstate.RecordEvent(agentstate.EventInfo, agentstate.EventKindConsole, name, "output removed from the console")
	writeJSON(w, http.StatusOK, outputWriteResponse{Status: "success", Path: path,
		Applied: fmt.Sprintf("output %q removed; the agent stops it on its own", name)})
}

func (h *HTTPSyncStrategy) handleOutputValidate(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	var req outputWriteRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Type == "" {
		req.Type = req.Name
	}
	if req.Params == nil {
		req.Params = map[string]interface{}{}
	}
	var stored map[string]interface{}
	if req.Name != "" {
		if p, err := configuration.StrategyFragmentParams(h.agentConfig.GetConfigPath(), req.Name); err == nil {
			stored = p
		}
	}
	var secretPaths []string
	if ospec, has := outputspec.For(req.Type); has {
		secretPaths = ospec.SecretPaths()
	}
	if err := checkOutputParams(req.Type, paramsAsWritten(stored, req.Params, secretPaths)); err != nil {
		writeJSON(w, http.StatusOK, outputValidateResponse{Valid: false, Errors: []string{err.Error()}, Field: guessOutputField(req.Type, err.Error())})
		return
	}
	writeJSON(w, http.StatusOK, outputValidateResponse{Valid: true})
}

// handleOutputTest checks the connection with the values sent, saving
// nothing: the operator sees at which step a dead sink dies.
func (h *HTTPSyncStrategy) handleOutputTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	var req struct {
		outputWriteRequest
		Timeout int `json:"timeout"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Type == "" {
		req.Type = req.Name
	}
	if req.Params == nil {
		req.Params = map[string]interface{}{}
	}
	dropRedactedValues(req.Params)
	// The form never sends a stored secret back; the test of an existing
	// output runs with the references its file holds, resolved the way
	// the strategy resolves them.
	if configPath := h.agentConfig.GetConfigPath(); configPath != "" {
		if existing, err := configuration.StrategyFragmentParams(configPath, req.Type); err == nil && existing != nil {
			var secretPaths []string
			var params []spec.ParamSpec
			if ospec, has := outputspec.For(req.Type); has {
				secretPaths = ospec.SecretPaths()
				params = ospec.Params
			}
			merged, err := withStoredCredentials(params, secretPaths, existing, req.Params)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			req.Params = merged
		}
	}
	configuration.DropNilValues(req.Params)
	start := time.Now()
	timeout := time.Duration(clampConnectivityTimeout(req.Timeout)) * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	steps := RunOutputConnectionTest(ctx, req.Type, req.Params, timeout, h.agentConfig.GetAuthenticationKey(), h.configManager.GetPort())
	resp := outputTestResponse{Valid: true, Steps: steps, Duration: time.Since(start).Milliseconds()}
	for _, s := range steps {
		if !s.Passed {
			resp.Valid = false
			resp.Errors = append(resp.Errors, s.Name+": "+s.Error)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// RunOutputConnectionTest reaches one output the way the console's test
// does, saving and sending nothing, and returns the steps with the one
// that failed. params must already be resolved (substitutions and
// secrets); agentKey feeds the senhub intake check and consolePort the
// answer for the http output. It needs no running agent.
func RunOutputConnectionTest(ctx context.Context, outputType string, params map[string]interface{}, timeout time.Duration, agentKey string, consolePort int) []otlp.ConnectionStep {
	switch outputType {
	case "otlp":
		return otlp.ProbeConnection(ctx, params, guardedDialer(timeout).DialContext)
	case "prtg", "event":
		return probeHTTPTarget(ctx, outputType, params, timeout)
	case "senhub":
		return probeSenhubIntake(ctx, cliArgs.ProductionURL, agentKey, timeout)
	case "zabbix":
		return dialZabbixServers(ctx, params, timeout)
	case "http":
		return []otlp.ConnectionStep{{Name: "listen", Passed: true, Detail: fmt.Sprintf("this console answers on port %d", consolePort)}}
	default:
		return []otlp.ConnectionStep{{Name: "test", Passed: false, Error: fmt.Sprintf("no connection test for output %q", outputType)}}
	}
}

// probeHTTPTarget resolves and reaches the server_url of a push output
// that speaks plain HTTP, without posting anything to it.
func probeHTTPTarget(ctx context.Context, outputType string, params map[string]interface{}, timeout time.Duration) []otlp.ConnectionStep {
	var steps []otlp.ConnectionStep
	run := func(name string, fn func() (string, error)) bool {
		t := time.Now()
		detail, err := fn()
		s := otlp.ConnectionStep{Name: name, Passed: err == nil, Detail: detail, Duration: time.Since(t).Milliseconds()}
		if err != nil {
			s.Error = err.Error()
		}
		steps = append(steps, s)
		return err == nil
	}
	var target string
	if !run("config", func() (string, error) {
		if err := checkOutputParams(outputType, params); err != nil {
			return "", err
		}
		spec, _ := outputspec.For(outputType)
		if spec.TestURLKey == "" {
			return "", fmt.Errorf("output %q declares no address to reach", outputType)
		}
		target, _ = params[spec.TestURLKey].(string)
		// The event strategy posts to server_url + /event/insert: reach
		// that path, not the bare base the operator typed.
		if outputType == "event" && target != "" {
			target = strings.TrimRight(target, "/") + "/event/insert"
		}
		return target, nil
	}) {
		return steps
	}
	run("reach", func() (string, error) {
		method, body := http.MethodHead, io.Reader(nil)
		if outputType == "event" {
			// POST, not HEAD: the event intake answers 404 to HEAD and GET
			// on a route that exists. The empty batch carries no credential
			// and no event.
			method, body = http.MethodPost, strings.NewReader("[]")
		}
		req, err := http.NewRequestWithContext(ctx, method, target, body)
		if err != nil {
			return "", err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := newConnectivityClient(timeout).Do(req)
		if err != nil {
			return "", err
		}
		_ = resp.Body.Close()
		detail := fmt.Sprintf("HTTP %d", resp.StatusCode)
		// A 404 means nothing is served at this address and a 5xx a server
		// in error: neither is an output that works. A 400, 401, 403 or 405
		// still proves the route exists, which is all this step claims.
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode >= 500 {
			return detail, fmt.Errorf("%s answered %s", target, detail)
		}
		return detail, nil
	})
	return steps
}

// probeSenhubIntake tests the SenHub cloud output: the intake address is
// fixed at build time and the credential is the agent key. Any HTTP
// answer used to pass, so a 404 from the intake root read as a working
// output. The intake serves GET /status without authentication and GET
// /configs behind the same X-AGENT-KEY check as POST /metrics; reading
// /configs proves the key is accepted without pushing a data point.
func probeSenhubIntake(ctx context.Context, base, agentKey string, timeout time.Duration) []otlp.ConnectionStep {
	var steps []otlp.ConnectionStep
	run := func(name string, fn func() (string, error)) bool {
		t := time.Now()
		detail, err := fn()
		s := otlp.ConnectionStep{Name: name, Passed: err == nil, Detail: detail, Duration: time.Since(t).Milliseconds()}
		if err != nil {
			s.Error = err.Error()
		}
		steps = append(steps, s)
		return err == nil
	}
	base = strings.TrimRight(base, "/")
	if !run("config", func() (string, error) {
		if base == "" {
			return "", errors.New("this build has no intake address")
		}
		if agentKey == "" {
			return "", errors.New("the SenHub cloud output authenticates with the agent key, and none is configured")
		}
		return base, nil
	}) {
		return steps
	}
	client := newConnectivityClient(timeout)
	get := func(path string, withKey bool) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return 0, err
		}
		if withKey {
			req.Header.Set("X-AGENT-KEY", agentKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	if !run("reach", func() (string, error) {
		code, err := get("/status", false)
		if err != nil {
			return "", err
		}
		if code < 200 || code > 299 {
			return "", fmt.Errorf("%s/status answered HTTP %d: this address does not serve the SenHub intake", base, code)
		}
		return fmt.Sprintf("%s: HTTP %d", base, code), nil
	}) {
		return steps
	}
	run("authenticate", func() (string, error) {
		code, err := get("/configs", true)
		if err != nil {
			return "", err
		}
		switch {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			return "", fmt.Errorf("the intake refused the agent key (HTTP %d): this agent is not registered with SenHub cloud", code)
		case code < 200 || code > 299:
			return "", fmt.Errorf("the intake answered HTTP %d to an authenticated request", code)
		}
		return "agent key accepted", nil
	})
	return steps
}

// dialZabbixServers tests each address the 'server' parameter names
// (several name a proxy group): TCP, then the encryption handshake when
// a PSK or certificate is configured, then an active-checks request for
// the configured host name. A port that merely accepts connections no
// longer passes; the server must answer the Zabbix protocol. An unknown
// host name is a warning, not a failure: it is what a new host looks
// like before autoregistration has run.
func dialZabbixServers(ctx context.Context, params map[string]interface{}, timeout time.Duration) []otlp.ConnectionStep {
	addrs, err := zabbix.ServerAddresses(params)
	if err != nil {
		return []otlp.ConnectionStep{{Name: "config", Error: err.Error()}}
	}
	steps := []otlp.ConnectionStep{{Name: "config", Passed: true, Detail: strings.Join(addrs, ", ")}}
	dialer := guardedDialer(timeout)
	for _, addr := range addrs {
		t := time.Now()
		step := otlp.ConnectionStep{Name: "tcp " + addr}
		conn, dialErr := dialer.DialContext(ctx, "tcp", addr)
		if dialErr == nil {
			_ = conn.Close()
			step.Passed = true
			step.Detail = "connected"
		} else {
			step.Error = dialErr.Error()
		}
		step.Duration = time.Since(t).Milliseconds()
		steps = append(steps, step)
		if !step.Passed {
			continue
		}
		steps = append(steps, zabbixProtocolSteps(ctx, params, addr, dialer.DialContext)...)
	}
	return steps
}

// zabbixProtocolSteps sends the request the agent sends at startup, which
// on a server with an autoregistration action registers the host exactly
// as starting the agent would.
func zabbixProtocolSteps(ctx context.Context, params map[string]interface{}, addr string, dial func(context.Context, string, string) (net.Conn, error)) []otlp.ConnectionStep {
	t := time.Now()
	res, err := zabbix.CheckProtocol(ctx, params, addr, dial)
	if err != nil {
		return []otlp.ConnectionStep{{Name: "protocol " + addr, Error: err.Error(), Duration: time.Since(t).Milliseconds()}}
	}
	var steps []otlp.ConnectionStep
	if res.Encryption != "" {
		step := otlp.ConnectionStep{Name: strings.ToLower(res.Encryption) + " " + addr}
		if res.HandshakeErr != nil {
			step.Error = res.Encryption + " refused or failed: " + res.HandshakeErr.Error()
		} else {
			step.Passed = true
			step.Detail = res.Encryption + " accepted"
		}
		steps = append(steps, step)
		if res.HandshakeErr != nil {
			return steps
		}
	}
	proto := otlp.ConnectionStep{Name: "protocol " + addr, Duration: time.Since(t).Milliseconds()}
	if res.Answered {
		proto.Passed = true
		proto.Detail = "answered the Zabbix protocol; an active checks request was sent, as the agent does at startup, and may trigger autoregistration"
	} else {
		proto.Error = "not a Zabbix server or proxy: " + res.ProtocolErr.Error()
		return append(steps, proto)
	}
	steps = append(steps, proto)

	host := otlp.ConnectionStep{Name: "host " + res.Hostname}
	switch res.Host {
	case zabbix.HostKnown:
		host.Passed = true
		host.Detail = "known to the server"
	case zabbix.HostUnknown:
		host.Passed = true
		host.Warning = "not known yet: " + res.HostInfo + " (autoregistration may create it)"
	default:
		host.Error = res.HostInfo
	}
	return append(steps, host)
}

// guardedDialer dials with the SSRF guard the connectivity client uses.
func guardedDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: connectivityDialControl}
}

func (h *HTTPSyncStrategy) decodeOutputWrite(w http.ResponseWriter, r *http.Request) (outputWriteRequest, bool) {
	var req outputWriteRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return req, false
	}
	if h.agentConfig.GetConfigPath() == "" {
		writeJSONError(w, http.StatusInternalServerError, "the agent config path is not known to this strategy")
		return req, false
	}
	if req.Type == "" {
		req.Type = req.Name
	}
	if req.Params == nil {
		req.Params = map[string]interface{}{}
	}
	dropRedactedValues(req.Params)
	return req, true
}

// checkOutputWrite refuses an unknown type and params the schema or the
// strategy's own parser rejects, before anything is written. stored is
// the fragment as it stands, so a required secret already in the store
// is not reported missing when the form does not resend it.
func (h *HTTPSyncStrategy) checkOutputWrite(w http.ResponseWriter, req outputWriteRequest, stored map[string]interface{}) (outputspec.Output, bool) {
	spec, has := outputspec.For(req.Type)
	if !has {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("output type %q is not in the catalogue of this agent", req.Type))
		return spec, false
	}
	if err := checkOutputParams(req.Type, paramsAsWritten(stored, req.Params, spec.SecretPaths())); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return spec, false
	}
	return spec, true
}

// checkOutputParams applies the schema, then the strategy's parser: the
// same two checks `config check` runs on a file.
func checkOutputParams(outputType string, params map[string]interface{}) error {
	spec, has := outputspec.For(outputType)
	if !has {
		return fmt.Errorf("output type %q is not in the catalogue of this agent", outputType)
	}
	if problems := spec.CheckParams(params); len(problems) > 0 {
		msgs := make([]string, 0, len(problems))
		for _, p := range problems {
			msgs = append(msgs, p.String())
		}
		return errors.New("parameters: " + strings.Join(msgs, "; "))
	}
	if OutputValidator != nil {
		if err := OutputValidator(outputType, params); err != nil {
			return fmt.Errorf("the output refuses this configuration: %w", err)
		}
	}
	return nil
}

// guessOutputField is guessField for an output schema.
func guessOutputField(outputType, message string) string {
	spec, has := outputspec.For(outputType)
	if !has {
		return ""
	}
	return guessFieldIn(spec.DeclaredKeys(), message)
}

func (h *HTTPSyncStrategy) handleInfoEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.authManager.AuthenticateAndExtract(w, r); !ok {
		return
	}
	events := agentstate.GetEvents()
	if events == nil {
		events = []agentstate.Event{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"events": events, "count": len(events)})
}
