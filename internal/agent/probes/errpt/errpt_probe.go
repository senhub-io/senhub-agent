// Package errpt reads new entries of the AIX error log through the errpt
// command and publishes them on the log rail, with counters by class and type.
package errpt

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"

	"senhub-agent.go/probesdk/state"
)

// ProbeType is the registry, licence and definition name of the probe.
const ProbeType = "errpt"

const defaultIntervalSeconds = 60
const maxVerifyPerPoll = 500
const maxSequenceJump uint64 = 100000
const maxErrptSequence uint64 = math.MaxUint32
const maxClockSkew = 5 * time.Minute
const maxCandidateFailures = 3
const maxTrackedFailures = 1000

type classTypePair struct {
	class string
	typ   string
}

type candidateOutcome uint8

const (
	candidateVerified candidateOutcome = iota
	candidateAbsent
	candidateFailed
	candidateUnrunnable
)

type candidateCheck struct {
	outcome candidateOutcome
	entry   aixstat.ErrptEntry
}

type verificationResult struct {
	entries       []aixstat.ErrptEntry
	rejected      int
	capped        bool
	unrunnable    bool
	lastAttempted uint64
	lastCompleted uint64
	unattempted   []uint64
}

type pollSnapshot struct {
	bookmark    bookmark
	hasBookmark bool
	firstPoll   bool
}

// Probe polls the AIX error log and resumes after the last sequence read.
type Probe struct {
	*types.BaseProbe

	log      *logger.ModuleLogger
	interval time.Duration

	bookmarkPath       string
	startAt            string
	classes            []string
	entryTypes         []string
	excludeIdentifiers []string

	run     aixstat.Runner
	goos    string
	loc     *time.Location
	now     func() time.Time
	publish func(agentstate.LogRecord)

	collectMu   sync.Mutex
	mu          sync.Mutex
	bookmark    bookmark
	hasBookmark bool
	firstPoll   bool
	failed      bool

	totalPublished uint64
	pairCounts     map[classTypePair]uint64
}

// NewErrptProbe builds the probe from its params block.
func NewErrptProbe(config map[string]interface{}, baseLogger *logger.Logger) (types.Probe, error) {
	intervalSeconds := defaultIntervalSeconds
	if _, exists := config["interval"]; exists {
		value, ok := types.IntParam(config, "interval")
		if !ok {
			return nil, fmt.Errorf("errpt: interval must be an integer")
		}
		intervalSeconds = value
	}
	if intervalSeconds <= 0 {
		return nil, fmt.Errorf("errpt: interval must be greater than zero")
	}

	bookmarkPath := ""
	if _, exists := config["bookmark_path"]; exists {
		value, ok := types.StringParam(config, "bookmark_path")
		if !ok {
			return nil, fmt.Errorf("errpt: bookmark_path must be a string")
		}
		bookmarkPath = value
	}

	startAt := "end"
	if _, exists := config["start_at"]; exists {
		value, ok := types.StringParam(config, "start_at")
		if !ok {
			return nil, fmt.Errorf("errpt: start_at must be a string")
		}
		startAt = value
	}
	if startAt != "end" && startAt != "beginning" {
		return nil, fmt.Errorf("errpt: invalid start_at value %q", startAt)
	}

	classes, err := normalizedList(config, "classes", normalizeClass)
	if err != nil {
		return nil, err
	}
	entryTypes, err := normalizedList(config, "types", normalizeEntryType)
	if err != nil {
		return nil, err
	}
	excludes, err := normalizedList(config, "exclude_identifiers", normalizeIdentifier)
	if err != nil {
		return nil, err
	}

	p := &Probe{
		BaseProbe:          &types.BaseProbe{},
		log:                logger.NewModuleLogger(baseLogger, "probe.errpt"),
		interval:           time.Duration(intervalSeconds) * time.Second,
		bookmarkPath:       bookmarkPath,
		startAt:            startAt,
		classes:            classes,
		entryTypes:         entryTypes,
		excludeIdentifiers: excludes,
		run:                aixstat.ExecRunner(aixstat.DefaultTimeout),
		goos:               runtime.GOOS,
		loc:                time.Local,
		now:                time.Now,
		publish:            agentstate.PublishLog,
		firstPoll:          true,
		pairCounts:         make(map[classTypePair]uint64),
	}
	p.SetProbeType(ProbeType)
	return p, nil
}

