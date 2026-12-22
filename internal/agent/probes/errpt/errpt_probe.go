// Package errpt reads new entries of the AIX error log through the errpt
// command and publishes them on the log rail, with counters by class and type.
package errpt

import (
	"context"
	"encoding/hex"
	"fmt"
	"runtime"
	"sort"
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

const ProbeType = "errpt"

const defaultIntervalSeconds = 60
const maxClockSkew = 5 * time.Minute
const bookmarkOverlap = 2 * time.Minute

type classTypePair struct {
	class string
	typ   string
}

type pollSnapshot struct {
	bookmark    bookmark
	hasBookmark bool
}

type indexedLine struct {
	line  aixstat.ErrptSummaryLine
	index int
}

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
	failed      bool

	totalPublished uint64
	parseErrors    uint64
	pairCounts     map[classTypePair]uint64
}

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
	if ok && loaded.Minute.After(p.now().Add(maxClockSkew)) {
		p.log.Warn().
			Str("minute", loaded.Minute.Format(time.RFC3339)).
			Str("now", p.now().Format(time.RFC3339)).
			Msg("errpt: discarding bookmark with a future timestamp")
		loaded = bookmark{}
		ok = false
	}

	p.mu.Lock()
	p.bookmark = cloneBookmark(loaded)
	p.hasBookmark = ok
	p.failed = false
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

	before := p.snapshot()
	current := cloneBookmark(before.bookmark)
	hasBookmark := before.hasBookmark

	var args []string
	if hasBookmark {
		start := aixstat.ErrptStartArg(current.Minute.Add(-bookmarkOverlap), p.loc)
		args = []string{"-s", start}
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

	parsed, malformed := aixstat.ParseErrptSummary(out, p.loc)
	if malformed > 0 {
		p.mu.Lock()
		p.parseErrors += uint64(malformed)
		p.mu.Unlock()
		p.log.Debug().
			Int("parse_errors", malformed).
			Msg("errpt: skipped malformed summary lines")
	}

	now := p.now()
	remaining := make([]aixstat.ErrptSummaryLine, 0, len(parsed))
	future := 0
	for _, line := range parsed {
		if line.Time.After(now.Add(maxClockSkew)) {
			future++
			continue
		}
		remaining = append(remaining, line)
	}
	if future > 0 {
		p.log.Warn().
			Int("future_entries", future).
			Msg("errpt: ignoring entries dated beyond clock skew")
	}

	newLines := p.newLines(remaining, current, hasBookmark)
	published := p.publishLines(newLines, now)

	next, nextHasBookmark := p.nextBookmark(remaining, current, hasBookmark, now)
	return p.finishPoll(before, next, nextHasBookmark, now, len(newLines), published), nil
}

func (p *Probe) snapshot() pollSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return pollSnapshot{
		bookmark:    cloneBookmark(p.bookmark),
		hasBookmark: p.hasBookmark,
	}
}

func (p *Probe) newLines(
	lines []aixstat.ErrptSummaryLine,
	current bookmark,
	hasBookmark bool,
) []indexedLine {
	if !hasBookmark && p.startAt == "end" {
		return nil
	}

	result := make([]indexedLine, 0, len(lines))
	occurrences := make(map[string]int)
	bookmarkMinute := minuteOf(current.Minute)
	for index, line := range lines {
		key := line.Key()
		occurrences[key]++
		occurrence := occurrences[key]

		if hasBookmark {
			lineMinute := minuteOf(line.Time)
			if lineMinute.Before(bookmarkMinute) {
				continue
			}
			if lineMinute.Equal(bookmarkMinute) && occurrence <= current.Seen[key] {
				continue
			}
		}
		result = append(result, indexedLine{line: line, index: index})
	}

	sort.Slice(result, func(i, j int) bool {
		left := result[i]
		right := result[j]
		if left.line.Time.Equal(right.line.Time) {
			return left.index > right.index
		}
		return left.line.Time.Before(right.line.Time)
	})
	return result
}

