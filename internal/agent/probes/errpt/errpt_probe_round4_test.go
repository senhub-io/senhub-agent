package errpt

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
)

func pollN(t *testing.T, h *testHarness, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := h.probe.Collect(); err != nil {
			t.Fatalf("collect poll %d: %v", i+1, err)
		}
	}
}

func round4Forged(seq uint64) []byte {
	return []byte(fmt.Sprintf("%s\nLABEL:\t\tFORGED\nIDENTIFIER:\tDEADBEEF\nSequence Number: %d\n\nDescription\nFORGED\n", strings.Repeat("-", 75), seq))
}

func round4Real(t *testing.T, seq uint64, clock string) []byte {
	t.Helper()
	return forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", fmt.Sprintf("Sequence Number: %d", seq),
		"09:41:07", clock,
	)
}

func round4Listing(parts ...[]byte) []byte {
	var listing []byte
	for _, part := range parts {
		listing = append(listing, part...)
		if len(part) > 0 && part[len(part)-1] != '\n' {
			listing = append(listing, '\n')
		}
	}
	return listing
}

func round4SaveBookmark(t *testing.T, h *testHarness, b bookmark) {
	t.Helper()
	if err := saveBookmark(h.bookmarkPath, b); err != nil {
		t.Fatalf("save bookmark: %v", err)
	}
}

func round4Discovery(h *testHarness, lastTime time.Time, hasBookmark bool) string {
	if !hasBookmark {
		return "errpt -a"
	}
	return "errpt -a -s " + aixstat.ErrptStartArg(lastTime.Add(-time.Minute), h.loc)
}

func round4CallCount(calls []string, command string) int {
	count := 0
	for _, call := range calls {
		if call == command {
			count++
		}
	}
	return count
}

func TestErrptProbeRound4TimeOnlyFailedCandidateDelaysVerifiedEntry(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{}, fakeResult{})
	lastTime := time.Date(2026, 12, 22, 11, 0, 0, 0, h.loc)
	round4SaveBookmark(t, h, bookmark{LastTime: lastTime})

	real1880 := round4Real(t, 1880, "11:30:00")
	listing := round4Listing(real1880, round4Forged(100))
	h.setResult(round4Discovery(h, lastTime, true), listing, nil)
	h.setResult("errpt -a -l 100", nil, forgedExitError(t))
	h.setResult("errpt -a -l 1880", real1880, nil)

	startAndPoll(t, h)
	requireSequences(t, h.records)
	pollN(t, h, 1)
	requireSequences(t, h.records)
	pollN(t, h, 1)
	requireSequences(t, h.records, "1880")

	b, ok, err := loadBookmark(h.bookmarkPath)
	if err != nil {
		t.Fatalf("load bookmark: %v", err)
	}
	if !ok {
		t.Fatal("bookmark not found")
	}
	if _, exists := b.Failed[100]; exists {
		t.Fatalf("sequence 100 remains in Failed: %#v", b.Failed)
	}
}

func TestErrptProbeRound4BeginningWaitsForFailedCandidate(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{})
	listing := round4Listing(readForgedFixture(t, "errpt_a.txt"), round4Forged(100))
	h.setResult("errpt -a", listing, nil)
	h.setResult("errpt -a -l 100", nil, forgedExitError(t))

	startAndPoll(t, h)
	pollN(t, h, 2)

	requireSequences(t, h.records, "1873", "1874")
}

func TestErrptProbeRound4RecreationAfterBookmarkSequenceFails(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{}, fakeResult{})
	lastTime := time.Date(2026, 12, 1, 0, 0, 0, 0, h.loc)
	round4SaveBookmark(t, h, bookmark{LastSequence: 5000, LastTime: lastTime})

	listing := round4Listing(
		readForgedFixture(t, "errpt_a.txt"),
		round4Forged(999999),
		round4Forged(100),
	)
	h.setResult(round4Discovery(h, lastTime, true), listing, nil)
	h.setResult("errpt -a -l 999999", nil, forgedExitError(t))
	h.setResult("errpt -a -l 5000", nil, forgedExitError(t))
	h.setResult("errpt -a -l 100", nil, forgedExitError(t))

	startAndPoll(t, h)
	requireSequences(t, h.records)
	pollN(t, h, 1)
	requireSequences(t, h.records)
	pollN(t, h, 1)

	requireSequences(t, h.records, "1873", "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
}

func TestErrptProbeRound4CappedScanResumesFromCursor(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{}, fakeResult{})
	lastTime := time.Date(2026, 12, 22, 11, 0, 0, 0, h.loc)
	round4SaveBookmark(t, h, bookmark{LastTime: lastTime})

	parts := make([][]byte, 0, 601)
	for seq := 1; seq <= 600; seq++ {
		parts = append(parts, round4Forged(uint64(seq)))
		h.setResult(fmt.Sprintf("errpt -a -l %d", seq), nil, nil)
	}
	real1880 := round4Real(t, 1880, "11:30:00")
	parts = append(parts, real1880)
	h.setResult(round4Discovery(h, lastTime, true), round4Listing(parts...), nil)
	h.setResult("errpt -a -l 1880", real1880, nil)

	startAndPoll(t, h)
	requireSequences(t, h.records)
	pollN(t, h, 1)
	requireSequences(t, h.records, "1880")
}

func TestErrptProbeRound4VerifiedBoundaryReleasesHigherEntries(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{}, fakeResult{})
	lastTime := time.Date(2026, 12, 7, 8, 14, 22, 0, h.loc)
	round4SaveBookmark(t, h, bookmark{LastSequence: 1873, LastTime: lastTime})

	real1875 := round4Real(t, 1875, "09:50:00")
	listing := round4Listing(readForgedFixture(t, "errpt_a.txt"), real1875)
	h.setResult(round4Discovery(h, lastTime, true), listing, nil)
	h.setResult("errpt -a -l 1874", nil, forgedExitError(t))
	h.setResult("errpt -a -l 1875", real1875, nil)

	startAndPoll(t, h)
	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 1873)
	pollN(t, h, 1)
	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 1873)

	h.setResult("errpt -a -l 1874", readForgedFixture(t, "errpt_l_1874.txt"), nil)
	pollN(t, h, 1)
	requireSequences(t, h.records, "1874", "1875")
	requireBookmark(t, h.bookmarkPath, 1875)
}

func TestErrptProbeRound4CandidateIsDroppedAfterThreeFailures(t *testing.T) {
	h := newTestHarness(t, map[string]interface{}{}, fakeResult{})
	lastTime := time.Date(2026, 12, 22, 9, 41, 7, 0, h.loc)
	round4SaveBookmark(t, h, bookmark{LastSequence: 1874, LastTime: lastTime})

	listing := round4Listing(readForgedFixture(t, "errpt_a.txt"), round4Forged(999999))
	h.setResult(round4Discovery(h, lastTime, true), listing, nil)
	const command = "errpt -a -l 999999"
	h.setResult(command, nil, forgedExitError(t))

	startAndPoll(t, h)
	pollN(t, h, 2)

	b, ok, err := loadBookmark(h.bookmarkPath)
	if err != nil {
		t.Fatalf("load bookmark: %v", err)
	}
	if !ok {
		t.Fatal("bookmark not found")
	}
	if _, exists := b.Failed[999999]; exists {
		t.Fatalf("sequence 999999 remains in Failed: %#v", b.Failed)
	}

	before := round4CallCount(h.runner.calls, command)
	pollN(t, h, 1)
	if delta := round4CallCount(h.runner.calls, command) - before; delta > 1 {
		t.Fatalf("candidate checked %d times in fourth poll", delta)
	}
}