func normalizedList(
	config map[string]interface{},
	key string,
	normalize func(string) (string, error),
) ([]string, error) {
	if _, exists := config[key]; !exists {
		return nil, nil
	}
	values, ok := types.StringSliceParam(config, key)
	if !ok {
		return nil, fmt.Errorf("errpt: %s must be a string list", key)
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		normalized, err := normalize(value)
		if err != nil {
			return nil, err
		}
		result = append(result, normalized)
	}
	return result, nil
}

func normalizeClass(value string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case "H", "S", "O", "U":
		return normalized, nil
	default:
		return "", fmt.Errorf("errpt: invalid classes value %q", value)
	}
}

func normalizeEntryType(value string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	switch normalized {
	case "PERM", "TEMP", "PERF", "PEND", "INFO", "UNKN":
		return normalized, nil
	default:
		return "", fmt.Errorf("errpt: invalid types value %q", value)
	}
}

func normalizeIdentifier(value string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	if len(normalized) != 8 {
		return "", fmt.Errorf("errpt: invalid exclude_identifiers value %q: must contain 8 hex digits", value)
	}
	if _, err := hex.DecodeString(normalized); err != nil {
		return "", fmt.Errorf("errpt: invalid exclude_identifiers value %q: %w", value, err)
	}
	return normalized, nil
}

func (p *Probe) ShouldStart() bool {
	return true
}

func (p *Probe) GetInterval() time.Duration {
	return p.interval
}

func (p *Probe) OnStart(_ chan struct{}) error {
	if p.goos != "aix" {
		return fmt.Errorf("errpt: the AIX error log is only available on AIX (this host runs %s)", p.goos)
	}

	if p.bookmarkPath == "" {
		p.bookmarkPath = state.Path(p.GetName() + ".bookmark.json")
	}

	loaded, ok, err := loadBookmark(p.bookmarkPath)
	if err != nil {
		p.log.Warn().
			Err(err).
			Str("path", p.bookmarkPath).
			Msg("errpt: ignoring unreadable or corrupt bookmark")
		loaded = bookmark{}
		ok = false
	}
	if ok && loaded.LastTime.After(p.now().Add(maxClockSkew)) {
		p.log.Warn().
			Uint64("sequence", loaded.LastSequence).
			Str("last_time", loaded.LastTime.Format(time.RFC3339)).
			Str("now", p.now().Format(time.RFC3339)).
			Msg("errpt: discarding bookmark with a future timestamp")
		loaded = bookmark{}
		ok = false
	}

	// Position-less metadata must not suppress the configured first-poll policy after a restart.
	hasLoadedBookmark := ok && (loaded.LastSequence != 0 || !loaded.LastTime.IsZero())

	p.mu.Lock()
	p.bookmark = loaded
	p.hasBookmark = hasLoadedBookmark
	p.firstPoll = true
	p.failed = false
	p.mu.Unlock()

	p.log.Info().
		Str("bookmark_path", p.bookmarkPath).
		Str("start_at", p.startAt).
		Str("classes", strings.Join(p.classes, ",")).
		Str("types", strings.Join(p.entryTypes, ",")).
		Str("exclude_identifiers", strings.Join(p.excludeIdentifiers, ",")).
		Int("interval_seconds", int(p.interval/time.Second)).
		Bool("bookmark_loaded", hasLoadedBookmark).
		Msg("errpt: started")
	return nil
}

func (p *Probe) OnShutdown(_ context.Context) error {
	return nil
}

func (p *Probe) String() string {
	name := p.GetName()
	if name == "" {
		return ProbeType
	}
	return ProbeType + "(" + name + ")"
}

