package filetail

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes/logparse"
	"senhub-agent.go/internal/agent/services/agentstate"
)

func TestFileTail_LineOverCapIsMarkedAndCounted(t *testing.T) {
	records := agentstate.SubscribeLogs(4096)
	defer agentstate.UnsubscribeLogs(records)

	dir := t.TempDir()
	file := filepath.Join(dir, "big.log")
	writeFile(t, file, "")

	p := startFileTail(t, map[string]interface{}{
		"paths":         []interface{}{file},
		"bookmark_path": filepath.Join(dir, "bookmark.json"),
	})
	defer stopFileTail(t, p)

	awaitTailWatching(t, p, file)
	appendLines(t, file, strings.Repeat("x", 1300*1024), "short after")

	const defaultMaxBytesPerLine = 1 << 20
	wantLongBody := strings.Repeat("x", defaultMaxBytesPerLine)
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()

	var longSeen, shortSeen bool
	for !longSeen || !shortSeen {
		select {
		case record, ok := <-records:
			if !ok {
				t.Fatalf("log record channel closed (long seen: %t, short seen: %t)", longSeen, shortSeen)
			}
			if record.Attributes["log.file.path"] != file {
				continue
			}

			switch record.Body {
			case wantLongBody:
				longSeen = true
				if len(record.Body) != defaultMaxBytesPerLine {
					t.Errorf("long record Body length = %d, want DefaultMaxBytesPerLine (%d)", len(record.Body), defaultMaxBytesPerLine)
				}
				if got := record.Attributes["senhub.log.truncated"]; got != "true" {
					t.Errorf("long record senhub.log.truncated attribute = %q, want true", got)
				}
				if got := record.TypedAttributes["senhub.log.truncated"]; got != true {
					t.Errorf("long record typed senhub.log.truncated = %v, want true", got)
				}
			case "short after":
				shortSeen = true
				if got, ok := record.Attributes["senhub.log.truncated"]; ok {
					t.Errorf("short record has senhub.log.truncated attribute %q, want none", got)
				}
				if got, ok := record.TypedAttributes["senhub.log.truncated"]; ok {
					t.Errorf("short record has typed senhub.log.truncated attribute %v, want none", got)
				}
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for log records (long seen: %t, short seen: %t)", longSeen, shortSeen)
		}
	}

	points, err := p.Collect()
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, point := range points {
		if point.Name != "senhub.filetail.records_truncated" {
			continue
		}
		found = true
		if point.Value != 1 {
			t.Errorf("senhub.filetail.records_truncated Value = %v, want 1", point.Value)
		}
	}
	if !found {
		t.Error("Collect did not emit senhub.filetail.records_truncated")
	}
}

func TestFileTail_TruncatedSelfMetricStartsAtZero(t *testing.T) {
	p := newTestFileTailProbe(t)
	points, err := p.Collect()
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	found := false
	for _, point := range points {
		if point.Name != "senhub.filetail.records_truncated" {
			continue
		}
		found = true
		if point.Value != 0 {
			t.Errorf("senhub.filetail.records_truncated Value = %v, want 0", point.Value)
		}
	}
	if !found {
		t.Error("Collect did not emit senhub.filetail.records_truncated")
	}
}

func TestFileTail_CutJSONLineIsCountedEvenWhenSkipped(t *testing.T) {
	p := newTestFileTailProbe(t)
	p.publish(
		ParserConfig{Type: ParserJSON},
		logparse.Record{
			Text:      `{"msg":"` + strings.Repeat("a", 64),
			Truncated: true,
		},
		time.Now(),
		"test",
		"/var/log/app.json",
	)

	if got := p.truncated.Load(); got != 1 {
		t.Fatalf("truncated = %d, want 1", got)
	}
	if got := p.emitted.Load(); got != 0 {
		t.Fatalf("emitted = %d, want 0", got)
	}
}
