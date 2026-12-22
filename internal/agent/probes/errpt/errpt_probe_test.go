package errpt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
)

const summaryHeader = "IDENTIFIER TIMESTAMP  T C RESOURCE_NAME  DESCRIPTION"

type fakeRunner struct {
	mu      sync.Mutex
	calls   []string
	outputs map[string][]byte
	errs    map[string]error
}

func (r *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	command := strings.Join(append([]string{name}, args...), " ")

	r.mu.Lock()
	r.calls = append(r.calls, command)
	err := r.errs[command]
	output, ok := r.outputs[command]
	r.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("unknown command %q", command)
	}
	return append([]byte(nil), output...), nil
}

type harness struct {
	t            *testing.T
	probe        *Probe
	runner       *fakeRunner
	published    []agentstate.LogRecord
	loc          *time.Location
	now          time.Time
	bookmarkPath string
}

func newHarness(t *testing.T, startAt string) *harness {
	t.Helper()

	dir := t.TempDir()
	h := &harness{
		t:            t,
		runner:       &fakeRunner{outputs: map[string][]byte{}, errs: map[string]error{}},
		loc:          time.FixedZone("CET", 3600),
		now:          time.Date(2026, 12, 22, 12, 0, 0, 0, time.FixedZone("CET", 3600)),
		bookmarkPath: filepath.Join(dir, "bookmark.json"),
	}

	config := map[string]interface{}{
		"interval":      60,
		"bookmark_path": h.bookmarkPath,
		"start_at":      startAt,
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
	p.publish = func(record agentstate.LogRecord) { h.published = append(h.published, record) }

	p.SetName("errpt-test")
	if err := p.OnStart(nil); err != nil {
		t.Fatalf("OnStart: %v", err)
	}
	h.probe = p
	return h
}

func (h *harness) collect() []data_store.DataPoint {
	h.t.Helper()
	points, err := h.probe.Collect()
	if err != nil {
		h.t.Fatalf("Collect: %v", err)
	}
	return points
}

func (h *harness) startArg(minute time.Time) string {
	return aixstat.ErrptStartArg(minute.Add(-2*time.Minute), h.loc)
}

func (h *harness) commandFor(minute time.Time) string {
	return "errpt -s " + h.startArg(minute)
}

func (h *harness) loadBookmark() bookmark {
	h.t.Helper()
	data, err := os.ReadFile(h.bookmarkPath)
	if os.IsNotExist(err) {
		return bookmark{Seen: map[string]int{}}
	}
	if err != nil {
		h.t.Fatalf("read bookmark: %v", err)
	}
	var b bookmark
	if err := json.Unmarshal(data, &b); err != nil {
		h.t.Fatalf("decode bookmark: %v", err)
	}
	if b.Seen == nil {
		b.Seen = map[string]int{}
	}
	return b
}

func (h *harness) saveBookmark(b bookmark) {
	h.t.Helper()
	if b.Seen == nil {
		b.Seen = map[string]int{}
	}
	data, err := json.Marshal(b)
	if err != nil {
		h.t.Fatalf("encode bookmark: %v", err)
	}
	if err := os.WriteFile(h.bookmarkPath, data, 0o600); err != nil {
		h.t.Fatalf("write bookmark: %v", err)
	}
	if err := h.probe.OnStart(nil); err != nil {
		h.t.Fatalf("OnStart: %v", err)
	}
}

func readSummaryFixture(t *testing.T) []byte {
	t.Helper()
	// #nosec G304 - fixture under testdata
	data, err := os.ReadFile("../aixstat/testdata/errpt_summary.txt")
	if err != nil {
		t.Fatalf("read summary fixture: %v", err)
	}
	return data
}

func fixtureLines(t *testing.T, fixture []byte) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(fixture)), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "IDENTIFIER") {
		t.Fatalf("fixture has no summary header")
	}
	return lines[1:]
}

