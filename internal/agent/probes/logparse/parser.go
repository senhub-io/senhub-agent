package logparse

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// commonTimestampLayouts is the fallback set tried (in order) when a
// parser declares a TimestampField but no explicit TimestampFormat.
var commonTimestampLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.000",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	time.RFC1123Z,
	time.RFC1123,
}

// severityFromText maps a free-form level token (case-insensitive) to
// an OTel severity number + canonical text. Unknown tokens yield
// (Unspecified, "") so the caller can leave severity empty.
func severityFromText(level string) (agentstate.LogSeverity, string) {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "TRACE", "TRC":
		return agentstate.LogSeverityTrace, "TRACE"
	case "DEBUG", "DBG":
		return agentstate.LogSeverityDebug, "DEBUG"
	case "INFO", "INFORMATION", "NOTICE", "NOTE", "SYSTEM", "INF":
		return agentstate.LogSeverityInfo, "INFO"
	case "WARN", "WARNING", "WRN":
		return agentstate.LogSeverityWarn, "WARN"
	case "ERROR", "ERR":
		return agentstate.LogSeverityError, "ERROR"
	case "FATAL", "CRITICAL", "CRIT", "CRT", "FTL", "EMERG", "PANIC":
		return agentstate.LogSeverityFatal, "FATAL"
	default:
		return agentstate.LogSeverityUnspecified, ""
	}
}

// ParseLine turns one assembled logical line into a LogRecord according
// to the parser config. readTime is the wall-clock instant the line was
// read; it is used as the record timestamp unless the parser extracts
// one from the content. probeName / probeType identify the producer.
//
// Returns ok=false only for the JSON parser on a line that is not a
// JSON object — such a line is malformed for a declared jsonl source
// and the caller logs+skips it. Every other parser always produces a
// record (raw is the universal fallback).
func ParseLine(pc ParserConfig, line string, readTime time.Time, probeName, probeType string) (agentstate.LogRecord, bool) {
	rec := agentstate.LogRecord{
		Timestamp:         readTime,
		Severity:          agentstate.LogSeverityUnspecified,
		Body:              line,
		Attributes:        map[string]string{},
		ProducerProbeName: probeName,
		ProducerProbeType: probeType,
	}

	switch pc.Type {
	case ParserRegex:
		applyRegex(pc, line, &rec)
	case ParserJSON:
		if !applyJSON(pc, line, &rec) {
			return rec, false
		}
	case ParserLogfmt:
		applyLogfmt(pc, line, &rec)
	case ParserRaw:
		// body already set
	}
	if rec.Severity == agentstate.LogSeverityUnspecified && rec.SeverityText == "" {
		rec.Severity, rec.SeverityText = SniffSeverity(line)
	}

	return rec, true
}

const sniffHead = 160

var klogLevels = map[string]string{"I": "INFO", "W": "WARN", "E": "ERROR", "F": "FATAL"}

// severityOf maps a structured level value to its OTel number: the short
// table first, then the wider spellings (java.util.logging, PostgreSQL,
// numeric Bunyan/Pino levels).
func severityOf(level string) agentstate.LogSeverity {
	if sev, _ := severityFromText(level); sev != agentstate.LogSeverityUnspecified {
		return sev
	}
	return agentstate.SeverityFromText(level)
}

func applyRegex(pc ParserConfig, line string, rec *agentstate.LogRecord) {
	if pc.compiled == nil {
		return
	}
	m := pc.compiled.FindStringSubmatch(line)
	if m == nil {
		// No match: keep the raw line as body, no structured attrs.
		return
	}
	names := pc.compiled.SubexpNames()
	fields := map[string]string{}
	for i, name := range names {
		if i == 0 || name == "" || i >= len(m) {
			continue
		}
		fields[name] = m[i]
	}
	liftFields(pc, fields, rec)
}

