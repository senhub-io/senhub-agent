package errpt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

func TestLinesOlderThanBookmarkAreNotReemitted(t *testing.T) {
	h := newHarness(t, "end")
	fixture := readSummaryFixture(t)

	olderLine := ""
	for _, line := range fixtureLines(t, fixture) {
		if strings.HasPrefix(line, "DCB47997") {
			olderLine = line
			break
		}
	}
	if olderLine == "" {
		t.Fatal("fixture has no DCB47997 line")
	}

	minute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	h.saveBookmark(bookmark{Minute: minute, Seen: map[string]int{}})

	command := h.commandFor(minute)
	h.runner.outputs[command] = []byte(summaryListing(olderLine))
	h.collect()

	if len(h.published) != 0 {
		t.Fatalf("published %d records, want none", len(h.published))
	}
	if got := h.loadBookmark().Minute; !got.Equal(minute) {
		t.Fatalf("bookmark minute = %v, want %v", got, minute)
	}
}

func TestMalformedLinesAreCountedAndSkipped(t *testing.T) {
	h := newHarness(t, "beginning")
	valid := "E1E2E3E4   1222115926 T S app            APPLICATION WARNING"
	malformedIdentifier := "1234567Z   1222115926 T S app            BAD IDENTIFIER"
	h.runner.outputs["errpt"] = []byte(summaryListing(valid, "malformed", malformedIdentifier))

	points := h.collect()

	if len(h.published) != 1 {
		t.Fatalf("published %d records, want 1", len(h.published))
	}
	if got := attribute(h.published[0], "aix.errpt.identifier"); got != "E1E2E3E4" {
		t.Fatalf("published identifier = %q, want E1E2E3E4", got)
	}
	if got := dataPointValue(points, "senhub.errpt.parse_errors", nil); got != "2" {
		t.Fatalf("parse_errors = %q, want 2", got)
	}
}

func TestFutureLinesAreIgnoredWithoutMovingBookmark(t *testing.T) {
	h := newHarness(t, "end")
	minute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	h.saveBookmark(bookmark{Minute: minute, Seen: map[string]int{}})

	future := "F1E2E3E4   1222123026 P H hdisk9         FUTURE ENTRY"
	command := h.commandFor(minute)
	h.runner.outputs[command] = []byte(summaryListing(future))
	h.collect()

	if len(h.published) != 0 {
		t.Fatalf("published %d records, want none", len(h.published))
	}
	if got := h.loadBookmark().Minute; !got.Equal(minute) {
		t.Fatalf("bookmark minute = %v, want %v", got, minute)
	}
}

func TestClassFilter(t *testing.T) {
	h := newHarness(t, "beginning")
	config := map[string]interface{}{
		"interval":      60,
		"bookmark_path": h.bookmarkPath,
		"start_at":      "beginning",
		"classes":       []string{"S"},
	}
	probe, err := NewErrptProbe(config, logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}))
	if err != nil {
		t.Fatalf("NewErrptProbe: %v", err)
	}
	p, ok := probe.(*Probe)
	if !ok {
		t.Fatalf("NewErrptProbe returned %T, want *Probe", probe)
	}
	p.run = h.runner.Run
	p.goos = "aix"
	p.loc = h.loc
	p.now = func() time.Time { return h.now }
	p.publish = func(record agentstate.LogRecord) {
		h.published = append(h.published, record)
	}
	p.SetName("errpt-test")
	if err := p.OnStart(nil); err != nil {
		t.Fatalf("OnStart: %v", err)
	}
	h.probe = p

	h.runner.outputs["errpt"] = readSummaryFixture(t)
	h.collect()

	if len(h.published) != 1 {
		t.Fatalf("published %d records, want 1", len(h.published))
	}
	if got := attribute(h.published[0], "aix.errpt.identifier"); got != "C1A2B3C4" {
		t.Fatalf("published identifier = %q, want C1A2B3C4", got)
	}
	if got := attribute(h.published[0], "aix.errpt.class"); got != "S" {
		t.Fatalf("published class = %q, want S", got)
	}
}

func TestRunnerErrorIsReturned(t *testing.T) {
	h := newHarness(t, "end")
	runErr := errors.New("runner failed")
	h.runner.errs["errpt"] = runErr

	_, err := h.probe.Collect()
	if err == nil {
		t.Fatal("Collect returned nil error, want runner error")
	}
	if !errors.Is(err, runErr) {
		t.Fatalf("Collect error = %v, want wrapped runner error", err)
	}
}

