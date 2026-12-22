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

type classTypePair struct {
	class string
	typ   string
}

type verificationResult struct {
	entries       []aixstat.ErrptEntry
	rejected      int
	capped        bool
	failed        bool
	unrunnable    bool
	lastAttempted uint64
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

	collectMu       sync.Mutex
	mu              sync.Mutex
	bookmark        bookmark
	hasBookmark     bool
	firstPoll       bool
	failed          bool
	lowerScanCursor uint64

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

	p.mu.Lock()
	p.bookmark = loaded
	p.hasBookmark = ok
	p.firstPoll = true
	p.failed = false
	p.lowerScanCursor = 0
	p.mu.Unlock()

	p.log.Info().
		Str("bookmark_path", p.bookmarkPath).
		Str("start_at", p.startAt).
		Str("classes", strings.Join(p.classes, ",")).
		Str("types", strings.Join(p.entryTypes, ",")).
		Str("exclude_identifiers", strings.Join(p.excludeIdentifiers, ",")).
		Int("interval_seconds", int(p.interval/time.Second)).
		Bool("bookmark_loaded", ok).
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

	p.mu.Lock()
	currentBookmark := p.bookmark
	hasBookmark := p.hasBookmark
	firstPoll := p.firstPoll
	p.mu.Unlock()

	args := []string{"-a"}
	if hasBookmark && !currentBookmark.LastTime.IsZero() {
		start := aixstat.ErrptStartArg(currentBookmark.LastTime.Add(-time.Minute), p.loc)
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
		result := p.verifyCandidates(allCandidates, true, true)
		p.logRejectedCandidates(result.rejected)
		if result.unrunnable {
			p.log.Debug().
				Msg("errpt: first poll will be retried after verification failure")
			return p.dataPoints(now), nil
		}
		if len(result.entries) == 0 {
			p.advanceBookmark(bookmark{LastTime: now})
			p.log.Info().
				Str("last_time", now.Format(time.RFC3339)).
				Msg("errpt: starting after current time")
		} else {
			entry := result.entries[0]
			p.advanceBookmark(bookmarkForEntry(entry, now))
			p.log.Info().
				Uint64("sequence", entry.Sequence).
				Msg("errpt: starting after sequence")
		}
		p.setFirstPoll(false)
		p.log.Debug().
			Int("new_entries", 0).
			Int("records_published", 0).
			Msg("errpt: poll complete")
		return p.dataPoints(now), nil
	}

	candidates, recreationAllowed := candidatesForBookmark(allCandidates, currentBookmark, hasBookmark)
	result := p.verifyCandidatesWithLimit(candidates, false, false, false, maxVerifyPerPoll)
	p.logRejectedCandidates(result.rejected)

	verified := result.entries
	recreated := false
	if hasBookmark && len(verified) == 0 && !result.failed && recreationAllowed {
		// Real sequences are consecutive, so an incomplete newer scan cannot
		// hide a real entry behind forged candidates.
		older := candidatesAtOrBelow(allCandidates, currentBookmark.LastSequence)
		if len(older) == 0 || older[0] != currentBookmark.LastSequence {
			return p.completeEmptyPoll(now)
		}

		// The bookmark's own entry settles the common idle-log case with one
		// command; an inconclusive answer must not be interpreted as removal.
		ownResult := p.verifyCandidatesWithLimit(older[:1], false, true, false, 1)
		p.logRejectedCandidates(ownResult.rejected)
		if ownResult.failed || len(ownResult.entries) > 0 {
			return p.completeEmptyPoll(now)
		}

		lowerCandidates := p.rotateLowerCandidates(older[1:])
		lowerResult := p.verifyCandidatesWithLimit(
			lowerCandidates,
			false,
			false,
			false,
			maxVerifyPerPoll,
		)
		p.logRejectedCandidates(lowerResult.rejected)
		if len(lowerResult.entries) == 0 {
			// A candidate whose check failed is retried from the same place next poll, never counted as absent.
			if !lowerResult.failed {
				p.setLowerScanCursor(lowerResult.lastAttempted)
			}
			return p.completeEmptyPoll(now)
		}
		verified = lowerResult.entries
		recreated = true
	}

	highestEntry, haveVerified := highestVerifiedEntry(verified)
	if recreated {
		p.log.Warn().
			Uint64("last_sequence", currentBookmark.LastSequence).
			Uint64("highest_sequence", highestEntry.Sequence).
			Msg("errpt: error log was recreated")
	}

	newEntries := make([]aixstat.ErrptEntry, 0, len(verified))
	for _, entry := range verified {
		if recreated {
			if currentBookmark.LastTime.IsZero() ||
				entry.Time.After(currentBookmark.LastTime.Add(-maxClockSkew)) {
				newEntries = append(newEntries, entry)
			}
			continue
		}

		if hasBookmark && !isNewForBookmark(entry, currentBookmark) {
			continue
		}
		if hasBookmark && entry.Sequence-currentBookmark.LastSequence > maxSequenceJump {
			p.log.Warn().
				Uint64("bookmark_sequence", currentBookmark.LastSequence).
				Uint64("sequence", entry.Sequence).
				Msg("errpt: verified sequence jump exceeds threshold")
		}
		newEntries = append(newEntries, entry)
	}

	published := 0
	for _, entry := range newEntries {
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

	if haveVerified {
		p.advanceBookmark(bookmarkForEntry(highestEntry, now))
	}
	p.setFirstPoll(false)

	p.log.Debug().
		Int("new_entries", len(newEntries)).
		Int("records_published", published).
		Msg("errpt: poll complete")
	return p.dataPoints(now), nil
}

func (p *Probe) completeEmptyPoll(now time.Time) ([]data_store.DataPoint, error) {
	p.setFirstPoll(false)
	p.log.Debug().
		Int("new_entries", 0).
		Int("records_published", 0).
		Msg("errpt: poll complete")
	return p.dataPoints(now), nil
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

func candidatesAtOrBelow(all []uint64, lastSequence uint64) []uint64 {
	unique := make(map[uint64]struct{}, len(all)+1)
	for _, sequence := range all {
		if sequence <= lastSequence {
			unique[sequence] = struct{}{}
		}
	}
	if lastSequence > 0 && lastSequence <= maxErrptSequence {
		unique[lastSequence] = struct{}{}
	}

	candidates := make([]uint64, 0, len(unique))
	for sequence := range unique {
		candidates = append(candidates, sequence)
	}
	// The bookmark's own entry goes first: when it still verifies there is
	// no recreation, whatever forged lower candidates follow.
	sort.Slice(candidates, func(i, j int) bool {
		if (candidates[i] == lastSequence) != (candidates[j] == lastSequence) {
			return candidates[i] == lastSequence
		}
		return candidates[i] < candidates[j]
	})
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

func (p *Probe) verifyCandidates(candidates []uint64, highestFirst, stopAtFirst bool) verificationResult {
	return p.verifyCandidatesWithLimit(candidates, highestFirst, stopAtFirst, true, maxVerifyPerPoll)
}

func (p *Probe) verifyCandidatesWithLimit(
	candidates []uint64,
	highestFirst bool,
	stopAtFirst bool,
	skipExitErrors bool,
	limit int,
) verificationResult {
	if limit < 0 {
		limit = 0
	}
	result := verificationResult{
		entries: make([]aixstat.ErrptEntry, 0, len(candidates)),
	}
	attempted := 0
	for i := 0; i < len(candidates); i++ {
		if attempted == limit {
			result.capped = true
			break
		}

		index := i
		if highestFirst {
			index = len(candidates) - 1 - i
		}
		sequence := candidates[index]
		attempted++
		result.lastAttempted = sequence

		ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
		out, err := p.run(ctx, "errpt", "-a", "-l", strconv.FormatUint(sequence, 10))
		timedOut := ctx.Err() != nil
		cancel()
		if err != nil {
			wrapped := fmt.Errorf("errpt: run errpt -a -l %d: %w", sequence, err)
			var exitErr *exec.ExitError
			exitFailure := errors.As(err, &exitErr)
			unrunnable := !exitFailure || timedOut
			if exitFailure && !timedOut && skipExitErrors {
				result.rejected++
				p.log.Debug().
					Err(wrapped).
					Uint64("sequence", sequence).
					Msg("errpt: rejecting candidate after single-entry command exit failure")
				continue
			}

			// An exit error can be a transient lock on a real entry, so only
			// the explicit first-poll policy may skip it.
			result.failed = true
			result.unrunnable = unrunnable
			p.log.Warn().
				Err(wrapped).
				Uint64("sequence", sequence).
				Bool("unrunnable", unrunnable).
				Bool("exit_error", exitFailure).
				Msg("errpt: single-entry verification failed; stopping verification")
			return result
		}

		entry, ok := aixstat.ParseErrptFirst(out, p.loc)
		if !ok || entry.Sequence != sequence {
			result.rejected++
			p.log.Debug().
				Uint64("sequence", sequence).
				Uint64("parsed_sequence", entry.Sequence).
				Bool("parsed", ok).
				Msg("errpt: rejecting candidate that failed single-entry verification")
			continue
		}

		result.entries = append(result.entries, entry)
		p.resetLowerScanCursor()
		if stopAtFirst {
			return result
		}
	}
	return result
}

func (p *Probe) rotateLowerCandidates(candidates []uint64) []uint64 {
	p.mu.Lock()
	cursor := p.lowerScanCursor
	p.mu.Unlock()
	if cursor == 0 {
		return candidates
	}

	// Rotating the ascending list lets successive capped polls get past a
	// large run of forged candidates without persisting additional state.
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

func (p *Probe) setLowerScanCursor(cursor uint64) {
	p.mu.Lock()
	p.lowerScanCursor = cursor
	p.mu.Unlock()
}

func (p *Probe) resetLowerScanCursor() {
	p.mu.Lock()
	p.lowerScanCursor = 0
	p.mu.Unlock()
}

func (p *Probe) logRejectedCandidates(rejected int) {
	if rejected == 0 {
		return
	}
	p.log.Warn().
		Int("rejected_candidates", rejected).
		Msg("errpt: rejected candidates failed single-entry verification")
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

func (p *Probe) setFirstPoll(value bool) {
	p.mu.Lock()
	p.firstPoll = value
	p.mu.Unlock()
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

func (p *Probe) advanceBookmark(next bookmark) {
	p.mu.Lock()
	changed := !p.hasBookmark ||
		p.bookmark.LastSequence != next.LastSequence ||
		!p.bookmark.LastTime.Equal(next.LastTime)
	p.bookmark = next
	p.hasBookmark = true
	if changed {
		p.lowerScanCursor = 0
	}
	path := p.bookmarkPath
	p.mu.Unlock()

	if !changed {
		return
	}
	if err := saveBookmark(path, next); err != nil {
		p.log.Warn().
			Err(err).
			Str("path", path).
			Msg("errpt: could not persist bookmark")
	}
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