func (p *Probe) Collect() ([]data_store.DataPoint, error) {
	p.collectMu.Lock()
	defer p.collectMu.Unlock()

	before := p.snapshot()
	current := cloneBookmark(before.bookmark)
	hasBookmark := before.hasBookmark
	firstPoll := before.firstPoll

	args := []string{"-a"}
	if hasBookmark && !current.LastTime.IsZero() {
		start := aixstat.ErrptStartArg(current.LastTime.Add(-time.Minute), p.loc)
		args = append(args, "-s", start)
	}

	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	out, err := p.run(ctx, "errpt", args...)
	cancel()
	if err != nil {
		wrapped := fmt.Errorf("errpt: run errpt: %w", err)
		p.mu.Lock()
		alreadyFailing := p.failed
		p.failed = true
		p.mu.Unlock()
		if alreadyFailing {
			p.log.Debug().Err(wrapped).Msg("errpt: poll still failing")
		} else {
			p.log.Warn().Err(wrapped).Msg("errpt: poll failed")
		}
		return nil, wrapped
	}

	p.mu.Lock()
	recovered := p.failed
	p.failed = false
	p.mu.Unlock()
	if recovered {
		p.log.Info().Msg("errpt: collection recovered")
	}

	// Bulk output is untrusted, so it supplies only sequence numbers to verify.
	allCandidates := errptCandidates(aixstat.ParseErrpt(out, p.loc))
	now := p.now()

	if firstPoll && !hasBookmark && p.startAt == "end" {
		result := p.scanCandidates(allCandidates, &current, true, true, maxVerifyPerPoll)
		p.logRejectedCandidates(result.rejected)
		p.logCappedScan(result)
		if result.unrunnable {
			p.log.Debug().
				Msg("errpt: first poll will be retried after verification failure")
			return p.finishPoll(before, current, false, true, now, 0, 0)
		}
		if len(result.entries) == 0 {
			next := bookmark{LastTime: now, Failed: current.Failed}
			p.log.Info().
				Str("last_time", now.Format(time.RFC3339)).
				Msg("errpt: starting after current time")
			return p.finishPoll(before, next, true, false, now, 0, 0)
		}

		eligible := verifiedBelowPending(result.entries, current.Failed, nil)
		if len(eligible) == 0 {
			p.log.Debug().
				Msg("errpt: first poll will be retried while candidate failures are pending")
			return p.finishPoll(before, current, false, true, now, 0, 0)
		}

		entry := eligible[0]
		next := bookmarkForEntry(entry, now)
		next.Failed = current.Failed
		p.log.Info().
			Uint64("sequence", entry.Sequence).
			Msg("errpt: starting after sequence")
		return p.finishPoll(before, next, true, false, now, 0, 0)
	}

	newerCursor := current.NewerCursor
	candidates, recreationAllowed := candidatesForBookmark(allCandidates, current, hasBookmark)
	candidates = rotateCandidates(candidates, newerCursor)
	result := p.scanCandidates(candidates, &current, false, false, maxVerifyPerPoll)
	p.logRejectedCandidates(result.rejected)
	p.logCappedScan(result)
	updateNewerCursor(&current, result)

	verified := result.entries
	recreated := false
	if hasBookmark && current.LastSequence > 0 && recreationAllowed &&
		len(verified) == 0 && !result.unrunnable {
		own := p.checkCandidate(current.LastSequence)
		switch own.outcome {
		case candidateVerified:
			clearFailure(&current, current.LastSequence)
			return p.finishPoll(before, current, hasBookmark, false, now, 0, 0)
		case candidateUnrunnable:
			return p.finishPoll(before, current, hasBookmark, false, now, 0, 0)
		case candidateFailed:
			if !p.recordFailure(&current, current.LastSequence) {
				return p.finishPoll(before, current, hasBookmark, false, now, 0, 0)
			}
		case candidateAbsent:
			clearFailure(&current, current.LastSequence)
		}

		lowerCandidates := candidatesBelow(allCandidates, current.LastSequence)
		lowerCandidates = rotateCandidates(lowerCandidates, current.LowerCursor)
		lowerResult := p.scanCandidates(
			lowerCandidates,
			&current,
			false,
			false,
			maxVerifyPerPoll,
		)
		p.logRejectedCandidates(lowerResult.rejected)
		p.logCappedScan(lowerResult)
		if lowerResult.unrunnable {
			// The unrunnable candidate itself must be retried before the cursor passes it.
			current.LowerCursor = lowerResult.lastCompleted
		} else {
			current.LowerCursor = lowerResult.lastAttempted
		}
		if len(lowerResult.entries) == 0 {
			return p.finishPoll(before, current, hasBookmark, false, now, 0, 0)
		}
		verified = lowerResult.entries
		recreated = true
	}

	eligible := verified
	if !recreated {
		unattempted := result.unattempted
		if newerCursor != 0 {
			// A rotated tail at or below the old cursor was visited previously;
			// once the scan wraps, none of its remaining candidates are pending.
			unattempted = make([]uint64, 0, len(result.unattempted))
			for _, sequence := range result.unattempted {
				if sequence > newerCursor {
					unattempted = append(unattempted, sequence)
				}
			}
		}
		eligible = verifiedBelowPending(verified, current.Failed, unattempted)
	}
	highestEntry, haveVerified := highestVerifiedEntry(eligible)
	if recreated && haveVerified {
		p.log.Warn().
			Uint64("last_sequence", current.LastSequence).
			Uint64("highest_sequence", highestEntry.Sequence).
			Msg("errpt: error log was recreated")
	}

	newEntries := make([]aixstat.ErrptEntry, 0, len(eligible))
	for _, entry := range eligible {
		if recreated {
			if current.LastTime.IsZero() ||
				entry.Time.After(current.LastTime.Add(-maxClockSkew)) {
				newEntries = append(newEntries, entry)
			}
			continue
		}

		if hasBookmark && !isNewForBookmark(entry, current) {
			continue
		}
		if hasBookmark && entry.Sequence > current.LastSequence &&
			entry.Sequence-current.LastSequence > maxSequenceJump {
			p.log.Warn().
				Uint64("bookmark_sequence", current.LastSequence).
				Uint64("sequence", entry.Sequence).
				Msg("errpt: verified sequence jump exceeds threshold")
		}
		newEntries = append(newEntries, entry)
	}

	published := p.publishEntries(newEntries, now)
	if haveVerified {
		next := bookmarkForEntry(highestEntry, now)
		if recreated {
			next.Failed = current.Failed
		} else {
			next.Failed = failuresAbove(current.Failed, next.LastSequence)
		}
		next.NewerCursor = current.NewerCursor
		next.LowerCursor = current.LowerCursor
		current = next
		hasBookmark = true
	}

	return p.finishPoll(
		before,
		current,
		hasBookmark,
		false,
		now,
		len(newEntries),
		published,
	)
}