func applyJSON(pc ParserConfig, line string, rec *agentstate.LogRecord) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || trimmed[0] != '{' {
		return false
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return false
	}
	fields := make(map[string]string, len(obj))
	for k, v := range obj {
		fields[k] = stringifyJSONValue(v)
	}
	liftFields(pc, fields, rec)
	return true
}

func applyLogfmt(pc ParserConfig, line string, rec *agentstate.LogRecord) {
	fields := parseLogfmt(line)
	if len(fields) == 0 {
		return
	}
	liftFields(pc, fields, rec)
}

// liftFields applies the common post-parse mapping shared by all
// structured parsers: every field becomes an attribute, a "message"/
// "msg"/"body" field promotes to the record body, a "level"/"severity"
// field sets the severity, and the configured timestamp field (if any
// and parseable) overrides the record timestamp.
func liftFields(pc ParserConfig, fields map[string]string, rec *agentstate.LogRecord) {
	for k, v := range fields {
		rec.Attributes[k] = v
	}

	if body, ok := firstNonEmpty(fields, "message", "msg", "body"); ok {
		rec.Body = body
	}
	if lvl, ok := firstNonEmpty(fields, "level", "severity", "lvl"); ok {
		rec.Severity = severityOf(lvl)
		rec.SeverityText = strings.TrimSpace(lvl)
	}

	if pc.TimestampField != "" {
		if raw, ok := fields[pc.TimestampField]; ok && raw != "" {
			if ts, ok := parseTimestamp(raw, pc.TimestampFormat); ok {
				rec.Timestamp = ts
			}
		}
	}
}

// parseTimestamp parses raw using the explicit layout when provided,
// otherwise it tries a unix-epoch interpretation and then the common
// layout set. Returns ok=false when nothing parses.
func parseTimestamp(raw, layout string) (time.Time, bool) {
	if layout != "" {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
		return time.Time{}, false
	}
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		// Heuristic: ms vs s by magnitude (> ~ year 2286 in seconds).
		if i > 1e12 {
			return time.UnixMilli(i), true
		}
		return time.Unix(i, 0), true
	}
	for _, l := range commonTimestampLayouts {
		if t, err := time.Parse(l, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func firstNonEmpty(m map[string]string, keys ...string) (string, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != "" {
			return v, true
		}
	}
	return "", false
}

func stringifyJSONValue(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		// json numbers decode to float64; render integers without a
		// trailing ".0" for clean attribute values.
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case nil:
		return ""
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprintf("%v", t)
		}
		return string(b)
	}
}

// parseLogfmt parses a single logfmt line into a flat map. It handles
// bare keys (treated as key=""), unquoted values, and double-quoted
// values with standard escapes. Malformed fragments are skipped rather
// than failing the whole line.
func parseLogfmt(line string) map[string]string {
	out := map[string]string{}
	i := 0
	n := len(line)
	for i < n {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		keyStart := i
		for i < n && line[i] != '=' && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		key := line[keyStart:i]
		if key == "" {
			i++
			continue
		}
		if i >= n || line[i] != '=' {
			out[key] = ""
			continue
		}
		i++ // skip '='
		if i < n && line[i] == '"' {
			i++
			var sb strings.Builder
			for i < n && line[i] != '"' {
				if line[i] == '\\' && i+1 < n {
					i++
					switch line[i] {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						sb.WriteByte(line[i])
					}
				} else {
					sb.WriteByte(line[i])
				}
				i++
			}
			if i < n {
				i++ // closing quote
			}
			out[key] = sb.String()
		} else {
			valStart := i
			for i < n && line[i] != ' ' && line[i] != '\t' {
				i++
			}
			out[key] = line[valStart:i]
		}
	}
	return out
}