func TestOnStartRejectsNonAIX(t *testing.T) {
	config := map[string]interface{}{
		"interval":      60,
		"bookmark_path": filepath.Join(t.TempDir(), "bookmark.json"),
		"start_at":      "end",
	}
	probe, err := NewErrptProbe(config, logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}))
	if err != nil {
		t.Fatalf("NewErrptProbe: %v", err)
	}
	p, ok := probe.(*Probe)
	if !ok {
		t.Fatalf("NewErrptProbe returned %T, want *Probe", probe)
	}
	p.SetName("errpt-test")
	p.goos = "linux"

	err = p.OnStart(nil)
	if err == nil {
		t.Fatal("OnStart returned nil error on linux")
	}
	if !strings.Contains(strings.ToUpper(err.Error()), "AIX") {
		t.Fatalf("OnStart error = %q, want it to mention AIX", err)
	}
}

func TestInvalidConfigIsRejected(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value interface{}
	}{
		{name: "start_at", key: "start_at", value: "middle"},
		{name: "classes", key: "classes", value: []string{"X"}},
		{name: "types", key: "types", value: []string{"FOO"}},
		{name: "exclude_identifiers", key: "exclude_identifiers", value: []string{"xyz"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := map[string]interface{}{
				"interval":      60,
				"bookmark_path": filepath.Join(t.TempDir(), "bookmark.json"),
				"start_at":      "end",
			}
			config[tt.key] = tt.value

			_, err := NewErrptProbe(config, logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}))
			if err == nil {
				t.Fatalf("NewErrptProbe accepted %s = %v", tt.key, tt.value)
			}
		})
	}
}

func TestSeverityFor(t *testing.T) {
	tests := []struct {
		word     string
		wantText string
		group    string
	}{
		{word: "PERM", wantText: "Error", group: "error"},
		{word: "PEND", wantText: "Error", group: "error"},
		{word: "TEMP", wantText: "Warn", group: "warn"},
		{word: "PERF", wantText: "Warn", group: "warn"},
		{word: "UNKN", wantText: "Warn", group: "warn"},
		{word: "INFO", wantText: "Info", group: "info"},
		{word: "NOTICE", wantText: "NOTICE", group: "info"},
	}

	severityByGroup := map[string]string{}
	for _, tt := range tests {
		severity, text := severityFor(tt.word)
		if text != tt.word { // the severity text is the errpt type word
			t.Errorf("severityFor(%q) text = %q, want %q", tt.word, text, tt.word)
		}
		gotSeverity := fmt.Sprint(severity)
		if previous, ok := severityByGroup[tt.group]; ok && previous != gotSeverity {
			t.Errorf("severityFor(%q) severity = %s, want %s for %s group", tt.word, gotSeverity, previous, tt.group)
		}
		severityByGroup[tt.group] = gotSeverity
	}

	for group, severity := range severityByGroup {
		for otherGroup, otherSeverity := range severityByGroup {
			if group < otherGroup && severity == otherSeverity {
				t.Errorf("%s and %s groups both use severity %s", group, otherGroup, severity)
			}
		}
	}
}

func TestCorruptBookmarkIsTreatedAsAbsent(t *testing.T) {
	h := newHarness(t, "end")
	if err := os.WriteFile(h.bookmarkPath, []byte("{not valid json"), 0o600); err != nil {
		t.Fatalf("write corrupt bookmark: %v", err)
	}
	if err := h.probe.OnStart(nil); err != nil {
		t.Fatalf("OnStart with corrupt bookmark: %v", err)
	}

	h.runner.outputs["errpt"] = readSummaryFixture(t)
	h.collect()

	if len(h.runner.calls) != 1 || h.runner.calls[0] != "errpt" {
		t.Fatalf("runner calls = %v, want [errpt]", h.runner.calls)
	}
	if len(h.published) != 0 {
		t.Fatalf("published %d records, want none", len(h.published))
	}
}

func TestFutureBookmarkIsTreatedAsAbsent(t *testing.T) {
	h := newHarness(t, "end")
	future := time.Date(2030, 1, 2, 3, 4, 0, 0, h.loc)
	h.saveBookmark(bookmark{Minute: future, Seen: map[string]int{}})

	h.runner.outputs["errpt"] = readSummaryFixture(t)
	h.collect()

	if len(h.runner.calls) != 1 || h.runner.calls[0] != "errpt" {
		t.Fatalf("runner calls = %v, want [errpt]", h.runner.calls)
	}
	if len(h.published) != 0 {
		t.Fatalf("published %d records, want none", len(h.published))
	}
	wantMinute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	if got := h.loadBookmark().Minute; !got.Equal(wantMinute) {
		t.Fatalf("bookmark minute = %v, want %v", got, wantMinute)
	}
}