func (p *Probe) snapshot() pollSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return pollSnapshot{
		bookmark:    cloneBookmark(p.bookmark),
		hasBookmark: p.hasBookmark,
		firstPoll:   p.firstPoll,
	}
}

func (p *Probe) finishPoll(
	before pollSnapshot,
	next bookmark,
	hasBookmark bool,
	firstPoll bool,
	now time.Time,
	newEntries int,
	published int,
) ([]data_store.DataPoint, error) {
	if hasBookmark && next.LastSequence != before.bookmark.LastSequence {
		next.NewerCursor = 0
		next.LowerCursor = 0
	}

	changed := before.hasBookmark != hasBookmark || !bookmarksEqual(before.bookmark, next)
	p.mu.Lock()
	p.bookmark = cloneBookmark(next)
	p.hasBookmark = hasBookmark
	p.firstPoll = firstPoll
	path := p.bookmarkPath
	p.mu.Unlock()

	if changed {
		if err := saveBookmark(path, next); err != nil {
			p.log.Warn().
				Err(err).
				Str("path", path).
				Msg("errpt: could not persist bookmark")
		}
	}

	p.log.Debug().
		Int("new_entries", newEntries).
		Int("records_published", published).
		Msg("errpt: poll complete")
	return p.dataPoints(now), nil
}

func cloneBookmark(current bookmark) bookmark {
	cloned := current
	if current.Failed != nil {
		cloned.Failed = make(map[uint64]int, len(current.Failed))
		for sequence, count := range current.Failed {
			cloned.Failed[sequence] = count
		}
	}
	return cloned
}

func failuresAbove(failed map[uint64]int, sequence uint64) map[uint64]int {
	var above map[uint64]int
	for failedSequence, count := range failed {
		if failedSequence > sequence {
			if above == nil {
				above = make(map[uint64]int)
			}
			above[failedSequence] = count
		}
	}
	return above
}

func bookmarksEqual(left, right bookmark) bool {
	if left.LastSequence != right.LastSequence ||
		!left.LastTime.Equal(right.LastTime) ||
		left.NewerCursor != right.NewerCursor ||
		left.LowerCursor != right.LowerCursor ||
		len(left.Failed) != len(right.Failed) {
		return false
	}
	for sequence, count := range left.Failed {
		otherCount, ok := right.Failed[sequence]
		if !ok || otherCount != count {
			return false
		}
	}
	return true
}

func errptCandidates(entries []aixstat.ErrptEntry) []uint64 {
	unique := make(map[uint64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.Sequence == 0 || entry.Sequence > maxErrptSequence {
			continue
		}
		unique[entry.Sequence] = struct{}{}
	}
	candidates := make([]uint64, 0, len(unique))
	for sequence := range unique {
		candidates = append(candidates, sequence)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i] < candidates[j]
	})
	return candidates
}

