package errpt

import (
	"context"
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

type fakeResult struct {
	out []byte
	err error
}

type fakeRunner struct {
	results map[string]fakeResult
	calls   []string
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	result, ok := f.results[line]
	if !ok {
		return nil, fmt.Errorf("unexpected command %q", line)
	}
	return result.out, result.err
}

type testHarness struct {
	probe        *Probe
	runner       *fakeRunner
	records      []agentstate.LogRecord
	bookmarkPath string
	loc          *time.Location
	now          time.Time
}

func newTestHarness(t *testing.T, config map[string]interface{}, result fakeResult) *testHarness {
	t.Helper()

	cfg := make(map[string]interface{}, len(config)+1)
	for key, value := range config {
		cfg[key] = value
	}
	bookmarkPath := filepath.Join(t.TempDir(), "errpt.bookmark.json")
	cfg["bookmark_path"] = bookmarkPath

	constructed, err := NewErrptProbe(cfg, logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}))
	if err != nil {
		t.Fatalf("NewErrptProbe() error = %v", err)
	}
	probe, ok := constructed.(*Probe)
	if !ok {
		t.Fatalf("NewErrptProbe() returned %T, want *Probe", constructed)
	}
	probe.SetName("errpt-test")

	loc := time.FixedZone("CET", 3600)
	h := &testHarness{
		probe: probe,
		runner: &fakeRunner{results: map[string]fakeResult{
			"errpt -a":         result,
			"errpt -a -l 1873": {out: readTestdata(t, "errpt_l_1873.txt")},
			"errpt -a -l 1874": {out: readTestdata(t, "errpt_l_1874.txt")},
		}},
		bookmarkPath: bookmarkPath,
		loc:          loc,
		now:          time.Date(2026, 12, 22, 12, 0, 0, 0, loc),
	}
	probe.run = h.runner.run
	probe.goos = "aix"
	probe.loc = loc
	probe.now = func() time.Time { return h.now }
	probe.publish = func(record agentstate.LogRecord) {
		h.records = append(h.records, record)
	}
	return h
}

func (h *testHarness) start(t *testing.T) {
	t.Helper()
	if err := h.probe.OnStart(nil); err != nil {
		t.Fatalf("OnStart() error = %v", err)
	}
}

func (h *testHarness) setResult(command string, out []byte, err error) {
	h.runner.results[command] = fakeResult{out: out, err: err}
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	return out
}

func readErrptFixture(t *testing.T) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", "errpt_a.txt")) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	return out
}

func requireSequences(t *testing.T, records []agentstate.LogRecord, want ...string) {
	t.Helper()
	if len(records) != len(want) {
		t.Fatalf("published records = %d, want %d", len(records), len(want))
	}
	for i, sequence := range want {
		if got := records[i].Attributes["aix.errpt.sequence"]; got != sequence {
			t.Errorf("record %d sequence = %q, want %q", i, got, sequence)
		}
	}
}

func requireBookmark(t *testing.T, path string, wantSequence uint64) bookmark {
	t.Helper()
	got, ok, err := loadBookmark(path)
	if err != nil {
		t.Fatalf("loadBookmark() error = %v", err)
	}
	if !ok {
		t.Fatal("loadBookmark() found no bookmark")
	}
	if got.LastSequence != wantSequence {
		t.Errorf("bookmark sequence = %d, want %d", got.LastSequence, wantSequence)
	}
	return got
}

func TestCollectStartAtEndInitializesBookmark(t *testing.T) {
	h := newTestHarness(t, nil, fakeResult{out: readErrptFixture(t)})
	h.start(t)

	dps, err := h.probe.Collect()
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(h.records) != 0 {
		t.Fatalf("published records = %d, want 0", len(h.records))
	}
	requireBookmark(t, h.bookmarkPath, 1874)

	if len(h.runner.calls) != 2 || h.runner.calls[1] != "errpt -a -l 1874" {
		t.Fatalf("runner calls = %v, want discovery then verification of 1874", h.runner.calls)
	}
	if h.runner.calls[0] != "errpt -a" {
		t.Errorf("command = %q, want %q", h.runner.calls[0], "errpt -a")
	}

	var recordsEmitted, lastSequence float64
	var haveRecordsEmitted, haveLastSequence bool
	for _, dp := range dps {
		switch dp.Name {
		case "senhub.errpt.records_emitted":
			recordsEmitted = dp.Value
			haveRecordsEmitted = true
		case "senhub.errpt.last_sequence":
			lastSequence = dp.Value
			haveLastSequence = true
		}
	}
	if !haveRecordsEmitted {
		t.Error("senhub.errpt.records_emitted point is missing")
	} else if recordsEmitted != 0 {
		t.Errorf("records_emitted = %v, want 0", recordsEmitted)
	}
	if !haveLastSequence {
		t.Error("senhub.errpt.last_sequence point is missing")
	} else if lastSequence != 1874 {
		t.Errorf("last_sequence = %v, want 1874", lastSequence)
	}
}

