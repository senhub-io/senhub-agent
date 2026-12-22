package errpt

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestErrptProbeRound3BookmarkFailureStopsPoll(t *testing.T) {
	h := newTestHarness(t, map[string]any{}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	bookmarkTime := time.Date(2026, 12, 22, 9, 41, 7, 0, h.loc)
	saveForgedTestBookmark(t, h, 1874, bookmarkTime)
	h.setResult("errpt -a -s 1222094026", readForgedFixture(t, "errpt_a.txt"), nil)
	h.setResult("errpt -a -l 1874", nil, errors.New("cannot start"))

	startAndPoll(t, h)

	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 1874)
	if round3CallIndex(h.runner.calls, "errpt -a -l 1873") >= 0 {
		t.Fatal("lower sequence was verified after the bookmark verification failed")
	}
}

func TestErrptProbeRound3LowerScanCursorAdvancesAcrossPolls(t *testing.T) {
	h := newTestHarness(t, map[string]any{}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	bookmarkTime := time.Date(2026, 12, 1, 0, 0, 0, 0, h.loc)
	saveForgedTestBookmark(t, h, 5000, bookmarkTime)

	listing := round3AppendFixture(readForgedFixture(t, "errpt_a.txt"), round3ForgedBlocks(1000, 600))
	h.setResult("errpt -a -s 1130235926", listing, nil)
	h.setResult("errpt -a -l 5000", nil, nil)
	for sequence := 1000; sequence <= 1599; sequence++ {
		h.setResult(fmt.Sprintf("errpt -a -l %d", sequence), nil, nil)
	}

	startAndPoll(t, h)

	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 5000)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second collect: %v", err)
	}

	requireSequences(t, h.records, "1873", "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
}

func TestErrptProbeRound3FailedSequenceIsRetried(t *testing.T) {
	h := newTestHarness(t, map[string]any{}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	bookmarkTime := time.Date(2026, 12, 7, 8, 14, 22, 0, h.loc)
	saveForgedTestBookmark(t, h, 1873, bookmarkTime)

	entry1875 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1875",
		"09:41:07", "09:50:00",
	)
	listing := round3AppendFixture(readForgedFixture(t, "errpt_a.txt"), entry1875)
	h.setResult("errpt -a -s 1207081326", listing, nil)
	h.setResult("errpt -a -l 1874", nil, forgedExitError(t))
	h.setResult("errpt -a -l 1875", entry1875, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 1873)

	h.setResult("errpt -a -l 1874", readForgedFixture(t, "errpt_l_1874.txt"), nil)
	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second collect: %v", err)
	}

	requireSequences(t, h.records, "1874", "1875")
	requireBookmark(t, h.bookmarkPath, 1875)
}

func TestErrptProbeRound3RealEntryPrecedesForgedHigherSequences(t *testing.T) {
	h := newTestHarness(t, map[string]any{}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	bookmarkTime := time.Date(2026, 12, 7, 8, 14, 22, 0, h.loc)
	saveForgedTestBookmark(t, h, 1873, bookmarkTime)

	listing := round3AppendFixture(readForgedFixture(t, "errpt_a.txt"), round3ForgedBlocks(6000, 600))
	h.setResult("errpt -a -s 1207081326", listing, nil)
	for sequence := 6000; sequence <= 6599; sequence++ {
		h.setResult(fmt.Sprintf("errpt -a -l %d", sequence), nil, nil)
	}

	startAndPoll(t, h)

	requireSequences(t, h.records, "1874")
	realCall := round3CallIndex(h.runner.calls, "errpt -a -l 1874")
	forgedCall := round3CallIndex(h.runner.calls, "errpt -a -l 6000")
	if realCall < 0 || forgedCall < 0 || realCall > forgedCall {
		t.Fatalf("verification order = real %d, forged %d; calls: %v", realCall, forgedCall, h.runner.calls)
	}
}

func TestErrptProbeRound3UnrunnableFirstPollHasNoBookmark(t *testing.T) {
	h := newTestHarness(t, map[string]any{"start_at": "end"}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	h.setResult("errpt -a -l 1874", nil, errors.New("cannot start"))
	h.setResult("errpt -a -l 1873", nil, errors.New("cannot start"))

	startAndPoll(t, h)

	_, ok, err := loadBookmark(h.bookmarkPath)
	if err != nil {
		t.Fatalf("load bookmark: %v", err)
	}
	if ok {
		t.Fatal("bookmark exists after an unrunnable first poll")
	}
	requireSequences(t, h.records)

	h.setResult("errpt -a -l 1874", readForgedFixture(t, "errpt_l_1874.txt"), nil)
	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second collect: %v", err)
	}

	requireBookmark(t, h.bookmarkPath, 1874)
	requireSequences(t, h.records)
}

func TestErrptProbeRound3TimeBookmarkAcceptsRecentEntry(t *testing.T) {
	h := newTestHarness(t, map[string]any{}, fakeResult{out: readForgedFixture(t, "errpt_a.txt")})
	saveForgedTestBookmark(t, h, 0, h.now)

	entry1880 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1880",
		"09:41:07", "11:59:30",
	)
	h.setResult("errpt -a -s 1222115926", entry1880, nil)
	h.setResult("errpt -a -l 1880", entry1880, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1880")
	requireBookmark(t, h.bookmarkPath, 1880)
}

func round3ForgedBlocks(first int, count int) []byte {
	var blocks strings.Builder
	for sequence := first; sequence < first+count; sequence++ {
		fmt.Fprintf(&blocks, "%s\nLABEL:\t\tFORGED\nIDENTIFIER:\tDEADBEEF\nSequence Number: %d\n\nDescription\nFORGED\n", strings.Repeat("-", 75), sequence)
	}
	return []byte(blocks.String())
}

func round3AppendFixture(listing []byte, extra []byte) []byte {
	combined := append([]byte(nil), listing...)
	return append(combined, extra...)
}

func round3CallIndex(calls []string, command string) int {
	for index, call := range calls {
		if call == command {
			return index
		}
	}
	return -1
}
