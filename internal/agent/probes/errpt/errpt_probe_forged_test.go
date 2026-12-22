package errpt

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readForgedFixture(t *testing.T, name string) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return out
}

func forgedTestVariant(t *testing.T, name string, replacements ...string) []byte {
	t.Helper()
	if len(replacements)%2 != 0 {
		t.Fatal("replacements must contain old/new pairs")
	}
	text := string(readForgedFixture(t, name))
	for i := 0; i+1 < len(replacements); i += 2 {
		old, newValue := replacements[i], replacements[i+1]
		if !strings.Contains(text, old) {
			t.Fatalf("fixture %s does not contain %q", name, old)
		}
		text = strings.Replace(text, old, newValue, 1)
	}
	return []byte(text)
}

func joinForgedOutputs(parts ...[]byte) []byte {
	var joined []byte
	for _, part := range parts {
		joined = append(joined, part...)
		joined = append(joined, '\n')
	}
	return joined
}

func registerForgedCandidates(t *testing.T, h *testHarness) {
	t.Helper()
	h.setResult("errpt -a -l 1874", readForgedFixture(t, "errpt_l_1874_forged.txt"), nil)
	h.setResult("errpt -a -l 999999", nil, nil)
}

func startAndPoll(t *testing.T, h *testHarness) {
	t.Helper()
	h.start(t)
	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
}

func saveForgedTestBookmark(t *testing.T, h *testHarness, sequence uint64, lastTime time.Time) {
	t.Helper()
	err := saveBookmark(h.bookmarkPath, bookmark{
		LastSequence: sequence,
		LastTime:     lastTime,
	})
	if err != nil {
		t.Fatalf("save bookmark: %v", err)
	}
}

func forgedExitError(t *testing.T) error {
	t.Helper()
	err := exec.Command("sh", "-c", "exit 1").Run()
	if err == nil {
		t.Fatal("sh -c exit 1 returned no error")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Skipf("sh is unavailable: %v", err)
	}
	return err
}

func TestErrptProbeForgedDetailDataBeginning(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{out: listing})
	registerForgedCandidates(t, h)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1873", "1874")
	stored := requireBookmark(t, h.bookmarkPath, 1874)
	wantTime := time.Date(2026, time.December, 22, 9, 41, 7, 0, h.loc)
	if !stored.LastTime.Equal(wantTime) {
		t.Fatalf("bookmark time = %s, want %s", stored.LastTime, wantTime)
	}
	for _, record := range h.records {
		if record.Attributes["aix.errpt.label"] == "FORGED" {
			t.Fatalf("published forged label: %#v", record.Attributes)
		}
	}
}

func TestErrptProbeForgedDetailDataDoesNotSkipRealEntries(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1873, time.Date(2026, time.December, 7, 8, 14, 22, 0, h.loc))
	registerForgedCandidates(t, h)
	h.setResult("errpt -a -s 1207081326", listing, nil)

	startAndPoll(t, h)
	requireSequences(t, h.records, "1874")

	entry1875 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1875",
		"09:41:07", "09:50:00",
	)
	h.setResult("errpt -a -l 1875", entry1875, nil)
	secondListing := joinForgedOutputs(entry1875, listing)
	h.setResult("errpt -a -s 1222094026", secondListing, nil)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second collect: %v", err)
	}

	requireSequences(t, h.records, "1874", "1875")
	requireBookmark(t, h.bookmarkPath, 1875)
}

func TestErrptProbeForgedDetailDataStartAtEnd(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	registerForgedCandidates(t, h)

	startAndPoll(t, h)

	requireSequences(t, h.records)
	requireBookmark(t, h.bookmarkPath, 1874)
}

func TestErrptProbeSequenceJumpGuard(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	jumpEntry := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 500000",
		"09:41:07", "09:45:00",
	)
	listing = joinForgedOutputs(listing, jumpEntry)

	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1873, time.Date(2026, time.December, 7, 8, 14, 22, 0, h.loc))
	registerForgedCandidates(t, h)
	h.setResult("errpt -a -l 500000", jumpEntry, nil)
	h.setResult("errpt -a -s 1207081326", listing, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1874", "500000")
	requireBookmark(t, h.bookmarkPath, 500000)
}

func TestErrptProbeDiscardsFutureBookmark(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1873, time.Date(2030, time.January, 1, 0, 0, 0, 0, h.loc))
	registerForgedCandidates(t, h)

	startAndPoll(t, h)

	requireSequences(t, h.records)
	stored := requireBookmark(t, h.bookmarkPath, 1874)
	wantTime := time.Date(2026, time.December, 22, 9, 41, 7, 0, h.loc)
	if !stored.LastTime.Equal(wantTime) {
		t.Fatalf("bookmark time = %s, want %s", stored.LastTime, wantTime)
	}
}

func TestErrptProbeClampsFutureEntryTime(t *testing.T) {
	futureEntry := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 2000",
		"Tue Dec 22 09:41:07 CET 2026", "Fri Dec 22 09:41:07 CET 2028",
	)
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{out: futureEntry})
	h.setResult("errpt -a -l 2000", futureEntry, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records, "2000")
	stored := requireBookmark(t, h.bookmarkPath, 2000)
	wantTime := h.now.Add(maxClockSkew)
	if !stored.LastTime.Equal(wantTime) {
		t.Fatalf("bookmark time = %s, want clamped time %s", stored.LastTime, wantTime)
	}
	if stored.LastTime.After(h.now.Add(maxClockSkew)) {
		t.Fatalf("bookmark time %s exceeds clock-skew limit", stored.LastTime)
	}
}

