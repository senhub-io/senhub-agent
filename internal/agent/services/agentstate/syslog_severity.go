package agentstate

import "strconv"

// The syslog severity ladder, once.
//
// RFC 5424 defines eight severities. The agent needs each of them in
// three vocabularies: the OTel SeverityNumber the log rail carries, the
// RFC 5424 keyword that is both its SeverityText and the name the legacy
// /event/insert payload uses, and the event probe's uppercase spelling. Those three used to live in three separate
// hand-maintained tables — one here, one in the legacy event formatter,
// one in the event probe — and they had already drifted: an unparseable severity
// became "notice" on the legacy rail and Unspecified on the OTel rail,
// so the same record arrived with two different severities depending on
// which sink read it (#294).
//
// One table, three views. A ninth severity is not coming; the cost of
// keeping this in sync was never worth the three copies.

// syslogSeverity is one rung of the ladder.
type syslogSeverity struct {
	// OTel is the SeverityNumber from the OTel logs data model, per the
	// telemetry contract's syslog table: 0-2 FATAL (21), 3 ERROR (17),
	// 4 WARN (13), 5-6 INFO (9), 7 DEBUG (5).
	OTel LogSeverity
	// EventName is the RFC 5424 keyword ("emerg", "err", "warning", …):
	// the legacy /event/insert payload carries it, and it is the OTel
	// SeverityText, the value the source used.
	EventName string
	// EventProbeName is the uppercase name the event probe accepts on
	// its HTTP surface ("EMERG", "ERR", "WARNING", …). It is a distinct
	// spelling of the same rung, not a distinct concept.
	EventProbeName string
}

// syslogSeverities is indexed by the RFC 5424 severity code, 0..7.
var syslogSeverities = [8]syslogSeverity{
	0: {OTel: LogSeverityFatal, EventName: "emerg", EventProbeName: "EMERG"},
	1: {OTel: LogSeverityFatal, EventName: "alert", EventProbeName: "ALERT"},
	2: {OTel: LogSeverityFatal, EventName: "crit", EventProbeName: "CRIT"},
	3: {OTel: LogSeverityError, EventName: "err", EventProbeName: "ERR"},
	4: {OTel: LogSeverityWarn, EventName: "warning", EventProbeName: "WARNING"},
	5: {OTel: LogSeverityInfo, EventName: "notice", EventProbeName: "NOTICE"},
	6: {OTel: LogSeverityInfo, EventName: "info", EventProbeName: "INFO"},
	7: {OTel: LogSeverityDebug, EventName: "debug", EventProbeName: "DEBUG"},
}

// validSyslogCode reports whether pri is one of the eight defined codes.
func validSyslogCode(pri int) bool { return pri >= 0 && pri < len(syslogSeverities) }

// SyslogPriorityToSeverity maps an RFC 5424 severity code to its OTel
// SeverityNumber.
//
// Out-of-range inputs return Unspecified rather than panicking — the
// path has to stay resilient to malformed syslog messages, and
// Unspecified is the honest answer: the agent does not know how severe
// this is, and inventing a level would put a guess in an operator's
// alert rule.
func SyslogPriorityToSeverity(pri int) LogSeverity {
	if !validSyslogCode(pri) {
		return LogSeverityUnspecified
	}
	return syslogSeverities[pri].OTel
}

// SyslogPriorityToText returns the SeverityText for a syslog code: the
// RFC 5424 keyword ("err", "notice"), the value the source used, as the
// telemetry contract asks. Empty string for out-of-range inputs.
func SyslogPriorityToText(pri int) string {
	if !validSyslogCode(pri) {
		return ""
	}
	return syslogSeverities[pri].EventName
}

// SyslogPriorityToEventName returns the lowercase name the legacy
// /event/insert payload carries. Out-of-range inputs return "" — the
// caller decides what an unknown severity means on its own rail rather
// than inheriting a default invented here.
func SyslogPriorityToEventName(pri int) string {
	if !validSyslogCode(pri) {
		return ""
	}
	return syslogSeverities[pri].EventName
}

// EventProbeSeverityToOTel maps a severity name accepted on the event
// probe's HTTP surface ("EMERG", "ERR", …) to its OTel SeverityNumber.
// Reports false for a name that is not one of the eight.
func EventProbeSeverityToOTel(name string) (LogSeverity, bool) {
	for _, s := range syslogSeverities {
		if s.EventProbeName == name {
			return s.OTel, true
		}
	}
	return LogSeverityUnspecified, false
}

// EventProbeSeverityNames returns the eight names the event probe
// accepts, so its validation set is the ladder rather than a second
// list that has to be kept in step with it.
func EventProbeSeverityNames() []string {
	names := make([]string, 0, len(syslogSeverities))
	for _, s := range syslogSeverities {
		names = append(names, s.EventProbeName)
	}
	return names
}

// TransportSeverityAttr keeps the transport's own severity (journald
// PRIORITY, syslog header) when the message's structured level replaced
// it, so a lowered or raised level stays visible.
const TransportSeverityAttr = "senhub.log.transport_severity_number"

// KeepTransportSeverity records transport in attrs when it differs from
// the severity the record carries, and returns the typed form for
// LogRecord.TypedAttributes (nil when they agree).
func KeepTransportSeverity(attrs map[string]string, transport, final LogSeverity) map[string]any {
	if transport == final {
		return nil
	}
	if attrs != nil {
		attrs[TransportSeverityAttr] = strconv.Itoa(int(transport))
	}
	return map[string]any{TransportSeverityAttr: int64(transport)}
}
