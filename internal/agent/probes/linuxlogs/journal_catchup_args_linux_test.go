//go:build linux

package linuxlogs

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/logger"
)

type catchUpArgsTestBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *catchUpArgsTestBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *catchUpArgsTestBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestCatchUpLogsItsArgsAtDebug(t *testing.T) {
	writeFakeJournalctl(t, "exit 0")

	var buf catchUpArgsTestBuffer
	zl := zerolog.New(&buf).Level(zerolog.DebugLevel)
	log := logger.NewModuleLogger(&zl, "probe.linux_logs.catchup_test")

	cursors := newCursorStore(t.TempDir(), "linux-logs-test")
	var emitted atomic.Uint64
	catchUpFromCursor(
		make(chan struct{}),
		LinuxLogsProbeConfig{Priority: 7},
		log,
		"linux-logs-test",
		nil,
		&emitted,
		cursors,
		"s=7",
	)

	output := buf.String()
	readingIndex := -1
	caughtUpIndex := -1
	var readingEntry map[string]any

	for i, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("failed to parse log line as JSON: %v\nbuffer:\n%s", err, output)
		}

		switch entry["message"] {
		case "Reading the journal from the saved position":
			readingIndex = i
			readingEntry = entry
		case "Journal caught up from the saved position":
			caughtUpIndex = i
		}
	}

	if readingIndex == -1 {
		t.Fatalf("debug log with journalctl args not found\nbuffer:\n%s", output)
	}
	if readingEntry["level"] != "debug" {
		t.Fatalf("journalctl args log level = %v, want debug\nbuffer:\n%s", readingEntry["level"], output)
	}

	args, ok := readingEntry["args"].([]any)
	if !ok {
		t.Fatalf("journalctl args log has no args array\nbuffer:\n%s", output)
	}
	containsArg := func(want string) bool {
		for _, arg := range args {
			if value, ok := arg.(string); ok && value == want {
				return true
			}
		}
		return false
	}
	if !containsArg("--after-cursor=s=7") {
		t.Fatalf("journalctl args do not contain --after-cursor=s=7: %v\nbuffer:\n%s", args, output)
	}
	if containsArg("--follow") {
		t.Fatalf("journalctl args unexpectedly contain --follow: %v\nbuffer:\n%s", args, output)
	}

	if caughtUpIndex == -1 {
		t.Fatalf("journal catch-up success log not found\nbuffer:\n%s", output)
	}
	if readingIndex >= caughtUpIndex {
		t.Fatalf("journalctl args log at line %d is not before success log at line %d\nbuffer:\n%s", readingIndex, caughtUpIndex, output)
	}
}