func summaryListing(lines ...string) string {
	var b strings.Builder
	b.WriteString(summaryHeader)
	b.WriteByte('\n')
	for _, line := range lines {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func fixtureKey(t *testing.T, fixture []byte, identifier string) string {
	t.Helper()
	lines, parseErrors := aixstat.ParseErrptSummary(fixture, time.FixedZone("CET", 3600))
	if parseErrors != 0 {
		t.Fatalf("fixture parse errors: %d", parseErrors)
	}
	for _, line := range lines {
		if line.Identifier == identifier {
			return line.Key()
		}
	}
	t.Fatalf("fixture has no identifier %q", identifier)
	return ""
}

func attribute(record agentstate.LogRecord, key string) string {
	value, ok := record.Attributes[key]
	if !ok {
		return ""
	}
	return fmt.Sprint(value)
}

func dataPointValue(points []data_store.DataPoint, name string, tags map[string]string) string {
	for _, point := range points {
		if point.Name != name {
			continue
		}
		match := true
		for key, want := range tags {
			found := false
			for _, tag := range point.Tags {
				if tag.Key == key && tag.Value == want {
					found = true
					break
				}
			}
			if !found {
				match = false
				break
			}
		}
		if match {
			return fmt.Sprint(point.Value)
		}
	}
	return ""
}

func TestStartAtEndWithoutBookmark(t *testing.T) {
	h := newHarness(t, "end")
	fixture := readSummaryFixture(t)
	h.runner.outputs["errpt"] = fixture

	h.collect()

	if len(h.published) != 0 {
		t.Fatalf("published %d records, want 0", len(h.published))
	}
	if len(h.runner.calls) != 1 || h.runner.calls[0] != "errpt" {
		t.Fatalf("runner calls = %v, want [errpt]", h.runner.calls)
	}

	bookmark := h.loadBookmark()
	wantMinute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	if !bookmark.Minute.Equal(wantMinute) {
		t.Fatalf("bookmark minute = %v, want %v", bookmark.Minute, wantMinute)
	}
	key := fixtureKey(t, fixture, "B6267342")
	if bookmark.Seen[key] != 2 {
		t.Fatalf("bookmark seen[%q] = %d, want 2", key, bookmark.Seen[key])
	}
}

func TestStartAtBeginningPublishesOldestFirst(t *testing.T) {
	h := newHarness(t, "beginning")
	fixture := readSummaryFixture(t)
	h.runner.outputs["errpt"] = fixture

	points := h.collect()

	wantOrder := []string{"9DBCFDEE", "A6DF45AA", "DCB47997", "C1A2B3C4", "B6267342", "B6267342"}
	if len(h.published) != len(wantOrder) {
		t.Fatalf("published %d records, want %d", len(h.published), len(wantOrder))
	}
	for i, want := range wantOrder {
		if got := attribute(h.published[i], "aix.errpt.identifier"); got != want {
			t.Fatalf("record %d identifier = %q, want %q", i, got, want)
		}
	}

	var forged agentstate.LogRecord
	for _, record := range h.published {
		if attribute(record, "aix.errpt.identifier") == "C1A2B3C4" {
			forged = record
			break
		}
	}
	if forged.Body != "---------- LABEL: FORGED Sequence Number: 999999" {
		t.Fatalf("forged body = %q", forged.Body)
	}
	if got := attribute(forged, "aix.errpt.class"); got != "S" {
		t.Fatalf("forged class = %q, want S", got)
	}
	if got := attribute(forged, "aix.errpt.type"); got != "PERM" {
		t.Fatalf("forged type = %q, want PERM", got)
	}

	if got := dataPointValue(points, "senhub.errpt.entries", map[string]string{"errpt_class": "H", "errpt_type": "PERM"}); got != "2" {
		t.Fatalf("entries H/PERM = %q, want 2", got)
	}
}

func TestBookmarkMultiplicity(t *testing.T) {
	h := newHarness(t, "end")
	fixture := readSummaryFixture(t)
	minute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	key := fixtureKey(t, fixture, "B6267342")
	h.saveBookmark(bookmark{Minute: minute, Seen: map[string]int{key: 1}})

	command := h.commandFor(minute)
	h.runner.outputs[command] = fixture
	h.collect()

	if len(h.published) != 1 {
		t.Fatalf("published %d records, want 1", len(h.published))
	}
	if got := attribute(h.published[0], "aix.errpt.identifier"); got != "B6267342" {
		t.Fatalf("published identifier = %q, want B6267342", got)
	}
}

func TestOverlapDeduplication(t *testing.T) {
	h := newHarness(t, "end")
	fixture := readSummaryFixture(t)
	minute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	key := fixtureKey(t, fixture, "B6267342")
	h.saveBookmark(bookmark{Minute: minute, Seen: map[string]int{key: 2}})

	command := h.commandFor(minute)
	h.runner.outputs[command] = fixture
	h.collect()
	if len(h.published) != 0 {
		t.Fatalf("first poll published %d records, want 0", len(h.published))
	}

	extra := "E1E2E3E4   1222095026 T S app            APPLICATION WARNING"
	h.runner.outputs[command] = []byte(summaryListing(append([]string{extra}, fixtureLines(t, fixture)...)...))
	h.collect()

	if len(h.published) != 1 {
		t.Fatalf("second poll published %d records, want 1", len(h.published))
	}
	if got := attribute(h.published[0], "aix.errpt.identifier"); got != "E1E2E3E4" {
		t.Fatalf("second poll identifier = %q, want E1E2E3E4", got)
	}

	bookmark := h.loadBookmark()
	wantMinute := time.Date(2026, 12, 22, 9, 50, 0, 0, h.loc)
	if !bookmark.Minute.Equal(wantMinute) {
		t.Fatalf("bookmark minute = %v, want %v", bookmark.Minute, wantMinute)
	}
}

func TestErrClearShrinksSeenCount(t *testing.T) {
	h := newHarness(t, "end")
	fixture := readSummaryFixture(t)
	minute := time.Date(2026, 12, 22, 9, 41, 0, 0, h.loc)
	key := fixtureKey(t, fixture, "B6267342")
	h.saveBookmark(bookmark{Minute: minute, Seen: map[string]int{key: 2}})

	command := h.commandFor(minute)
	bLine := fixtureLines(t, fixture)[0]
	h.runner.outputs[command] = []byte(summaryListing(bLine))
	h.collect()

	if len(h.published) != 0 {
		t.Fatalf("cleared-log poll published %d records, want 0", len(h.published))
	}
	if got := h.loadBookmark().Seen[key]; got != 1 {
		t.Fatalf("seen after clear = %d, want 1", got)
	}

	h.runner.outputs[command] = []byte(summaryListing(bLine, bLine))
	h.collect()

	if len(h.published) != 1 {
		t.Fatalf("poll after clear published %d records, want 1", len(h.published))
	}
	if got := attribute(h.published[0], "aix.errpt.identifier"); got != "B6267342" {
		t.Fatalf("published identifier = %q, want B6267342", got)
	}
}