func candidatesForBookmark(all []uint64, current bookmark, hasBookmark bool) ([]uint64, bool) {
	if !hasBookmark {
		return all, false
	}

	newer := make([]uint64, 0, len(all))
	for _, sequence := range all {
		if sequence > current.LastSequence {
			newer = append(newer, sequence)
		}
	}
	return newer, current.LastSequence > 0
}

func candidatesBelow(all []uint64, lastSequence uint64) []uint64 {
	candidates := make([]uint64, 0, len(all))
	for _, sequence := range all {
		if sequence >= lastSequence {
			break
		}
		candidates = append(candidates, sequence)
	}
	return candidates
}

func highestVerifiedEntry(entries []aixstat.ErrptEntry) (aixstat.ErrptEntry, bool) {
	var highest aixstat.ErrptEntry
	found := false
	for _, entry := range entries {
		if !found || entry.Sequence > highest.Sequence {
			highest = entry
			found = true
		}
	}
	return highest, found
}

func isNewForBookmark(entry aixstat.ErrptEntry, current bookmark) bool {
	if current.LastSequence > 0 {
		return entry.Sequence > current.LastSequence
	}
	return entry.Time.After(current.LastTime.Add(-maxClockSkew))
}

func (p *Probe) checkCandidate(sequence uint64) candidateCheck {
	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	out, err := p.run(ctx, "errpt", "-a", "-l", strconv.FormatUint(sequence, 10))
	contextErr := ctx.Err()
	cancel()

	if contextErr != nil {
		cause := err
		if cause == nil {
			cause = contextErr
		}
		p.logUnrunnableCandidate(sequence, cause)
		return candidateCheck{outcome: candidateUnrunnable}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			p.logUnrunnableCandidate(sequence, err)
			return candidateCheck{outcome: candidateUnrunnable}
		}
		return candidateCheck{outcome: candidateFailed}
	}

	entry, ok := aixstat.ParseErrptFirst(out, p.loc)
	if !ok || entry.Sequence != sequence {
		return candidateCheck{outcome: candidateAbsent}
	}
	return candidateCheck{outcome: candidateVerified, entry: entry}
}

func (p *Probe) logUnrunnableCandidate(sequence uint64, cause error) {
	wrapped := fmt.Errorf("errpt: run errpt -a -l %d: %w", sequence, cause)
	p.log.Warn().
		Err(wrapped).
		Uint64("sequence", sequence).
		Msg("errpt: single-entry verification is unrunnable; stopping scan")
}

func (p *Probe) scanCandidates(
	candidates []uint64,
	current *bookmark,
	highestFirst bool,
	stopAtFirst bool,
	limit int,
) verificationResult {
	if limit < 0 {
		limit = 0
	}
	ordered := candidates
	if highestFirst {
		ordered = make([]uint64, len(candidates))
		for i, sequence := range candidates {
			ordered[len(candidates)-1-i] = sequence
		}
	}

	result := verificationResult{
		entries: make([]aixstat.ErrptEntry, 0, len(ordered)),
	}
	attempted := 0
	for i, sequence := range ordered {
		if attempted == limit {
			result.capped = true
			result.unattempted = append(result.unattempted, ordered[i:]...)
			break
		}
		attempted++
		result.lastAttempted = sequence

		check := p.checkCandidate(sequence)
		if check.outcome == candidateUnrunnable {
			result.unrunnable = true
			result.unattempted = append(result.unattempted, ordered[i:]...)
			return result
		}
		result.lastCompleted = sequence

		switch check.outcome {
		case candidateVerified:
			clearFailure(current, sequence)
			result.entries = append(result.entries, check.entry)
			if stopAtFirst {
				return result
			}
		case candidateAbsent:
			clearFailure(current, sequence)
			result.rejected++
		case candidateFailed:
			p.recordFailure(current, sequence)
		}
	}
	return result
}

func clearFailure(current *bookmark, sequence uint64) {
	if current.Failed == nil {
		return
	}
	delete(current.Failed, sequence)
}