func TestCollectStartAtBeginningPublishesInAscendingOrder(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{out: readErrptFixture(t)})
	h.start(t)

	dps, err := h.probe.Collect()
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	requireSequences(t, h.records, "1873", "1874")

	record := h.records[1]
	if record.Severity != agentstate.LogSeverityError {
		t.Errorf("severity = %v, want Error", record.Severity)
	}
	if record.SeverityText != "PERM" {
		t.Errorf("severity text = %q, want PERM", record.SeverityText)
	}
	if record.Body != "DISK OPERATION ERROR" {
		t.Errorf("body = %q, want DISK OPERATION ERROR", record.Body)
	}
	if got := record.Attributes["aix.errpt.label"]; got != "SC_DISK_ERR2" {
		t.Errorf("label = %q, want SC_DISK_ERR2", got)
	}
	if got := record.Attributes["aix.errpt.resource.name"]; got != "hdisk3" {
		t.Errorf("resource name = %q, want hdisk3", got)
	}
	if got := record.Attributes["aix.errpt.sequence"]; got != "1874" {
		t.Errorf("sequence = %q, want 1874", got)
	}

	found := false
	for _, dp := range dps {
		if dp.Name != "senhub.errpt.entries" {
			continue
		}
		var class, typ string
		for _, tag := range dp.Tags {
			switch tag.Key {
			case "errpt_class":
				class = tag.Value
			case "errpt_type":
				typ = tag.Value
			}
		}
		if class == "H" && typ == "PERM" {
			found = true
			if dp.Value != 1 {
				t.Errorf("H/PERM entries = %v, want 1", dp.Value)
			}
		}
	}
	if !found {
		t.Error("H/PERM entries point is missing")
	}
}

func TestCollectWithBookmarkUsesStartAndSkipsOldEntries(t *testing.T) {
	out := readErrptFixture(t)
	h := newTestHarness(t, nil, fakeResult{out: out})
	lastTime := time.Date(2026, 12, 7, 8, 14, 22, 0, h.loc)
	if err := saveBookmark(h.bookmarkPath, bookmark{LastSequence: 1873, LastTime: lastTime}); err != nil {
		t.Fatalf("saveBookmark() error = %v", err)
	}
	h.setResult("errpt -a -s 1207081326", out, nil)
	h.start(t)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	requireSequences(t, h.records, "1874")
	if len(h.runner.calls) != 2 || h.runner.calls[1] != "errpt -a -l 1874" {
		t.Fatalf("runner calls = %v, want discovery then verification of 1874", h.runner.calls)
	}
	if h.runner.calls[0] != "errpt -a -s 1207081326" {
		t.Errorf("command = %q, want %q", h.runner.calls[0], "errpt -a -s 1207081326")
	}
}

func TestCollectDoesNotPublishDuplicates(t *testing.T) {
	out := readErrptFixture(t)
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{out: out})
	h.setResult("errpt -a -s 1222094026", out, nil)
	h.start(t)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("first Collect() error = %v", err)
	}
	requireSequences(t, h.records, "1873", "1874")

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second Collect() error = %v", err)
	}
	requireSequences(t, h.records, "1873", "1874")
}

func TestCollectFilters(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]interface{}
		want   []string
	}{
		{
			name:   "classes are case insensitive",
			config: map[string]interface{}{"classes": []interface{}{"h"}},
			want:   []string{"1874"},
		},
		{
			name:   "types are case insensitive",
			config: map[string]interface{}{"types": []interface{}{"temp"}},
			want:   []string{"1873"},
		},
		{
			name:   "excluded identifiers still advance bookmark",
			config: map[string]interface{}{"exclude_identifiers": []interface{}{"b6267342"}},
			want:   []string{"1873"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := map[string]interface{}{"start_at": "beginning"}
			for key, value := range tt.config {
				cfg[key] = value
			}
			h := newTestHarness(t, cfg, fakeResult{out: readErrptFixture(t)})
			h.start(t)

			if _, err := h.probe.Collect(); err != nil {
				t.Fatalf("Collect() error = %v", err)
			}
			requireSequences(t, h.records, tt.want...)
			requireBookmark(t, h.bookmarkPath, 1874)
		})
	}
}

