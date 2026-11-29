package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"senhub-agent.go/internal/agent/services/extension"
)

// probeFields is the part of a probe a lock can cover. Interval lives in
// Params under "interval", as the console writes it. Kept names the
// params the write keeps from the stored file when the body leaves them
// out (the stored secrets).
type probeFields struct {
	Type    string
	Enabled *bool
	Params  map[string]interface{}
	Kept    map[string]bool
}

// lockedProbeChange returns the JSON pointer of the first field the write
// changes although the fleet server set it and left it closed, or "" when
// the write may proceed. It judges the configuration the write leaves in
// the file: a locked param the body leaves out is removed, unless the
// writer keeps it, and that is a change too. The type of a managed probe
// is always locked. Re-saving a form unchanged passes.
func lockedProbeChange(name string, mf extension.ManagedFields, cur, next probeFields) string {
	base := "/managed_probes/" + escapeJSONPointerToken(name)
	if next.Type != "" && cur.Type != "" && next.Type != cur.Type {
		return base + "/type"
	}
	if mf.Locked("enabled") && next.Enabled != nil &&
		(cur.Enabled == nil || *cur.Enabled != *next.Enabled) {
		return base + "/enabled"
	}
	if mf.Locked("interval") && paramChanged("interval", cur, next) {
		return base + "/interval"
	}
	var keys []string
	for _, f := range mf.Set {
		if k, ok := strings.CutPrefix(f, "params."); ok && mf.Locked(f) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if paramChanged(k, cur, next) {
			return base + "/params/" + escapeJSONPointerToken(k)
		}
	}
	return ""
}

// paramChanged reports whether the write changes param k: a different
// value, or a value it drops without the writer keeping it.
func paramChanged(k string, cur, next probeFields) bool {
	nv, inNext := next.Params[k]
	cv, inCur := cur.Params[k]
	if !inNext {
		return inCur && !next.Kept[k]
	}
	if !inCur {
		return true
	}
	return !valuesEqual(withKeptNested(k, nv, cv, next.Kept), cv)
}

// withKeptNested copies into a block the nested values the writer keeps
// from the stored file (a secret at "<k>.<path>"), so a block resent
// without its stored secret compares equal to the stored one.
func withKeptNested(k string, next, cur interface{}, kept map[string]bool) interface{} {
	nm, ok := next.(map[string]interface{})
	if !ok {
		return next
	}
	cm, _ := cur.(map[string]interface{})
	out := make(map[string]interface{}, len(nm))
	for key, v := range nm {
		out[key] = withKeptNested(k+"."+key, v, cm[key], kept)
	}
	for key, v := range cm {
		if _, has := out[key]; !has && kept[k+"."+key] {
			out[key] = v
		}
	}
	return out
}

// valuesEqual compares two param values, treating integers and floats of
// the same value as equal.
func valuesEqual(a, b interface{}) bool {
	return reflect.DeepEqual(normalizeValue(a), normalizeValue(b))
}

// normalizeValue normalizes numbers at any depth, so a block decoded from
// JSON (float64) equals the same block read from YAML (int).
func normalizeValue(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, x := range t {
			out[k] = normalizeValue(x)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(t))
		for i, x := range t {
			out[i] = normalizeValue(x)
		}
		return out
	}
	return normalizeNumber(v)
}

// normalizeNumber turns integer values into float64 so that int, int64
// and float64 of the same value compare equal.
func normalizeNumber(v interface{}) interface{} {
	switch n := v.(type) {
	case int:
		return float64(n)
	case int8:
		return float64(n)
	case int16:
		return float64(n)
	case int32:
		return float64(n)
	case int64:
		return float64(n)
	case uint:
		return float64(n)
	case uint8:
		return float64(n)
	case uint16:
		return float64(n)
	case uint32:
		return float64(n)
	case uint64:
		return float64(n)
	default:
		return v
	}
}

// escapeJSONPointerToken escapes a token of a JSON pointer per RFC 6901.
func escapeJSONPointerToken(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '~':
			out = append(out, '~', '0')
		case '/':
			out = append(out, '~', '1')
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}

// managedProbeError is the 409 body of a refused write.
type managedProbeError struct {
	Error string `json:"error"`
	Code  string `json:"code"` // "managed_field_locked"
	Path  string `json:"path"`
}

// writeManagedFieldLocked answers 409 with the code and the path.
func writeManagedFieldLocked(w http.ResponseWriter, path string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(managedProbeError{
		Error: "this field is set by the fleet server and not open to local settings",
		Code:  "managed_field_locked",
		Path:  path,
	})
}

var _ = fmt.Sprintf // keep fmt available for future diagnostics