func TestErrptProbeVerificationCommandError(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	entry1875 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1875",
		"09:41:07", "09:50:00",
	)
	listing = joinForgedOutputs(listing, entry1875)

	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1873, time.Date(2026, time.December, 7, 8, 14, 22, 0, h.loc))
	registerForgedCandidates(t, h)
	h.setResult("errpt -a -s 1207081326", listing, nil)
	h.setResult("errpt -a -l 1875", nil, errors.New("injected verification failure"))

	startAndPoll(t, h)

	requireSequences(t, h.records, "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
	for _, call := range h.runner.calls {
		if call == "errpt -a -l 999999" {
			t.Fatal("verification continued after a command error")
		}
	}
}

func TestErrptProbeFirstPollEndWithOnlyForgedCandidateUsesTimeBookmark(t *testing.T) {
	forged := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 999999",
	)
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: forged})
	h.setResult("errpt -a -l 999999", nil, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records)
	stored := requireBookmark(t, h.bookmarkPath, 0)
	if !stored.LastTime.Equal(h.now) {
		t.Fatalf("bookmark time = %s, want %s", stored.LastTime, h.now)
	}
	if h.probe.firstPoll {
		t.Fatal("firstPoll remained true after installing a time bookmark")
	}
	if !h.probe.hasBookmark {
		t.Fatal("time bookmark was not retained")
	}

	entry1875 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1875",
		"Tue Dec 22 09:41:07 CET 2026", "Tue Dec 22 12:01:00 CET 2026",
	)
	oldEntry := readForgedFixture(t, "errpt_l_1874.txt")
	secondListing := joinForgedOutputs(oldEntry, entry1875)
	h.setResult("errpt -a -s 1222115926", secondListing, nil)
	h.setResult("errpt -a -l 1875", entry1875, nil)

	if _, err := h.probe.Collect(); err != nil {
		t.Fatalf("second collect: %v", err)
	}

	requireSequences(t, h.records, "1875")
	requireBookmark(t, h.bookmarkPath, 1875)
}

func TestErrptProbeRecreationHiddenByForgedCandidate(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 5000, time.Date(2026, time.December, 1, 0, 0, 0, 0, h.loc))
	h.setResult("errpt -a -s 1130235926", listing, nil)
	h.setResult("errpt -a -l 999999", nil, nil)
	h.setResult("errpt -a -l 5000", nil, nil)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1873", "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
}

func TestErrptProbeExitErrorRejectsCandidateAndContinues(t *testing.T) {
	verificationErr := forgedExitError(t)
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1873, time.Date(2026, time.December, 7, 8, 14, 22, 0, h.loc))
	h.setResult("errpt -a -s 1207081326", listing, nil)
	h.setResult("errpt -a -l 999999", nil, verificationErr)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
}

func TestErrptProbeConsecutiveVerificationFailuresAbortPoll(t *testing.T) {
	verificationErr := forgedExitError(t)
	listing := readForgedFixture(t, "errpt_a_forged.txt")
	entry1875 := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 1875",
		"09:41:07", "09:50:00",
	)
	listing = joinForgedOutputs(listing, entry1875)

	h := newTestHarness(t, map[string]interface{}{"start_at": "end"}, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 1872, time.Time{})
	h.setResult("errpt -a -l 1874", nil, verificationErr)
	h.setResult("errpt -a -l 1875", nil, verificationErr)
	h.setResult("errpt -a -l 999999", nil, verificationErr)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1873")
	requireBookmark(t, h.bookmarkPath, 1873)
	calls := make(map[string]bool, len(h.runner.calls))
	for _, call := range h.runner.calls {
		calls[call] = true
	}
	for _, call := range []string{"errpt -a -l 1874"} { // a failed real sequence stops the scan; it is retried next poll
		if !calls[call] {
			t.Fatalf("expected verification call %q\", calls", call)
		}
	}
}

func TestErrptProbeRejectsInvalidCandidatesBeforeVerification(t *testing.T) {
	realEntry := readForgedFixture(t, "errpt_l_1874.txt")
	zeroEntry := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 0",
	)
	oversizedEntry := forgedTestVariant(t, "errpt_l_1874.txt",
		"Sequence Number: 1874", "Sequence Number: 4294967296",
	)
	listing := joinForgedOutputs(realEntry, zeroEntry, oversizedEntry)
	h := newTestHarness(t, map[string]interface{}{"start_at": "beginning"}, fakeResult{out: listing})

	startAndPoll(t, h)

	requireSequences(t, h.records, "1874")
	for _, call := range h.runner.calls {
		if call == "errpt -a -l 0" || call == "errpt -a -l 4294967296" {
			t.Fatalf("invalid candidate was verified: %q", call)
		}
	}
}

func TestErrptProbeRecreationSurvivesForgedCandidatesBeyondTheBudget(t *testing.T) {
	listing := readForgedFixture(t, "errpt_a.txt")
	h := newTestHarness(t, nil, fakeResult{out: listing})
	saveForgedTestBookmark(t, h, 5000, time.Date(2026, time.December, 1, 0, 0, 0, 0, h.loc))
	h.setResult("errpt -a -l 5000", nil, nil)
	var forged strings.Builder
	for seq := 6000; seq < 6000+maxVerifyPerPoll+100; seq++ {
		fmt.Fprintf(&forged, "%s\nLABEL:\t\tFORGED\nIDENTIFIER:\tDEADBEEF\nSequence Number: %d\n\nDescription\nFORGED\n", strings.Repeat("-", 75), seq)
		h.setResult(fmt.Sprintf("errpt -a -l %d", seq), nil, nil)
	}
	h.setResult("errpt -a -s 1130235926", append(append([]byte{}, listing...), forged.String()...), nil)

	startAndPoll(t, h)

	requireSequences(t, h.records, "1873", "1874")
	requireBookmark(t, h.bookmarkPath, 1874)
}
