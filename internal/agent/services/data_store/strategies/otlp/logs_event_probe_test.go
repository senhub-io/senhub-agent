package otlp

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// Verify that the OTLP pipeline preserves event probe log data without adding host attributes.
func TestLogsPipeline_EventProbeRecordKeepsBodySeverityAndAttributes(t *testing.T) {
	pipe, exp := newTestLogsPipeline(t, 10, 1024, 10*time.Millisecond)
	defer pipe.shutdown(context.Background())

	timestamp := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	pipe.emit(context.Background(), agentstate.LogRecord{
		Timestamp:    timestamp,
		Severity:     agentstate.LogSeverityError,
		SeverityText: "ERR",
		Body:         "database connection failed",
		Attributes: map[string]string{
			"event.host":           "host-a",
			"event.severity":       "ERR",
			"senhub.event.service": "checkout",
		},
		Fields: map[string]any{
			"host":     "host-a",
			"message":  "database connection failed",
			"severity": "ERR",
			"service":  "checkout",
		},
		ProducerProbeName: "event-main",
		ProducerProbeType: "event",
	})

	var records []sdklog.Record
	deadline := time.Now().Add(2 * time.Second)
	for {
		records = exp.snapshot()
		if len(records) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(records) != 1 {
		t.Fatalf("exported record count = %d, want 1", len(records))
	}
	record := records[0]

	if got := record.Body().AsString(); got != "database connection failed" {
		t.Errorf("Body = %q, want database connection failed", got)
	}
	if got := record.Severity(); got != log.SeverityError1 {
		t.Errorf("Severity = %v, want %v", got, log.SeverityError1)
	}
	if got := record.SeverityText(); got != "ERR" {
		t.Errorf("SeverityText = %q, want ERR", got)
	}
	if got := record.Timestamp(); !got.Equal(timestamp) {
		t.Errorf("Timestamp = %v, want %v", got, timestamp)
	}

	attributes := make(map[string]string)
	record.WalkAttributes(func(kv attribute.KeyValue) bool {
		attributes[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	wantAttributes := map[string]string{
		"event.host":           "host-a",
		"event.severity":       "ERR",
		"senhub.event.service": "checkout",
		"senhub.probe.name":    "event-main",
		"senhub.probe.type":    "event",
	}
	for key, want := range wantAttributes {
		if got := attributes[key]; got != want {
			t.Errorf("attribute %q = %q, want %q", key, got, want)
		}
	}
	if value, ok := attributes["host.name"]; ok {
		t.Errorf("unexpected host.name attribute = %q", value)
	}
}