func (p *Probe) recordFailure(current *bookmark, sequence uint64) bool {
	if current.Failed == nil {
		current.Failed = make(map[uint64]int)
	}
	count, exists := current.Failed[sequence]
	if !exists && len(current.Failed) >= maxTrackedFailures {
		p.log.Debug().
			Uint64("sequence", sequence).
			Int("tracked_failures", len(current.Failed)).
			Msg("errpt: rejecting candidate because failure tracking is full")
		return true
	}

	count++
	if count >= maxCandidateFailures {
		delete(current.Failed, sequence)
		p.log.Warn().
			Uint64("sequence", sequence).
			Int("consecutive_failures", count).
			Msg("errpt: rejecting candidate after repeated verification failures")
		return true
	}
	current.Failed[sequence] = count
	return false
}

func rotateCandidates(candidates []uint64, cursor uint64) []uint64 {
	if cursor == 0 {
		return candidates
	}

	// Rotation prevents a stable run of forged candidates from starving all later candidates.
	rotated := make([]uint64, 0, len(candidates))
	for _, sequence := range candidates {
		if sequence > cursor {
			rotated = append(rotated, sequence)
		}
	}
	for _, sequence := range candidates {
		if sequence <= cursor {
			rotated = append(rotated, sequence)
		}
	}
	return rotated
}

func updateNewerCursor(current *bookmark, result verificationResult) {
	if len(result.entries) > 0 {
		current.NewerCursor = 0
		return
	}
	if result.unrunnable {
		return
	}
	if result.capped {
		current.NewerCursor = result.lastAttempted
		return
	}
	current.NewerCursor = 0
}

// Advancing past a pending sequence could hide a real entry behind a forged one.
func verifiedBelowPending(
	entries []aixstat.ErrptEntry,
	failed map[uint64]int,
	unattempted []uint64,
) []aixstat.ErrptEntry {
	var boundary uint64
	havePending := false
	consider := func(sequence uint64) {
		if !havePending || sequence < boundary {
			boundary = sequence
			havePending = true
		}
	}
	for sequence := range failed {
		consider(sequence)
	}
	for _, sequence := range unattempted {
		consider(sequence)
	}
	if !havePending {
		return entries
	}

	eligible := make([]aixstat.ErrptEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Sequence < boundary {
			eligible = append(eligible, entry)
		}
	}
	return eligible
}

func (p *Probe) logRejectedCandidates(rejected int) {
	if rejected == 0 {
		return
	}
	p.log.Warn().
		Int("rejected_candidates", rejected).
		Msg("errpt: rejected candidates failed single-entry verification")
}

func (p *Probe) logCappedScan(result verificationResult) {
	if !result.capped {
		return
	}
	p.log.Warn().
		Int("unattempted_candidates", len(result.unattempted)).
		Msg("errpt: candidate verification limit reached; candidates remain unattempted")
}

func bookmarkForEntry(entry aixstat.ErrptEntry, now time.Time) bookmark {
	lastTime := entry.Time
	latest := now.Add(maxClockSkew)
	switch {
	case lastTime.IsZero():
		lastTime = now
	case lastTime.After(latest):
		lastTime = latest
	}
	return bookmark{
		LastSequence: entry.Sequence,
		LastTime:     lastTime,
	}
}

func (p *Probe) publishEntries(entries []aixstat.ErrptEntry, now time.Time) int {
	published := 0
	for _, entry := range entries {
		if !p.passesFilters(entry) {
			continue
		}
		record := toLogRecord(entry, now, p.GetName(), p.LogTargets())
		p.publish(record)

		pair := classTypePair{class: entry.Class, typ: entry.Type}
		p.mu.Lock()
		p.totalPublished++
		if p.pairCounts == nil {
			p.pairCounts = make(map[classTypePair]uint64)
		}
		p.pairCounts[pair]++
		p.mu.Unlock()
		published++
	}
	return published
}

func (p *Probe) passesFilters(entry aixstat.ErrptEntry) bool {
	if !filterAllows(p.classes, entry.Class) {
		return false
	}
	if !filterAllows(p.entryTypes, entry.Type) {
		return false
	}
	identifier := strings.ToUpper(strings.TrimSpace(entry.Identifier))
	for _, excluded := range p.excludeIdentifiers {
		if identifier == excluded {
			return false
		}
	}
	return true
}

func filterAllows(filter []string, value string) bool {
	if len(filter) == 0 {
		return true
	}
	value = strings.ToUpper(strings.TrimSpace(value))
	for _, allowed := range filter {
		if value == allowed {
			return true
		}
	}
	return false
}

