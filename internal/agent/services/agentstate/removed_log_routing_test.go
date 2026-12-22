package agentstate

import (
	"testing"
	"time"
)

func TestRemovedOnlyLogStrategiesReachNoOutput(t *testing.T) {
	ch := SubscribeLogsFor("otlp", 4)
	t.Cleanup(func() { UnsubscribeLogs(ch) })

	PublishLog(LogRecord{
		Timestamp:        time.Now(),
		Body:             "x",
		TargetStrategies: []string{"event"},
	})

	select {
	case rec := <-ch:
		t.Fatalf("record targeting only removed output reached otlp subscription: %#v", rec)
	case <-time.After(100 * time.Millisecond):
	}

	PublishLog(LogRecord{
		Timestamp:        time.Now(),
		Body:             "control",
		TargetStrategies: nil,
	})

	select {
	case rec := <-ch:
		if rec.Body != "control" {
			t.Fatalf("control record Body = %q, want %q", rec.Body, "control")
		}
	case <-time.After(time.Second):
		t.Fatal("broadcast control record did not reach otlp subscription")
	}
}
