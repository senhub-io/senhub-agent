package conformance

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Violation is one broken rule, named as in the suite's README.
type Violation struct {
	Rule   string
	Detail string
}

func (v Violation) String() string { return v.Rule + ": " + v.Detail }

var (
	uuidLike       = regexp.MustCompile(`^(?i)[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`)
	uuidNormative  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	scopeName      = regexp.MustCompile(`^senhub\.probe\.[a-z0-9_]+$`)
	logfmtLevel    = regexp.MustCompile(`(?:^|\s)(?:level|lvl|severity)=("[^"]*"|\S+)`)
	logfmtLeading  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]*=`)
	klogLeading    = regexp.MustCompile(`^[IWEF][0-9]{4} [0-9]{1,2}:[0-9]{2}:[0-9]{2}`)
	syslogPRI      = regexp.MustCompile(`^<[0-9]{1,3}>`)
	forbiddenNames = map[string]bool{
		"host": true, "hostname": true, "os": true, "platform": true,
		"instance": true, "peer.host.name": true, "device.address": true,
		"probe_name": true, "probe_type": true,
	}
)

// semconvNamespaces is the frozen list of top-level namespaces of the
// OpenTelemetry semantic conventions v1.45.0 registry. A point attribute
// outside them and not prefixed senhub. is invented (rule T6). Checked at
// namespace level: an attribute in a registered namespace passes.
var semconvNamespaces = map[string]bool{
	"android": true, "app": true, "artifact": true, "aspnetcore": true, "aws": true,
	"az": true, "azure": true, "browser": true, "cassandra": true, "cicd": true,
	"client": true, "cloud": true, "cloudevents": true, "cloudfoundry": true,
	"code": true, "container": true, "cpu": true, "cpython": true, "db": true,
	"deployment": true, "destination": true, "device": true, "disk": true,
	"dns": true, "dotnet": true, "elasticsearch": true, "enduser": true,
	"error": true, "event": true, "exception": true, "faas": true,
	"feature_flag": true, "file": true, "gcp": true, "gen_ai": true, "geo": true,
	"go": true, "graphql": true, "heroku": true, "host": true, "http": true,
	"hw": true, "ios": true, "jsonrpc": true, "jvm": true, "k8s": true,
	"kestrel": true, "linux": true, "log": true, "mainframe": true, "mcp": true,
	"message": true, "messaging": true, "network": true, "nfs": true,
	"nodejs": true, "oci": true, "onc_rpc": true, "openai": true,
	"openshift": true, "opentracing": true, "os": true, "otel": true,
	"peer": true, "pprof": true, "process": true, "profile": true, "rpc": true,
	"security_rule": true, "server": true, "service": true, "session": true,
	"signalr": true, "source": true, "system": true, "telemetry": true,
	"test": true, "thread": true, "tls": true, "url": true, "user": true,
	"user_agent": true, "v8js": true, "vcs": true, "webengine": true, "zos": true,
}

// Check returns every rule out reaches. inputLog is the raw line a log
// record came from, when the case gives it.
func Check(out Output, inputLog string) []Violation {
	var vs []Violation
	add := func(rule, format string, args ...any) {
		vs = append(vs, Violation{Rule: rule, Detail: fmt.Sprintf(format, args...)})
	}

	remoteSyslog := out.Scope != nil && out.Scope.Name == "senhub.probe.syslog" && out.Log != nil

	if out.Resource != nil {
		hostID, hasHostID := stringValue(out.Resource["host.id"])
		if hasHostID && uuidLike.MatchString(hostID) && !uuidNormative.MatchString(hostID) {
			add("identity", "host.id %q is not a lowercase hyphenated UUID", hostID)
		}
		for _, k := range []string{"service.name", "service.instance.id", "host.name"} {
			if v, ok := stringValue(out.Resource[k]); !ok || v == "" {
				add("identity", "resource has no %s", k)
			}
		}
		switch {
		case remoteSyslog && hasHostID:
			add("remote-syslog", "host.id %q on a syslog sender's resource", hostID)
		case !remoteSyslog && !hasHostID:
			add("identity", "resource has no host.id")
		}
		if sn, _ := stringValue(out.Resource["service.name"]); strings.Contains(strings.ToLower(sn), "unknown") {
			add("service-name", "service.name %q", sn)
		}
		for _, k := range sortedKeys(out.Resource) {
			if underscoreForDot(k) {
				add("naming", "resource attribute %q uses an underscore for a dot", k)
			}
		}
	}

	if out.Scope != nil && (!scopeName.MatchString(out.Scope.Name) || out.Scope.Version == "") {
		add("identity", "scope %q version %q", out.Scope.Name, out.Scope.Version)
	}

	for _, p := range out.Points {
		_, overflow := p.Attributes["otel.metric.overflow"]
		if v, _ := stringValue(p.Attributes["senhub.probe.name"]); v == "" && !overflow {
			add("identity", "%s: point has no senhub.probe.name", p.Metric)
		}
		if raw, ok := p.Attributes["otel.metric.overflow"]; ok {
			if b, isBool := raw.(bool); !isBool || !b {
				add("cardinality", "%s: otel.metric.overflow is %v, not the boolean true", p.Metric, raw)
			}
			if len(p.Attributes) > 1 {
				add("cardinality", "%s: overflow series carries other attributes", p.Metric)
			}
		}
		for _, k := range sortedKeys(p.Attributes) {
			switch {
			case k == "otel.metric.overflow":
			case forbiddenNames[k]:
				add("forbidden", "%s: point attribute %q", p.Metric, k)
			case strings.HasPrefix(k, "host.") || strings.HasPrefix(k, "service."):
				add("forbidden", "%s: identity attribute %q on a point", p.Metric, k)
			case underscoreForDot(k):
				add("naming", "%s: point attribute %q uses an underscore for a dot", p.Metric, k)
			case !registered(k):
				add("forbidden", "%s: attribute %q is outside the conventions and not prefixed senhub.", p.Metric, k)
			}
		}
	}

	if out.Log != nil && inputLog != "" && !hasStructuredLevel(inputLog) {
		if n := intValue(out.Log["severity_number"]); n != 0 {
			add("log-severity", "severity_number %d guessed from free text %q", n, inputLog)
		}
	}
	return vs
}

func registered(attr string) bool {
	if strings.HasPrefix(attr, "senhub.") {
		return true
	}
	ns, _, dotted := strings.Cut(attr, ".")
	return dotted && semconvNamespaces[ns]
}

// underscoreForDot reports a name written with underscores where the
// conventions use dots: host_name for host.name.
func underscoreForDot(name string) bool {
	if strings.Contains(name, ".") || !strings.Contains(name, "_") || semconvNamespaces[name] {
		return false
	}
	for ns := range semconvNamespaces {
		if strings.HasPrefix(name, ns+"_") {
			return true
		}
	}
	return false
}

// hasStructuredLevel reports whether a raw line states a level in a
// structured form: a syslog PRI header, a JSON object with a level field,
// a logfmt line with a level key, or a klog prefix.
func hasStructuredLevel(line string) bool {
	t := strings.TrimSpace(line)
	if syslogPRI.MatchString(t) {
		return true
	}
	if strings.HasPrefix(t, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(t), &obj) != nil {
			return false
		}
		for _, k := range []string{"level", "severity", "lvl"} {
			if _, ok := obj[k]; ok {
				return true
			}
		}
		return false
	}
	if klogLeading.MatchString(t) {
		return true
	}
	return logfmtLeading.MatchString(t) && logfmtLevel.MatchString(t)
}

func stringValue(v any) (string, bool) {
	if v == nil {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	return fmt.Sprint(v), true
}

func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	}
	return 0
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
