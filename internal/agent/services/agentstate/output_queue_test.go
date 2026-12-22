package agentstate

import (
	"testing"
	"time"
)

func TestOutputQueueReaderOwner(t *testing.T) {
	t.Cleanup(ResetOutputQueuesForTest)

	ownerA := new(int)
	ownerB := new(int)
	t0 := time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC)
	t1 := t0.Add(time.Minute)

	SetOutputQueueReader("otlp", ownerA, func() (int, time.Time) {
		return 3, t0
	})

	items, oldest, ok := OutputQueue("otlp")
	if !ok || items != 3 || !oldest.Equal(t0) {
		t.Fatalf("OutputQueue(otlp) = (%d, %v, %v), want (3, %v, true)", items, oldest, ok, t0)
	}

	SetOutputQueueReader("otlp", ownerB, func() (int, time.Time) {
		return 5, t1
	})
	ClearOutputQueueReader("otlp", ownerA)

	items, oldest, ok = OutputQueue("otlp")
	if !ok || items != 5 || !oldest.Equal(t1) {
		t.Fatalf("OutputQueue(otlp) after stale clear = (%d, %v, %v), want (5, %v, true)", items, oldest, ok, t1)
	}

	ClearOutputQueueReader("otlp", ownerB)
	if _, _, ok := OutputQueue("otlp"); ok {
		t.Fatal("OutputQueue(otlp) succeeded after its reader was cleared")
	}
	if _, _, ok := OutputQueue("missing"); ok {
		t.Fatal("OutputQueue(missing) succeeded without a reader")
	}
}

func TestScanOutputQueue(t *testing.T) {
	t.Cleanup(ResetOutputQueuesForTest)

	if _, _, ok := ScanOutputQueue("otlp", nil); ok {
		t.Fatal("ScanOutputQueue succeeded without a registered scanner")
	}

	t0 := time.Date(2025, time.February, 3, 4, 5, 6, 0, time.UTC)
	RegisterQueueScanner("otlp", func(params map[string]any) (int, time.Time, bool) {
		return len(params), t0, true
	})

	items, oldest, ok := ScanOutputQueue("otlp", map[string]any{"a": 1, "b": 2})
	if !ok || items != 2 || !oldest.Equal(t0) {
		t.Fatalf("ScanOutputQueue(otlp) = (%d, %v, %v), want (2, %v, true)", items, oldest, ok, t0)
	}
	if _, _, ok := ScanOutputQueue("http", nil); ok {
		t.Fatal("ScanOutputQueue(http) succeeded without a registered scanner")
	}
}

func TestOutputQueueReaderMayCallBackIntoThePackage(t *testing.T) {
	t.Cleanup(ResetOutputQueuesForTest)

	t0 := time.Date(2025, time.March, 4, 5, 6, 7, 0, time.UTC)
	RegisterQueueScanner("x", func(params map[string]any) (int, time.Time, bool) {
		return 7, t0, true
	})
	SetOutputQueueReader("callback", new(int), func() (int, time.Time) {
		items, oldest, _ := ScanOutputQueue("x", nil)
		return items, oldest
	})

	type result struct {
		items  int
		oldest time.Time
		ok     bool
	}
	done := make(chan result, 1)
	go func() {
		items, oldest, ok := OutputQueue("callback")
		done <- result{items: items, oldest: oldest, ok: ok}
	}()

	select {
	case got := <-done:
		if !got.ok || got.items != 7 || !got.oldest.Equal(t0) {
			t.Fatalf("OutputQueue(callback) = (%d, %v, %v), want (7, %v, true)", got.items, got.oldest, got.ok, t0)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OutputQueue deadlocked when its reader called back into the package")
	}
}
