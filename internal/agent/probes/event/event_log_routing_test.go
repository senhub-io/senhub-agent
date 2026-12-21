package event

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
)

func postOne(t *testing.T, p *EventProbe, message string) {
	t.Helper()

	req := postEventRequest(t, map[string]interface{}{
		"host":     "host-a",
		"message":  message,
		"severity": "ERR",
		"service":  "checkout",
	})
	recorder := httptest.NewRecorder()
	p.handleEvent(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("handleEvent() status = %d, want %d; body: %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
}

func noRecordWithBody(t *testing.T, ch <-chan agentstate.LogRecord, body string, wait time.Duration) {
	t.Helper()

	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		select {
		case record, ok := <-ch:
			if !ok {
				return
			}
			if record.Body == body {
				t.Errorf("received unexpected log record with body %q", body)
			}
		case <-timer.C:
			return
		}
	}
}

// Verify that an unset log_strategies configuration broadcasts each event to every log output.
func TestEventProbeWithoutLogStrategiesReachesEveryLogOutput(t *testing.T) {
	eventCh := agentstate.SubscribeLogsFor("event", 16)
	defer agentstate.UnsubscribeLogs(eventCh)
	otlpCh := agentstate.SubscribeLogsFor("otlp", 16)
	defer agentstate.UnsubscribeLogs(otlpCh)

	p := newEventProbeForTest(t, map[string]interface{}{})
	message := fmt.Sprintf("event-routing-%s-%d", t.Name(), time.Now().UnixNano())
	postOne(t, p, message)

	records := []agentstate.LogRecord{
		receiveLogBody(t, eventCh, message, 2*time.Second),
		receiveLogBody(t, otlpCh, message, 2*time.Second),
	}
	for _, record := range records {
		if len(record.TargetStrategies) != 0 {
			t.Errorf("TargetStrategies = %v, want empty for a broadcast record", record.TargetStrategies)
		}
	}
}

// Verify that explicit event and otlp targets preserve the event payload and exclude other outputs.
func TestEventProbeWithEventAndOTLPReachesBoth(t *testing.T) {
	eventCh := agentstate.SubscribeLogsFor("event", 16)
	defer agentstate.UnsubscribeLogs(eventCh)
	otlpCh := agentstate.SubscribeLogsFor("otlp", 16)
	defer agentstate.UnsubscribeLogs(otlpCh)
	httpCh := agentstate.SubscribeLogsFor("http", 16)
	defer agentstate.UnsubscribeLogs(httpCh)

	p := newEventProbeForTest(t, map[string]interface{}{})
	p.SetLogTargets([]string{"event", "otlp"})
	message := fmt.Sprintf("event-routing-%s-%d", t.Name(), time.Now().UnixNano())
	postOne(t, p, message)

	records := []struct {
		output string
		record agentstate.LogRecord
	}{
		{output: "event", record: receiveLogBody(t, eventCh, message, 2*time.Second)},
		{output: "otlp", record: receiveLogBody(t, otlpCh, message, 2*time.Second)},
	}
	for _, item := range records {
		record := item.record
		if record.Body != message {
			t.Errorf("%s record Body = %q, want %q", item.output, record.Body, message)
		}
		if record.SeverityText != "ERR" {
			t.Errorf("%s record SeverityText = %q, want ERR", item.output, record.SeverityText)
		}
		if record.Severity != agentstate.LogSeverityError {
			t.Errorf("%s record Severity = %v, want %v", item.output, record.Severity, agentstate.LogSeverityError)
		}
		if got := record.Attributes["event.host"]; got != "host-a" {
			t.Errorf("%s record event.host = %q, want host-a", item.output, got)
		}
		if got := record.Attributes["event.severity"]; got != "ERR" {
			t.Errorf("%s record event.severity = %q, want ERR", item.output, got)
		}
		if got := record.Attributes["senhub.event.service"]; got != "checkout" {
			t.Errorf("%s record senhub.event.service = %q, want checkout", item.output, got)
		}
		if record.ProducerProbeType != "event" {
			t.Errorf("%s record ProducerProbeType = %q, want event", item.output, record.ProducerProbeType)
		}
		if got := record.Fields["service"]; got != "checkout" {
			t.Errorf("%s record Fields[service] = %v, want checkout", item.output, got)
		}
	}

	noRecordWithBody(t, httpCh, message, 200*time.Millisecond)
}

// Verify that an event-only target prevents delivery to the OTLP output.
func TestEventProbeWithEventOnlyStaysOffOTLP(t *testing.T) {
	eventCh := agentstate.SubscribeLogsFor("event", 16)
	defer agentstate.UnsubscribeLogs(eventCh)
	otlpCh := agentstate.SubscribeLogsFor("otlp", 16)
	defer agentstate.UnsubscribeLogs(otlpCh)

	p := newEventProbeForTest(t, map[string]interface{}{})
	p.SetLogTargets([]string{"event"})
	message := fmt.Sprintf("event-routing-%s-%d", t.Name(), time.Now().UnixNano())
	postOne(t, p, message)

	receiveLogBody(t, eventCh, message, 2*time.Second)
	noRecordWithBody(t, otlpCh, message, 200*time.Millisecond)
}