func (p *Probe) nextBookmark(
	lines []aixstat.ErrptSummaryLine,
	current bookmark,
	hasBookmark bool,
	now time.Time,
) (bookmark, bool) {
	next := cloneBookmark(current)
	nextHasBookmark := hasBookmark

	var newestMinute time.Time
	for _, line := range lines {
		lineMinute := minuteOf(line.Time)
		if newestMinute.IsZero() || lineMinute.After(newestMinute) {
			newestMinute = lineMinute
		}
	}

	switch {
	case !hasBookmark && p.startAt == "end":
		nextHasBookmark = true
		if newestMinute.IsZero() {
			next.Minute = minuteOf(now.Add(-maxClockSkew)) // the log was empty, so anything listed later is new
		} else {
			next.Minute = newestMinute
		}
		p.log.Info().
			Str("minute", next.Minute.Format(time.RFC3339)).
			Msg("errpt: starting after minute")
	case !newestMinute.IsZero() &&
		(!hasBookmark || newestMinute.After(minuteOf(current.Minute))):
		next.Minute = newestMinute
		nextHasBookmark = true
	}

	if nextHasBookmark {
		next.Seen = countsForMinute(lines, next.Minute)
	} else {
		next.Seen = nil
	}
	return next, nextHasBookmark
}

func countsForMinute(lines []aixstat.ErrptSummaryLine, minute time.Time) map[string]int {
	counts := make(map[string]int)
	target := minuteOf(minute)
	for _, line := range lines {
		if minuteOf(line.Time).Equal(target) {
			counts[line.Key()]++
		}
	}
	return counts
}

func minuteOf(t time.Time) time.Time {
	return t.Truncate(time.Minute)
}

func (p *Probe) finishPoll(
	before pollSnapshot,
	next bookmark,
	hasBookmark bool,
	now time.Time,
	newEntries int,
	published int,
) []data_store.DataPoint {
	changed := before.hasBookmark != hasBookmark || !bookmarksEqual(before.bookmark, next)
	p.mu.Lock()
	p.bookmark = cloneBookmark(next)
	p.hasBookmark = hasBookmark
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
	return p.dataPoints(now)
}

func cloneBookmark(current bookmark) bookmark {
	cloned := current
	if current.Seen != nil {
		cloned.Seen = make(map[string]int, len(current.Seen))
		for key, count := range current.Seen {
			cloned.Seen[key] = count
		}
	}
	return cloned
}

func bookmarksEqual(left, right bookmark) bool {
	if !left.Minute.Equal(right.Minute) || len(left.Seen) != len(right.Seen) {
		return false
	}
	for key, count := range left.Seen {
		otherCount, ok := right.Seen[key]
		if !ok || otherCount != count {
			return false
		}
	}
	return true
}

func (p *Probe) publishLines(lines []indexedLine, now time.Time) int {
	published := 0
	for _, indexed := range lines {
		line := indexed.line
		if !p.passesFilters(line) {
			continue
		}
		typ := aixstat.ErrptTypeName(line.Type)
		record := toLogRecord(line, now, p.GetName(), p.LogTargets())
		p.publish(record)

		pair := classTypePair{class: line.Class, typ: typ}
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

func (p *Probe) passesFilters(line aixstat.ErrptSummaryLine) bool {
	if !filterAllows(p.classes, line.Class) {
		return false
	}
	if !filterAllows(p.entryTypes, aixstat.ErrptTypeName(line.Type)) {
		return false
	}
	identifier := strings.ToUpper(strings.TrimSpace(line.Identifier))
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
	parseErrors := p.parseErrors
	counts := make(map[classTypePair]uint64, len(p.pairCounts))
	for pair, count := range p.pairCounts {
		counts[pair] = count
	}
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
	points = append(points, data_store.DataPoint{
		Name:      "senhub.errpt.parse_errors",
		Timestamp: now,
		Value:     float64(parseErrors),
	})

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
	line aixstat.ErrptSummaryLine,
	now time.Time,
	name string,
	targets []string,
) agentstate.LogRecord {
	typ := aixstat.ErrptTypeName(line.Type)
	severity, severityText := severityFor(typ)
	body := line.Description
	if body == "" {
		body = line.Identifier
	}

	attributes := make(map[string]string)
	setAttribute(attributes, "aix.errpt.identifier", line.Identifier)
	setAttribute(attributes, "aix.errpt.type", typ)
	setAttribute(attributes, "aix.errpt.class", line.Class)
	setAttribute(attributes, "aix.errpt.resource.name", line.ResourceName)

	return agentstate.LogRecord{
		Timestamp:         line.Time,
		Severity:          severity,
		SeverityText:      severityText,
		Body:              body,
		Attributes:        attributes,
		ObservedTimestamp: now,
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