func (p *Probe) dataPoints(now time.Time) []data_store.DataPoint {
	p.mu.Lock()
	total := p.totalPublished
	counts := make(map[classTypePair]uint64, len(p.pairCounts))
	for pair, count := range p.pairCounts {
		counts[pair] = count
	}
	currentBookmark := p.bookmark
	hasBookmark := p.hasBookmark
	p.mu.Unlock()

	pairs := make([]classTypePair, 0, len(counts))
	for pair := range counts {
		pairs = append(pairs, pair)
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].class == pairs[j].class {
			return pairs[i].typ < pairs[j].typ
		}
		return pairs[i].class < pairs[j].class
	})

	points := make([]data_store.DataPoint, 0, len(pairs)+2)
	points = append(points, data_store.DataPoint{
		Name:      "senhub.errpt.records_emitted",
		Timestamp: now,
		Value:     float64(total),
	})
	for _, pair := range pairs {
		points = append(points, data_store.DataPoint{
			Name:      "senhub.errpt.entries",
			Timestamp: now,
			Value:     float64(counts[pair]),
			Tags: []tags.Tag{
				{Key: "errpt_class", Value: pair.class},
				{Key: "errpt_type", Value: pair.typ},
			},
		})
	}
	if hasBookmark {
		points = append(points, data_store.DataPoint{
			Name:      "senhub.errpt.last_sequence",
			Timestamp: now,
			Value:     float64(currentBookmark.LastSequence),
		})
	}

	return p.EnrichDataPointsWithProbeName(points, p.GetName())
}

func severityFor(typ string) (agentstate.LogSeverity, string) {
	switch typ {
	case "PERM", "PEND":
		return agentstate.LogSeverityError, typ
	case "TEMP", "PERF", "UNKN":
		return agentstate.LogSeverityWarn, typ
	case "INFO":
		return agentstate.LogSeverityInfo, typ
	default:
		return agentstate.LogSeverityInfo, typ
	}
}

func toLogRecord(
	e aixstat.ErrptEntry,
	now time.Time,
	name string,
	targets []string,
) agentstate.LogRecord {
	severity, severityText := severityFor(e.Type)
	timestamp := e.Time
	if timestamp.IsZero() {
		timestamp = now
	}
	body := e.Description
	if body == "" {
		body = e.Label
	}

	attributes := make(map[string]string)
	setAttribute(attributes, "aix.errpt.label", e.Label)
	setAttribute(attributes, "aix.errpt.identifier", e.Identifier)
	sequence := strconv.FormatUint(e.Sequence, 10)
	setAttribute(attributes, "aix.errpt.sequence", sequence)
	setAttribute(attributes, "aix.errpt.class", e.Class)
	setAttribute(attributes, "aix.errpt.type", e.Type)
	setAttribute(attributes, "aix.errpt.resource.name", e.ResourceName)
	setAttribute(attributes, "aix.errpt.resource.class", e.ResourceClass)
	setAttribute(attributes, "aix.errpt.resource.type", e.ResourceType)
	setAttribute(attributes, "aix.errpt.location", e.Location)
	setAttribute(attributes, "aix.errpt.wpar", e.WPAR)
	setAttribute(attributes, "aix.errpt.probable_causes", strings.Join(e.ProbableCauses, "; "))
	setAttribute(attributes, "aix.errpt.user_causes", strings.Join(e.UserCauses, "; "))
	setAttribute(attributes, "aix.errpt.install_causes", strings.Join(e.InstallCauses, "; "))
	setAttribute(attributes, "aix.errpt.failure_causes", strings.Join(e.FailureCauses, "; "))
	setAttribute(attributes, "aix.errpt.recommended_actions", strings.Join(e.RecommendedActions, "; "))

	return agentstate.LogRecord{
		Timestamp:         timestamp,
		Severity:          severity,
		SeverityText:      severityText,
		Body:              body,
		Attributes:        attributes,
		ObservedTimestamp: now,
		TypedAttributes: map[string]any{
			"aix.errpt.sequence": int64(e.Sequence), // #nosec G115 - sequence numbers are 32-bit on AIX
		},
		ProducerProbeName: name,
		ProducerProbeType: ProbeType,
		TargetStrategies:  targets,
	}
}

func setAttribute(attributes map[string]string, key, value string) {
	if value != "" {
		attributes[key] = value
	}
}