// MessageLevel reports the level a log message states when the whole
// message is a structured record: a JSON object, a logfmt line whose first
// token is a key=value pair, or a klog line. A source that also carries a
// transport priority (journald PRIORITY, the syslog header) lets this level
// win when it is known: the application said what it meant, the transport
// only relayed it (telemetry contract, rule LOG-010).
//
// The whole-message requirement keeps a free-text message from choosing
// its own severity: "Failed password for level=info from …" starts with
// prose, so a user-controlled fragment cannot lower an authentication
// failure. ok is false when the message is not structured or states no
// known level.
func MessageLevel(body string) (agentstate.LogSeverity, string, bool) {
	level, ok := structuredLevel(strings.TrimSpace(body))
	if !ok {
		return agentstate.LogSeverityUnspecified, "", false
	}
	sev := severityOf(level)
	return sev, strings.TrimSpace(level), sev != agentstate.LogSeverityUnspecified
}

// SniffSeverity reads the level a line states in a structured field when
// no configured parser set one. Only the klog prefix is looked up within
// the first sniffHead bytes; JSON and logfmt are decided on the whole
// line by structuredLevel. The returned text is the value the source
// wrote (the klog letter for a klog line); the number is Unspecified when
// that value is not a known level.
func SniffSeverity(line string) (agentstate.LogSeverity, string) {
	head := line
	if len(head) > sniffHead {
		head = head[:sniffHead]
	}
	if klogLead.MatchString(head) {
		sev, _ := severityFromText(klogLevels[head[:1]])
		return sev, head[:1]
	}
	v, ok := structuredLevel(line)
	if !ok {
		return agentstate.LogSeverityUnspecified, ""
	}
	return severityOf(v), strings.TrimSpace(v)
}

// structuredLevel decodes the whole message and reads only its top-level
// level field, so a level-looking fragment inside a quoted value is never
// taken for the record's level.
func structuredLevel(t string) (string, bool) {
	switch {
	case strings.HasPrefix(t, "{"):
		var obj map[string]interface{}
		if json.Unmarshal([]byte(t), &obj) != nil {
			return "", false
		}
		fields := make(map[string]string, 3)
		for _, k := range []string{"level", "severity", "lvl"} {
			if v, ok := obj[k]; ok {
				fields[k] = stringifyJSONValue(v)
			}
		}
		return firstNonEmpty(fields, "level", "severity", "lvl")
	case klogLead.MatchString(t):
		return klogLevels[t[:1]], true
	case logfmtLead.MatchString(t):
		// Strict logfmt only: a bare word means prose slipped in unquoted
		// ("msg=Failed password for level=info"), and a second level key
		// means one of them came from a value. An empty value (msg="" or
		// err=) is a legitimate field, not prose.
		if logfmtHasBareWord(t) || len(logfmtLevelKey.FindAllStringIndex(t, -1)) != 1 {
			return "", false
		}
		fields := map[string]string{}
		levels := 0
		for k, v := range parseLogfmt(t) {
			switch k = strings.ToLower(k); k {
			case "level", "severity", "lvl":
				fields[k] = v
				levels++
			}
		}
		if levels != 1 {
			return "", false
		}
		return firstNonEmpty(fields, "level", "severity", "lvl")
	default:
		return "", false
	}
}

// logfmtHasBareWord reports whether the line contains a token without
// '=', walking quoted values (and the \" escape inside them) as single
// tokens.
func logfmtHasBareWord(line string) bool {
	i, n := 0, len(line)
	for i < n {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		for i < n && line[i] != '=' && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		if i >= n || line[i] != '=' {
			return true
		}
		i++
		if i < n && line[i] == '"' {
			i++
			for i < n && line[i] != '"' {
				if line[i] == '\\' && i+1 < n {
					i++
				}
				i++
			}
			i++
			continue
		}
		for i < n && line[i] != ' ' && line[i] != '\t' {
			i++
		}
	}
	return false
}

var (
	logfmtLead     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]*=`)
	logfmtLevelKey = regexp.MustCompile(`(?i)(?:^|\s)(?:level|lvl|severity)=`)
	klogLead       = regexp.MustCompile(`^[IWEF][0-9]{4} [0-9]{1,2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?\s+[0-9]+ [^ :\]]+:[0-9]+\] `)
)