func TestCollectHandlesRecreatedErrorLog(t *testing.T) {
	out := readErrptFixture(t)
	h := newTestHarness(t, nil, fakeResult{out: out})
	lastTime := time.Date(2026, 12, 1, 0, 0, 0, 0, h.loc)
	if err := saveBookmark(h.bookmarkPath, bookmark{LastSequence: 5000, LastTime: lastTime}); err != nil {
		t.Fatalf("saveBookmark() error = %v", err)
	}
	h.setResult("errpt -a -s 1130235926", out, nil)
	h.setResult("errpt -a -l 5000", nil, nil)
	h.start(t)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	requireSequences(t, h.records, "1873", "1874")
}

func TestCollectReturnsRunnerError(t *testing.T) {
	runnerErr := errors.New("runner failed")
	h := newTestHarness(t, nil, fakeResult{err: runnerErr})
	h.start(t)

	dps, err := h.probe.Collect()
	if err == nil {
		t.Fatal("Collect() error = nil, want runner error")
	}
	if !errors.Is(err, runnerErr) {
		t.Errorf("Collect() error = %v, want wrapped runner error", err)
	}
	if len(dps) != 0 {
		t.Errorf("datapoints = %d, want 0", len(dps))
	}
	if len(h.records) != 0 {
		t.Errorf("published records = %d, want 0", len(h.records))
	}
}

func TestOnStartRefusesNonAIX(t *testing.T) {
	h := newTestHarness(t, nil, fakeResult{})
	h.probe.goos = "linux"

	err := h.probe.OnStart(nil)
	if err == nil {
		t.Fatal("OnStart() error = nil, want non-AIX error")
	}
	if !strings.Contains(err.Error(), "AIX") {
		t.Errorf("OnStart() error = %q, want it to mention AIX", err)
	}
}

func TestNewErrptProbeRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		config map[string]interface{}
	}{
		{name: "start_at", config: map[string]interface{}{"start_at": "middle"}},
		{name: "classes", config: map[string]interface{}{"classes": []interface{}{"X"}}},
		{name: "types", config: map[string]interface{}{"types": []interface{}{"FOO"}}},
		{name: "exclude_identifiers", config: map[string]interface{}{"exclude_identifiers": []interface{}{"xyz"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewErrptProbe(tt.config, logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}))
			if err == nil {
				t.Fatal("NewErrptProbe() error = nil, want configuration error")
			}
		})
	}
}

func TestSeverityFor(t *testing.T) {
	tests := []struct {
		typ          string
		wantSeverity agentstate.LogSeverity
		wantText     string
	}{
		{typ: "PERM", wantSeverity: agentstate.LogSeverityError, wantText: "PERM"},
		{typ: "PEND", wantSeverity: agentstate.LogSeverityError, wantText: "PEND"},
		{typ: "TEMP", wantSeverity: agentstate.LogSeverityWarn, wantText: "TEMP"},
		{typ: "PERF", wantSeverity: agentstate.LogSeverityWarn, wantText: "PERF"},
		{typ: "UNKN", wantSeverity: agentstate.LogSeverityWarn, wantText: "UNKN"},
		{typ: "INFO", wantSeverity: agentstate.LogSeverityInfo, wantText: "INFO"},
	}

	for _, tt := range tests {
		t.Run(tt.typ, func(t *testing.T) {
			severity, text := severityFor(tt.typ)
			if severity != tt.wantSeverity {
				t.Errorf("severity = %v, want %v", severity, tt.wantSeverity)
			}
			if text != tt.wantText {
				t.Errorf("severity text = %q, want %q", text, tt.wantText)
			}
		})
	}
}

func TestCorruptBookmarkIsTreatedAsAbsent(t *testing.T) {
	h := newTestHarness(t, nil, fakeResult{out: readErrptFixture(t)})
	if err := os.WriteFile(h.bookmarkPath, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	h.start(t)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(h.records) != 0 {
		t.Errorf("published records = %d, want 0", len(h.records))
	}
	requireBookmark(t, h.bookmarkPath, 1874)
	if len(h.runner.calls) != 2 || h.runner.calls[0] != "errpt -a" || h.runner.calls[1] != "errpt -a -l 1874" {
		t.Errorf("runner calls = %v, want [errpt -a, errpt -a -l 1874]", h.runner.calls)
	}
}
