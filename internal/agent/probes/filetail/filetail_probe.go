// Package filetail tails one or more log files (or globs) and publishes
// each parsed line to the agent's log channel (agentstate.PublishLog)
// as an OTel-shaped LogRecord. It is the generic, cross-platform
// counterpart to linux_logs (which is systemd-journal-only): the use
// cases are flat-file application logs, Citrix VDA / Workspace logs,
// FSLogix / Profile Management logs, IIS logs, etc.
//
// Design mirrors linux_logs: an event-driven probe whose Collect() is a
// no-op. Per-file tail goroutines (backed by github.com/nxadm/tail,
// which handles rotation and reopen) push records onto the channel as
// lines arrive; the OTLP strategy consumes from there.
//
// Cross-platform: the package has no build tags. nxadm/tail opens files
// in shared-read mode, which is the non-exclusive access Windows
// requires to read an actively-written log.
package filetail

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nxadm/tail"
	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/probes/logparse"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

// bookmarkFlushInterval bounds how often a per-file offset is persisted.
// Persisting on every line would thrash the disk on a busy log; on
// restart we may re-read up to this window of lines (at-least-once
// delivery), which is the standard tail-with-bookmark tradeoff.
const bookmarkFlushInterval = 2 * time.Second

// globRescanInterval controls how often path globs are re-expanded so
// files that appear after start (a new daily log, a newly-created VDA
// log) get picked up without restarting the probe.
const globRescanInterval = 15 * time.Second

// FileTailProbe is the generic file tail probe. Event-driven: Collect
// returns nil and the tail goroutines do the work.
type FileTailProbe struct {
	*types.BaseProbe
	config       FileTailProbeConfig
	moduleLogger *logger.ModuleLogger

	bookmarks bookmarkStore

	mu      sync.Mutex
	tailing map[string]*tailState // active tails keyed by absolute path
	// awaiting holds literal paths that did not exist when first scanned.
	// When one appears, everything in it was written after the probe
	// started watching, so it is read from its first byte.
	awaiting map[string]bool
	// issues holds, per configured path or discovered file, why it cannot
	// be read right now. It is rebuilt by every scan and surfaced as a
	// Collect error, so a path the service cannot open does not look healthy.
	issues map[string]string
	// polling lists files whose tail was restarted after a stall: they are
	// followed by polling, which does not go through the inotify tracker
	// that every tail of the process shares.
	polling     map[string]bool
	stallGrace  time.Duration
	verifyDelay time.Duration
	wg          sync.WaitGroup
	quit        chan struct{}
	stopped     bool

	// emitted counts log records this probe instance has published to the
	// log rail — the conduit's own throughput self-metric, surfaced through
	// Collect so it flows to the metric sinks like any other probe (#701).
	emitted atomic.Uint64

	// fileEmitted counts, per followed file, the records published from it.
	// The probe-wide total hides a silent file behind a busy one.
	fileEmitted sync.Map // path -> *atomic.Uint64

	// truncated counts the records cut at max_bytes_per_line
	truncated atomic.Uint64
}

// NewFileTailProbe constructs the probe. Validation of paths and the
// parser/multiline blocks happens here so a bad regex surfaces at config
// load, not silently at runtime.
func NewFileTailProbe(config map[string]interface{}, baseLogger *logger.Logger) (types.Probe, error) {
	moduleLogger := logger.NewModuleLogger(baseLogger, "probe.filetail")

	parsed, err := parseConfig(config)
	if err != nil {
		return nil, err
	}

	p := &FileTailProbe{
		BaseProbe:    &types.BaseProbe{},
		config:       parsed,
		moduleLogger: moduleLogger,
		tailing:      map[string]*tailState{},
		polling:      map[string]bool{},
		stallGrace:   2 * globRescanInterval,
		verifyDelay:  startupVerifyDelay,
		awaiting:     map[string]bool{},
		issues:       map[string]string{},
		quit:         make(chan struct{}),
	}
	p.SetProbeType(ProbeType)
	return p, nil
}

// warnAboutConfig logs what config check would warn about. It runs at start,
// not at construction: the poller names the probe after constructing it, and a
// warning that does not say which probe it is about cannot be acted on.
func (p *FileTailProbe) warnAboutConfig() {
	if w := logparse.MultilineWarning(p.config.Multiline); w != "" {
		p.warn().Msg(w)
	}
	p.warnProtectedHomePaths()
}

// warnProtectedHomePaths names the systemd drop-in when a configured path
// sits where the packaged unit's ProtectHome hides it. Nothing else says
// why such a path stays empty.
func (p *FileTailProbe) warnProtectedHomePaths() {
	if runtime.GOOS != "linux" {
		return
	}
	for _, configured := range p.config.Paths {
		dir, hidden := HiddenByProtectHome(configured)
		if !hidden {
			continue
		}
		p.warn().Str("path", configured).Str("hidden_dir", dir).
			Msg("Path is under a directory the systemd unit hides with ProtectHome; if the agent runs as a service, " + ProtectHomeFix)
	}
}

// GetTargetStrategies is intentionally NOT overridden: the tailed log
// records ride the log rail (agentstate.PublishLog), but Collect() also
// emits the conduit's throughput self-metric, which must route to the
// metric sinks like any other probe. It inherits the BaseProbe default
// (senhub, prtg, http, otlp). (Before #701 this returned []string{}, so
// any datapoint it emitted would have been dropped to no sink.)

// ShouldStart always returns true; path resolution happens in OnStart.
func (p *FileTailProbe) ShouldStart() bool { return true }

// GetInterval is irrelevant for an event-driven probe but the poller
// requires a value.
// GetInterval is the self-metric refresh cadence. Kept BELOW the HTTP
// cache TTL (default 5m) so the records_emitted series is refreshed well
// before it can reach the pull-cache eviction boundary (audit m8).
func (p *FileTailProbe) GetInterval() time.Duration { return 1 * time.Minute }

// Collect surfaces the conduit's own self-metrics: the cumulative count of
// records emitted (#701) and, for every file currently tailed, how far the
// tail has read and how large the file is now. An offset below the size
// that does not close is a tail that stopped following its file, which the
// line count cannot show. The points are returned together with the
// unreadable-paths error, so a bad path does not hide the healthy ones.
func (p *FileTailProbe) Collect() ([]data_store.DataPoint, error) {
	now := time.Now()
	points := []data_store.DataPoint{
		{Name: "senhub.filetail.records_emitted", Value: float64(p.emitted.Load()), Timestamp: now},
		{Name: "senhub.filetail.records_truncated", Value: float64(p.truncated.Load()), Timestamp: now},
	}
	points = append(points, p.tailPositionPoints(now)...)
	return p.BaseProbe.EnrichDataPointsWithProbeName(points, p.GetName()), p.unreadableError()
}

func (p *FileTailProbe) tailPositionPoints(now time.Time) []data_store.DataPoint {
	type position struct {
		path    string
		offset  int64
		emitted uint64
	}
	// The counter is read under the lock that guards its eviction: read
	// after it, a counter dropped in between would be created again for a
	// path no longer followed.
	p.mu.Lock()
	positions := make([]position, 0, len(p.tailing))
	for path, ts := range p.tailing {
		positions = append(positions, position{path: path, offset: ts.offset.Load(), emitted: p.fileEmittedCounter(path).Load()})
	}
	p.mu.Unlock()
	sort.Slice(positions, func(i, j int) bool { return positions[i].path < positions[j].path })

	points := make([]data_store.DataPoint, 0, 3*len(positions))
	for _, pos := range positions {
		pathTags := []tags.Tag{{Key: "log.file.path", Value: pos.path}}
		points = append(points, data_store.DataPoint{
			Name: "senhub.filetail.file_records_emitted", Value: float64(pos.emitted), Timestamp: now, Tags: pathTags,
		})
		points = append(points, data_store.DataPoint{
			Name: "senhub.filetail.read_offset", Value: float64(pos.offset), Timestamp: now, Tags: pathTags,
		})
		fi, err := os.Stat(pos.path)
		if err != nil {
			p.debug().Str("path", pos.path).Err(err).Msg("cannot stat tailed file, size not reported")
			continue
		}
		points = append(points, data_store.DataPoint{
			Name: "senhub.filetail.file_size", Value: float64(fi.Size()), Timestamp: now, Tags: pathTags,
		})
	}
	return points
}

// unreadableError reports the paths the last scan could not read, or nil.
func (p *FileTailProbe) unreadableError() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A stalled tail the probe restarted is not listed: the file is
	// readable and read again, and failing the cycle reported a probe in
	// error while it collected. The restart is logged at Warn.
	all := make(map[string]string, len(p.issues))
	for k, v := range p.issues {
		all[k] = v
	}
	if len(all) == 0 {
		return nil
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+all[k])
	}
	return fmt.Errorf("filetail: %d configured path(s) cannot be read: %s", len(keys), strings.Join(parts, "; "))
}

// recordIssues replaces the unreadable-path set with the result of a scan.
// A line is logged only when a path's state changes, so a path that stays
// unreadable costs one line, not one per rescan.
func (p *FileTailProbe) recordIssues(current map[string]string) {
	p.mu.Lock()
	previous := p.issues
	p.issues = current
	p.mu.Unlock()

	for k, msg := range current {
		if previous[k] != msg {
			p.warn().Str("path", k).Str("reason", msg).Msg("configured path cannot be read")
		}
	}
	for k := range previous {
		if _, still := current[k]; !still {
			p.info().Str("path", k).Msg("configured path is readable again")
		}
	}
}

// The probe name rides every line: two probes on one file are otherwise
// indistinguishable in the log.
func (p *FileTailProbe) warn() *zerolog.Event {
	return p.moduleLogger.Warn().Str("probe", p.GetName())
}

func (p *FileTailProbe) info() *zerolog.Event {
	return p.moduleLogger.Info().Str("probe", p.GetName())
}

func (p *FileTailProbe) debug() *zerolog.Event {
	return p.moduleLogger.Debug().Str("probe", p.GetName())
}

// OnStart loads the bookmark store, performs the first glob expansion,
// and launches a rescan loop that picks up new files over time.
func (p *FileTailProbe) OnStart(quitChannel chan struct{}) error {
	bm, err := newBookmark(p.config.BookmarkPath)
	if err != nil {
		return fmt.Errorf("filetail: bookmark init: %w", err)
	}
	p.bookmarks = bm
	p.warnAboutConfig()

	p.info().
		Strs("paths", p.config.Paths).
		Str("parser", string(p.config.Parser.Type)).
		Str("bookmark_path", p.config.BookmarkPath).
		Bool("from_beginning", p.config.FromBeginning).
		Msg("Starting filetail probe")

	p.scanAndTail()

	p.wg.Add(1)
	go p.rescanLoop()

	go func() {
		select {
		case <-quitChannel:
		case <-p.quit:
		}
		p.shutdown(context.Background())
	}()

	return nil
}

// OnShutdown stops every active tail and the rescan loop, honoring the
// supplied deadline.
func (p *FileTailProbe) OnShutdown(ctx context.Context) error {
	p.shutdown(ctx)
	return nil
}

func (p *FileTailProbe) shutdown(ctx context.Context) {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	close(p.quit)
	tails := make([]*tail.Tail, 0, len(p.tailing))
	for _, ts := range p.tailing {
		tails = append(tails, ts.t)
	}
	p.tailing = map[string]*tailState{}
	p.mu.Unlock()

	for _, t := range tails {
		_ = t.Stop()
	}

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		p.warn().Msg("filetail shutdown deadline elapsed before all tails drained")
	}
}

func (p *FileTailProbe) rescanLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(globRescanInterval)
	defer ticker.Stop()
	var rotationC <-chan time.Time
	if rotationCheckInterval > 0 {
		rotation := time.NewTicker(rotationCheckInterval)
		defer rotation.Stop()
		rotationC = rotation.C
	}
	for {
		select {
		case <-p.quit:
			return
		case <-ticker.C:
			p.scanAndTail()
		case <-rotationC:
			p.restartRotatedTails()
		}
	}
}

// rotationCheckInterval is how often, on Windows, the probe checks that each
// path still names the file its tail reads. The polling watcher there can
// miss a rename made during its first interval and go on reading the old
// file; without this check the stall grace of the full rescan applies and
// the new file waits tens of seconds. Elsewhere the library sees renames
// itself, and a second reader of rotation would race its reopen.
var rotationCheckInterval = func() time.Duration {
	if pollsByDefault(runtime.GOOS) {
		return time.Second
	}
	return 0
}()

// restartRotatedTails restarts, from the first byte of the new file, every
// tail whose path has named another file on two checks in a row. Two looks
// leave the library the time to report a reopen it is making itself.
func (p *FileTailProbe) restartRotatedTails() {
	type candidate struct {
		file string
		ts   *tailState
	}
	var due []candidate
	p.mu.Lock()
	for file, ts := range p.tailing {
		moved := !ts.stillOnPath(file) && pathExists(file)
		ts.mu.Lock()
		switch {
		case !moved:
			ts.movedSeen = false
		case !ts.movedSeen:
			ts.movedSeen = true
		default:
			due = append(due, candidate{file, ts})
		}
		ts.mu.Unlock()
	}
	p.mu.Unlock()
	for _, c := range due {
		p.restartStalledTail(c.file, c.ts, "the path names a different file than the one being read", false)
	}
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// statIdentity stats path and fixes the file's identity at once. On Windows
// Go reads the identity of a file stat'd by path lazily, by reopening the
// path at the first os.SameFile: a rotation made before that comparison
// would make this stat name the new file, and the rotation would go unseen.
func statIdentity(path string) (os.FileInfo, error) {
	fi, err := os.Stat(path)
	if err == nil {
		os.SameFile(fi, fi)
	}
	return fi, err
}

// scanAndTail expands every configured path glob and starts a tail for
// any matched file not already being tailed. Paths that cannot be read are
// recorded and reported through Collect.
func (p *FileTailProbe) scanAndTail() {
	p.restartStalledTails()
	issues := map[string]string{}
	kept := map[string]bool{}
	for _, pattern := range p.config.Paths {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			p.warn().Err(err).Str("pattern", pattern).Msg("invalid glob pattern; skipping")
			continue
		}
		if len(matches) == 0 {
			if msg := unmatchedIssue(pattern); msg != "" {
				issues[pattern] = msg
			}
		}
		// A literal path that does not exist yet is not tailed: a tail
		// opened on a missing file waits on an inotify watch of the parent
		// directory, which dies when that directory is missing and never
		// fires when a mount appears over it. The rescan picks the file up
		// once it exists.
		if len(matches) == 0 && !hasGlobMeta(pattern) {
			abs, err := filepath.Abs(pattern)
			if err != nil {
				abs = pattern
			}
			kept[abs] = true
			p.mu.Lock()
			p.awaiting[abs] = true
			p.mu.Unlock()
			continue
		}
		for _, m := range matches {
			abs, err := filepath.Abs(m)
			if err != nil {
				abs = m
			}
			kept[abs] = true
			if err := p.startTail(abs); err != nil {
				issues[abs] = err.Error()
			}
		}
	}
	p.dropVanishedTails(kept)
	p.recordIssues(issues)
}

// unmatchedIssue explains why a pattern matched nothing when that is an
// error rather than "not there yet": a literal path is expected to exist
// for the service (a unit with ProtectHome=yes sees /home empty), and a
// glob whose literal directory cannot be listed is not merely empty.
func unmatchedIssue(pattern string) string {
	if !hasGlobMeta(pattern) {
		if _, err := os.Stat(pattern); err != nil {
			return describePathError(err)
		}
		return ""
	}
	dir := filepath.Dir(pattern)
	if hasGlobMeta(dir) {
		return ""
	}
	entries, err := os.Open(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		return describePathError(err)
	}
	if err := entries.Close(); err != nil {
		return err.Error()
	}
	return ""
}

func describePathError(err error) string {
	switch {
	case os.IsNotExist(err):
		return "does not exist for the agent service"
	case os.IsPermission(err):
		return "permission denied"
	}
	return err.Error()
}

// startTail begins tailing file unless it is already tailed. It returns an
// error when the file exists but cannot be read; a file that vanished
// between the scan and here is left for the next rescan.
func (p *FileTailProbe) startTail(file string) error {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return nil
	}
	if _, exists := p.tailing[file]; exists {
		p.mu.Unlock()
		return nil
	}

	fi, err := statIdentity(file)
	if err != nil {
		p.mu.Unlock()
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%s: %w", describePathError(err), err)
	}
	size := fi.Size()
	opened := fi
	handle, err := tail.OpenFile(file) //nolint:staticcheck // no replacement in nxadm/tail v1.4.11; os.Open lacks the Windows delete-sharing that rotation relies on
	if err != nil {
		p.mu.Unlock()
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("%s: %w", describePathError(err), err)
	}
	fp := fingerprint(file, DefaultFingerprintLength)
	stored, hasStored := p.bookmarks.Get(file)
	offset := resolveStartOffset(stored, hasStored, fp, size, p.config.FromBeginning || p.awaiting[file])
	delete(p.awaiting, file)

	reopened := make(chan reopenEvent)
	cfg := tail.Config{
		ReOpen:        true,
		Follow:        true,
		MustExist:     false,
		CompleteLines: true,
		Logger:        log.New(&reopenSignal{reopened: reopened, quit: p.quit}, "", 0),
		// On Windows a change notification for a file is not delivered
		// while its writer keeps it open: a log such as PRTG's, held open
		// for the life of the service, was never read, without an error
		// (#945). The size is polled there instead.
		Poll: pollsByDefault(runtime.GOOS) || p.polling[file],
	}
	// Tailing from the end seeks to the size just measured rather than to
	// the end at open time, so the offset recorded below is exactly where
	// reading starts.
	if offset < 0 {
		offset = size
	}
	cfg.Location = &tail.SeekInfo{Offset: offset, Whence: 0} // io.SeekStart

	t, err := tail.TailFile(file, cfg)
	if err != nil {
		p.mu.Unlock()
		closeQuietly(handle)
		p.warn().Err(err).Str("file", file).Msg("failed to start tail")
		return fmt.Errorf("failed to start tail: %w", err)
	}
	ts := &tailState{t: t, opened: opened, handle: handle, headFP: fp, done: make(chan struct{})}
	ts.offset.Store(offset)
	ts.committed.Store(offset)
	p.tailing[file] = ts
	p.wg.Add(1)
	p.mu.Unlock()

	// A file that produces no line during the run must still be
	// bookmarked: without an entry, or with the zero offset consume
	// would otherwise persist at stop, the next start reads it again.
	if err := p.bookmarks.Set(file, bookmarkEntry{Offset: offset, Fingerprint: fp}); err != nil {
		p.warn().Err(err).Str("file", file).Msg("persisting bookmark failed")
	}

	p.resumeInsidePEMBlock(file, offset)
	go p.consume(file, ts, offset, fp, reopened)
	p.verifyStartedTail(file, ts)
	return nil
}

// resumeInsidePEMBlock keeps masking a private key the file was in the
// middle of when reading starts at offset: the masking state of a key
// split over records lives in memory, so a restart of the agent between
// its BEGIN and END lines would otherwise send the rest of it in clear.
func (p *FileTailProbe) resumeInsidePEMBlock(file string, offset int64) {
	open, err := pemBlockOpenBefore(file, offset)
	if err != nil {
		p.warn().Err(err).Str("file", file).Msg("could not check for a private key block before the resume offset")
		return
	}
	if !open {
		return
	}
	agentstate.ResumePEMBlock(p.GetName(), map[string]string{"log.file.path": file})
	p.info().Str("file", file).Int64("offset", offset).
		Msg("Resuming inside a private key block: the lines that follow are masked up to its END line")
}

// startupVerifyDelay spaces the two looks verifyStartedTail takes at a new
// tail. It is short against the stall grace on purpose: the case it covers
// is a line written while the library has not yet registered its change
// watch, which the rescan-based check would only repair a minute later.
const startupVerifyDelay = time.Second

// verifyStartedTail covers the window in which nxadm/tail cannot see a
// write: it registers its change watch only after a read reaches the end
// of the file, and a line appended in between raises no event, so on a
// quiet log it waits for the next write however far away. The window opens
// each time the library opens a file, at the start of a tail and again at
// every reopen after a rotation or truncation, so both call this. The tail
// is looked at twice, one verify delay apart; a file that grew while the
// tail read nothing over both looks is restarted at the offset already
// read, so nothing is replayed and nothing is lost. One timer per start or
// reopen, none while the tail runs.
func (p *FileTailProbe) verifyStartedTail(file string, ts *tailState) {
	p.mu.Lock()
	delay := p.verifyDelay
	p.mu.Unlock()
	time.AfterFunc(delay, func() {
		if p.isStopped() || ts.superseded.Load() {
			return
		}
		ts.divergence(file)
		time.AfterFunc(delay, func() {
			if p.isStopped() || ts.superseded.Load() {
				return
			}
			if reason, resume := ts.divergence(file); reason != "" && resume {
				p.restartStalledTail(file, ts, reason, resume)
			}
		})
	})
}

func (p *FileTailProbe) isStopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// tailState is what the probe knows about one running tail beyond the
// tail itself: the file it opened and how far it has read, which is what
// lets the probe notice a tail that no longer follows the file at its path.
type tailState struct {
	t      *tail.Tail
	offset atomic.Int64
	// committed is the offset after the last line whose record has been
	// published. It trails offset while a multiline record is held: the
	// bookmark points before the held lines, so a crash or a restart reads
	// them again rather than losing them.
	committed atomic.Int64

	mu            sync.Mutex
	opened        os.FileInfo
	mismatchSince time.Time
	// vanishedSince records when the path stopped existing, so a deleted
	// glob match is dropped only after stallGrace, not on a single miss.
	vanishedSince time.Time
	// movedSeen is set by a rotation check that found another file at the
	// path; a second check that finds it again restarts the tail.
	movedSeen     bool
	checkedOffset int64

	superseded atomic.Bool

	// handle is this probe's own read handle on the file the tail reads,
	// opened with the sharing mode the tail uses so it never blocks a
	// rotation. When the library moves to the file that replaced it, the
	// handle is the only way left to read what the writer appended to the
	// old one in between. Only the consume goroutine touches it after start.
	handle *os.File

	// headFP is the fingerprint of the first bytes of the file as read, or
	// "" while the file is shorter than the fingerprint window.
	headFP string

	// done is closed when the consume goroutine for this tail has returned.
	done chan struct{}
}

func (ts *tailState) setHead(fp string) {
	ts.mu.Lock()
	ts.headFP = fp
	ts.mu.Unlock()
}

func closeQuietly(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}

// retiredGrace is how long the handle on a rotated file stays open after
// the library has moved on. A writer keeps its old descriptor until it is
// told to reopen (logrotate's postrotate signal), which comes after the
// library has already left the file.
const retiredGrace = 30 * time.Second

// windowsRetiredGrace bounds the same handle on Windows. A file held open,
// even with FILE_SHARE_DELETE, makes a later rename onto its name fail
// there: an application that rotates app.log to app.log.old on every
// rotation would be refused if the probe still held the previous
// app.log.old. The application's own rotation must never be refused, so
// the end of the rotated file is read for a short time and the handle then
// released. One second covers the writes made just before the rename and
// is far below the interval between two rotations of a real log.
const windowsRetiredGrace = time.Second

// windowsRetiredIdle closes the handle earlier than windowsRetiredGrace
// once the rotated file has stopped growing for this long.
const windowsRetiredIdle = retiredPollInterval

// retiredWindow returns how long a rotated file stays open and, when
// non-zero, how long without growth releases it sooner.
func retiredWindow(goos string) (grace, idle time.Duration) {
	if goos == "windows" {
		return windowsRetiredGrace, windowsRetiredIdle
	}
	return retiredGrace, 0
}

// retiredPollInterval spaces the looks at rotated files still in their grace.
const retiredPollInterval = 250 * time.Millisecond

// retiredFile is a rotated file whose end is still being read.
type retiredFile struct {
	f      *os.File
	offset int64
	until  time.Time
	// idle, when non-zero, releases the file once it has not grown for that
	// long; lastGrowth is when it last did.
	idle       time.Duration
	lastGrowth time.Time
}

// drainFrom returns the complete lines of f from offset to its current end,
// and the offset after them. A trailing fragment without a newline is left
// out, as the library leaves it out of a file it follows.
func drainFrom(f *os.File, offset int64) ([]string, int64, error) {
	if f == nil {
		return nil, offset, nil
	}
	r := bufio.NewReader(io.NewSectionReader(f, offset, 1<<62))
	var lines []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return lines, offset, nil
			}
			return lines, offset, err
		}
		offset += int64(len(line))
		lines = append(lines, strings.TrimSuffix(line, "\n"))
	}
}

// markOpened records the file now at path as the one the tail reads.
func (ts *tailState) markOpened(path string) {
	fi, err := statIdentity(path)
	if err != nil {
		return
	}
	ts.mu.Lock()
	ts.opened = fi
	ts.mu.Unlock()
}

// restartedAtStart records that the tail now reads the file at path from its
// first byte and returns the fingerprint at that moment ("" while the new
// file is shorter than the fingerprint window). The offset, the file, and
// the head fingerprint are replaced together: a look taken between the two
// would pair the new file with the offset or hash reached in the old one,
// and a resume at that offset skips or replays the start of the new file.
func (ts *tailState) restartedAtStart(path string) string {
	fi, err := statIdentity(path)
	fp := ""
	if err == nil {
		fp = fingerprint(path, DefaultFingerprintLength)
	}
	ts.mu.Lock()
	ts.offset.Store(0)
	if err == nil {
		ts.opened = fi
	}
	ts.checkedOffset = -1
	ts.headFP = fp
	ts.mu.Unlock()
	return fp
}

// stillOnPath reports whether the file the tail reads is the one at path.
func (ts *tailState) stillOnPath(path string) bool {
	cur, err := os.Stat(path)
	if err != nil {
		return false
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.opened != nil && os.SameFile(ts.opened, cur)
}

// divergence says why the tail no longer follows the file at path, or "".
// resume is true when the tail is still on the right file, so a restart
// can continue at the offset already read instead of from the first byte.
// It never asks the tail: a tail stuck on a rotated file is exactly the
// one that would not answer.
func (ts *tailState) divergence(path string) (reason string, resume bool) {
	cur, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	ts.mu.Lock()
	offset := ts.offset.Load()
	opened := ts.opened
	unchanged := ts.checkedOffset == offset
	ts.checkedOffset = offset
	ts.mu.Unlock()
	if opened != nil && !os.SameFile(opened, cur) {
		return "the path names a different file than the one being read", false
	}
	if cur.Size() < offset && !sameHead(ts, path, cur.Size()) {
		return "the file is shorter than the offset already read", false
	}
	// A file emptied and refilled past the offset between two looks is the
	// same inode, longer than the offset, and indistinguishable by size
	// from an append. Its first bytes are not the ones it had.
	ts.mu.Lock()
	head := ts.headFP
	ts.mu.Unlock()
	if head != "" && cur.Size() >= DefaultFingerprintLength {
		if now := fingerprint(path, DefaultFingerprintLength); now != "" && now != head {
			return "the start of the file changed since it was opened", false
		}
	}
	// An unterminated last line is waiting for its newline, not stalled.
	if cur.Size() > offset && unchanged && holdsCompleteLine(path, offset, cur.Size()) {
		return "the file grew and the tail read nothing of it", true
	}
	return "", false
}

// holdsCompleteLine reports whether path has a '\n' in [from, to).
func holdsCompleteLine(path string, from, to int64) bool {
	f, err := openShared(path)
	if err != nil {
		return true
	}
	defer f.Close()

	limit := to - from
	if limit > maxUnterminatedScan {
		limit = maxUnterminatedScan
	}
	buf := make([]byte, 32<<10)
	r := io.NewSectionReader(f, from, to-from)
	var scanned int64
	for scanned < limit {
		n, err := r.Read(buf)
		if n > 0 {
			if bytes.IndexByte(buf[:n], '\n') >= 0 {
				return true
			}
			scanned += int64(n)
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return true
		}
	}
	return to-from > maxUnterminatedScan && scanned >= maxUnterminatedScan
}

// maxUnterminatedScan bounds the bytes read to find a newline in the
// growth of a file: beyond it the growth is treated as a stall, as before.
const maxUnterminatedScan = 1 << 20

// sameHead says that a size shorter than the offset is a stale one: the
// first bytes of the file are still the ones the tail opened. On Windows a
// writer that keeps the file open with buffered writes can leave the size
// seen by path behind what the tail has read, and restarting from the first
// byte would send the whole file again. A real truncation changes the head,
// or leaves less than a fingerprint window to compare, and still restarts.
func sameHead(ts *tailState, path string, size int64) bool {
	ts.mu.Lock()
	head := ts.headFP
	ts.mu.Unlock()
	if head == "" || size < DefaultFingerprintLength {
		return false
	}
	return fingerprint(path, DefaultFingerprintLength) == head
}

// restartStalledTails restarts every tail that has not followed its file
// (rotated, truncated, or grown without a line read) for longer than the
// grace period: from the first byte when the file changed, at the offset
// already read when it did not. The library signals rotation through a shared
// per-path inotify channel that a second tail on the same path, or a lost
// event, leaves a tail waiting on for good, with no error and no line.
func (p *FileTailProbe) restartStalledTails() {
	type candidate struct {
		file   string
		ts     *tailState
		reason string
		resume bool
	}
	var due []candidate

	p.mu.Lock()
	for file, ts := range p.tailing {
		reason, resume := ts.divergence(file)
		ts.mu.Lock()
		switch {
		case reason == "":
			ts.mismatchSince = time.Time{}
		case ts.mismatchSince.IsZero():
			ts.mismatchSince = time.Now()
		case time.Since(ts.mismatchSince) >= p.stallGrace:
			due = append(due, candidate{file, ts, reason, resume})
		}
		ts.mu.Unlock()
	}
	p.mu.Unlock()

	for _, c := range due {
		p.restartStalledTail(c.file, c.ts, c.reason, c.resume)
	}
}

// consumeExitTimeout bounds how long a restart waits for the replaced
// tail's reader to hand over its last lines. A read blocked on a hung
// mount never returns; the restart then goes ahead and may replay them.
var consumeExitTimeout = 5 * time.Second

func (p *FileTailProbe) restartStalledTail(file string, ts *tailState, reason string, resume bool) {
	// A rotation can land between the look that asked for a resume and
	// here; the offset belongs to the file that was read, not to the one
	// now at the path.
	if resume && !ts.stillOnPath(file) {
		resume = false
	}
	p.mu.Lock()
	if p.stopped || p.tailing[file] != ts {
		p.mu.Unlock()
		return
	}
	delete(p.tailing, file)
	ts.superseded.Store(true)
	p.polling[file] = true
	p.mu.Unlock()

	p.warn().Str("file", file).Str("reason", reason).
		Bool("resume_at_offset", resume).
		Msg("tail does not follow its file; restarting it")

	ts.t.Kill(nil)
	// The library can still hand over lines it had read when it was killed,
	// and the replaced reader publishes them: the offset is taken once that
	// reader has returned, or the new tail starts before them and sends
	// them again.
	timer := time.NewTimer(consumeExitTimeout)
	select {
	case <-ts.done:
		timer.Stop()
	case <-timer.C:
		p.warn().Str("file", file).Dur("waited", consumeExitTimeout).
			Msg("the replaced tail did not stop in time; lines it still hands over may be read twice")
	}
	entry := bookmarkEntry{}
	if resume {
		entry = bookmarkEntry{Offset: ts.committed.Load(), Fingerprint: fingerprint(file, DefaultFingerprintLength)}
	}
	if err := p.bookmarks.Set(file, entry); err != nil {
		p.warn().Err(err).Str("file", file).Msg("persisting bookmark failed")
	}
	if err := p.startTail(file); err != nil {
		p.warn().Err(err).Str("file", file).Msg("restarting stalled tail failed")
	}
}

// reopenSignal turns nxadm/tail's log line announcing a reopen into an
// event. The library reports a rotated or truncated file only through its
// logger, and reads the new file from its first byte without a line to
// say so. The write happens on the tail's own goroutine, which has already
// handed over every line of the previous file (Lines is unbuffered) and
// sends none of the new one until the event is taken: consume sees the
// reopen exactly between the two files.
type reopenSignal struct {
	reopened chan<- reopenEvent
	quit     <-chan struct{}
}

type reopenEvent int

const (
	// eventDraining precedes the library's switch away from a file that
	// was moved or deleted: its handle is still open and at the end of what
	// the library read.
	eventDraining reopenEvent = iota
	eventReopened
)

func (r *reopenSignal) Write(b []byte) (int, error) {
	switch {
	case bytes.HasPrefix(b, []byte("Re-opening moved/deleted file")):
		r.send(eventDraining)
	case bytes.HasPrefix(b, []byte("Successfully reopened")):
		r.send(eventReopened)
	}
	return len(b), nil
}

func (r *reopenSignal) send(ev reopenEvent) {
	select {
	case r.reopened <- ev:
	case <-r.quit:
	}
}

// consume drains one file's tail channel, folds multiline records,
// parses each, publishes it, and periodically persists the offset.
//
// fp is the fingerprint of the file the offset was read from. It is only
// replaced when the tail reports a reopen, never recomputed from the path
// at persist time: by then the path may name a newer file, and pairing the
// old file's offset with the new file's head hash is what let a restart
// resume past the end of the file that replaced it.
func (p *FileTailProbe) consume(file string, ts *tailState, startOffset int64, fp string, reopened <-chan reopenEvent) {
	t := ts.t
	defer p.wg.Done()
	defer close(ts.done)
	var retired []*retiredFile
	defer func() {
		closeQuietly(ts.handle)
		for _, r := range retired {
			closeQuietly(r.f)
		}
	}()

	asm := logparse.NewAssembler(p.config.Multiline, p.config.MaxBytesPerLine)
	probeName := p.GetName()

	lastFlush := time.Now()
	lastOffset := startOffset

	// persist reports whether the bookmark reached the disk. A failed write
	// (on Windows, a rename refused while another handle has the file open)
	// leaves the offset dirty, so the next tick retries it instead of
	// waiting for a line that a quiet file may never write.
	persist := func() bool {
		// Once superseded, the tail that replaced this one owns the bookmark.
		if ts.superseded.Load() {
			return true
		}
		// A file below the fingerprint window has none yet. Once the offset
		// shows the window was read, take it, provided the path still holds
		// at least that many bytes.
		if fp == "" && lastOffset >= DefaultFingerprintLength {
			if fi, err := os.Stat(file); err == nil && fi.Size() >= lastOffset {
				fp = fingerprint(file, DefaultFingerprintLength)
				ts.setHead(fp)
			}
		}
		if err := p.bookmarks.Set(file, bookmarkEntry{Offset: ts.committed.Load(), Fingerprint: fp}); err != nil {
			p.warn().Err(err).Str("file", file).Msg("persisting bookmark failed; retrying at the next flush")
			return false
		}
		return true
	}

	// idle sends a record in progress once the file has been quiet for
	// the flush timeout: without it the last message of a quiet file
	// waited for the next one, possibly days, or for the agent to stop.
	flushTimeout := p.config.Multiline.FlushTimeout
	var idle *time.Timer
	var idleC <-chan time.Time
	armIdle := func() {
		if flushTimeout <= 0 {
			return
		}
		if !asm.Pending() {
			if idle != nil {
				idle.Stop()
			}
			idleC = nil
			return
		}
		if idle == nil {
			idle = time.NewTimer(flushTimeout)
		} else {
			idle.Reset(flushTimeout)
		}
		idleC = idle.C
	}
	defer func() {
		if idle != nil {
			idle.Stop()
		}
	}()

	feed := func(text string, readTime time.Time) int {
		records := asm.AppendRecords(strings.TrimSuffix(text, "\r"))
		for _, logical := range records {
			p.publish(p.config.Parser, logical, readTime, probeName, file)
		}
		armIdle()
		return len(records)
	}

	// pollRetired reads what writers still holding a rotated file appended
	// since the last look, and lets go of files past their grace.
	pollRetired := func() {
		kept := retired[:0]
		for _, r := range retired {
			lines, off, err := drainFrom(r.f, r.offset)
			if err != nil {
				p.warn().Err(err).Str("file", file).Msg("reading the rotated file failed; its last lines may be lost")
			}
			r.offset = off
			now := time.Now()
			for _, l := range lines {
				feed(l, now)
			}
			if len(lines) > 0 {
				r.lastGrowth = now
			}
			if now.After(r.until) || err != nil || (r.idle > 0 && now.Sub(r.lastGrowth) >= r.idle) {
				closeQuietly(r.f)
				continue
			}
			kept = append(kept, r)
		}
		retired = kept
	}
	retiredTicker := time.NewTicker(retiredPollInterval)
	defer retiredTicker.Stop()

	// A burst of lines inside one flush interval used to leave the
	// bookmark at its first line until the next line arrived: a crash
	// meanwhile replayed lines already sent. The ticker persists an
	// offset that moved, whether or not another line follows.
	ticker := time.NewTicker(bookmarkFlushInterval)
	defer ticker.Stop()
	dirty := false
read:
	for {
		var line *tail.Line
		select {
		case ev := <-reopened:
			if ev == eventDraining {
				// The library is about to leave the old file. What the
				// writer appended after the library's last read is still in
				// it and nowhere else, so it is read to the end here, before
				// the library hands over the first line of the new file.
				if ts.handle == nil {
					continue
				}
				lines, off, err := drainFrom(ts.handle, lastOffset)
				if err != nil {
					p.warn().Err(err).Str("file", file).Msg("draining the rotated file failed; its last lines may be lost")
				}
				now := time.Now()
				for _, l := range lines {
					feed(l, now)
				}
				if len(lines) > 0 {
					p.debug().Str("file", file).Int("lines", len(lines)).Msg("drained lines written to the rotated file")
				}
				if ts.handle != nil {
					grace, idle := retiredWindow(runtime.GOOS)
					started := time.Now()
					retired = append(retired, &retiredFile{f: ts.handle, offset: off, until: started.Add(grace), idle: idle, lastGrowth: started})
					ts.handle = nil
				}
				continue
			}
			// The file was rotated or truncated and the tail now reads the
			// new one from its start. Bookmark that at once: until the next
			// line the entry held the previous file's offset, which the
			// periodic flush then paired with the new file's fingerprint,
			// and a restart in between resumed the new file at the old
			// offset, skipping or replaying its lines (#999).
			for _, logical := range asm.FlushRecords() {
				p.publish(p.config.Parser, logical, time.Now(), probeName, file)
			}
			lastOffset = 0
			ts.committed.Store(0)
			if h, err := tail.OpenFile(file); err == nil { //nolint:staticcheck // no replacement in nxadm/tail v1.4.11; os.Open lacks the Windows delete-sharing that rotation relies on
				closeQuietly(ts.handle)
				ts.handle = h
			} else {
				p.debug().Err(err).Str("file", file).Msg("cannot open a drain handle on the new file")
			}
			fp = ts.restartedAtStart(file)
			dirty = !persist()
			lastFlush = time.Now()
			p.verifyStartedTail(file, ts)
			continue
		case <-retiredTicker.C:
			pollRetired()
			continue
		case <-idleC:
			idleC = nil
			for _, logical := range asm.FlushRecords() {
				p.publish(p.config.Parser, logical, time.Now(), probeName, file)
			}
			ts.committed.Store(lastOffset)
			dirty = true
			continue
		case <-ticker.C:
			if dirty {
				dirty = !persist()
				lastFlush = time.Now()
			}
			continue
		case l, ok := <-t.Lines:
			if !ok {
				break read
			}
			line = l
		}
		if line == nil {
			continue
		}
		if line.Err != nil {
			p.debug().Err(line.Err).Str("file", file).Msg("tail line error")
			continue
		}
		if line.SeekInfo.Offset >= 0 && line.SeekInfo.Offset < lastOffset {
			// nxadm/tail resets its own offset to 0 on a size shrink without a
			// reopen event. If we only update lastOffset here, ts.headFP stays
			// the pre-truncation hash; a later fingerprint poll sees a changed
			// file and restarts from 0, re-emitting lines already read. Record
			// the restart state now so the poll compares against this restart.
			for _, logical := range asm.FlushRecords() {
				p.publish(p.config.Parser, logical, time.Now(), probeName, file)
			}
			lastOffset = 0
			ts.committed.Store(0)
			fp = ts.restartedAtStart(file)
			persist()
			lastFlush = time.Now()
		}
		before := lastOffset
		lastOffset = line.SeekInfo.Offset
		ts.offset.Store(lastOffset)
		dirty = true

		readTime := line.Time
		if readTime.IsZero() {
			readTime = time.Now()
		}

		// nxadm/tail splits on "\n" and keeps a trailing "\r" on Windows
		// CRLF files; strip it so bodies/attributes are clean and parsers
		// behave identically across platforms.
		emitted := feed(line.Text, readTime)
		switch {
		case !asm.Pending():
			ts.committed.Store(lastOffset)
		case emitted > 0:
			// This line opened the record now held.
			ts.committed.Store(before)
		}

		if time.Since(lastFlush) >= bookmarkFlushInterval {
			dirty = !persist()
			lastFlush = time.Now()
		}
	}

	// Channel closed (tail stopped): flush any pending multiline record
	// and persist the final offset, unless superseded: the tail that
	// replaces this one reads the held record again from its start.
	cause := t.Wait()
	if ts.superseded.Load() {
		return
	}
	if held := asm.FlushRecords(); len(held) > 0 {
		for _, logical := range held {
			p.publish(p.config.Parser, logical, time.Now(), probeName, file)
		}
		ts.committed.Store(lastOffset)
	}
	persist()
	p.forgetDeadTail(file, ts, cause)
}

// forgetDeadTail drops a tail that ended on its own (the file vanished
// with its directory, a read error) so the next rescan starts a new one.
// Without it the dead tail stays registered and the file is never read
// again until the probe restarts.
func (p *FileTailProbe) forgetDeadTail(file string, ts *tailState, cause error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped || p.tailing[file] != ts {
		return
	}
	delete(p.tailing, file)
	p.fileEmitted.Delete(file)
	p.warn().Err(cause).Str("file", file).Msg("tail ended; retrying on next rescan")
}

// dropVanishedTails stops tails whose path is no longer covered by any
// pattern and no longer exists on disk. A literal path stays followed even
// when missing, because some rotations delete then recreate the file; only
// glob matches that disappeared are abandoned after stallGrace.
func (p *FileTailProbe) dropVanishedTails(kept map[string]bool) {
	var drop []string
	p.mu.Lock()
	for file, ts := range p.tailing {
		if kept[file] {
			ts.mu.Lock()
			ts.vanishedSince = time.Time{}
			ts.mu.Unlock()
			continue
		}
		if _, err := os.Stat(file); err == nil || !os.IsNotExist(err) {
			ts.mu.Lock()
			ts.vanishedSince = time.Time{}
			ts.mu.Unlock()
			continue
		}
		ts.mu.Lock()
		if ts.vanishedSince.IsZero() {
			ts.vanishedSince = time.Now()
			ts.mu.Unlock()
			continue
		}
		vanished := time.Since(ts.vanishedSince) >= p.stallGrace
		ts.mu.Unlock()
		if vanished {
			drop = append(drop, file)
		}
	}
	states := make([]*tailState, len(drop))
	for i, file := range drop {
		states[i] = p.tailing[file]
	}
	p.mu.Unlock()
	for i, file := range drop {
		p.stopVanishedTail(file, states[i])
	}
}

// stopVanishedTail ends the tail of a deleted file and forgets it with its
// counter. Its bookmark entry stays: a file that comes back with the same
// first bytes resumes where it was.
func (p *FileTailProbe) stopVanishedTail(file string, ts *tailState) {
	p.mu.Lock()
	if p.stopped || p.tailing[file] != ts {
		p.mu.Unlock()
		return
	}
	delete(p.tailing, file)
	delete(p.polling, file)
	p.mu.Unlock()
	// superseded stays false: the tail must still publish any multiline
	// record it holds, like a naturally ended tail.
	ts.t.Kill(nil)
	timer := time.NewTimer(consumeExitTimeout)
	defer timer.Stop()
	select {
	case <-ts.done:
	case <-timer.C:
		// A reader stuck past the wait must not write the bookmark of a
		// file recreated at the same path in the meantime.
		ts.superseded.Store(true)
	}
	p.fileEmitted.Delete(file)
	p.info().Str("file", file).Msg("followed file was deleted; no longer followed")
}

func (p *FileTailProbe) publish(pc ParserConfig, r logparse.Record, readTime time.Time, probeName, file string) {
	if r.Truncated {
		p.truncated.Add(1)
	}
	rec, ok := logparse.ParseLine(pc, r.Text, readTime, probeName, ProbeType)
	if !ok {
		p.debug().Str("file", file).Str("line", logparse.Truncate(r.Text, 200)).
			Msg("line did not parse as declared json; skipping")
		return
	}
	if file != "" {
		rec.Attributes["log.file.path"] = file
	}
	if r.Truncated {
		rec.Attributes["senhub.log.truncated"] = "true"
		if rec.TypedAttributes == nil {
			rec.TypedAttributes = make(map[string]any)
		}
		rec.TypedAttributes["senhub.log.truncated"] = true
	}
	rec.TargetStrategies = p.LogTargets()
	agentstate.PublishLog(rec)
	p.emitted.Add(1)
	if file != "" {
		p.fileEmittedCounter(file).Add(1)
	}
}

func (p *FileTailProbe) fileEmittedCounter(file string) *atomic.Uint64 {
	if c, ok := p.fileEmitted.Load(file); ok {
		return c.(*atomic.Uint64)
	}
	c, _ := p.fileEmitted.LoadOrStore(file, new(atomic.Uint64))
	return c.(*atomic.Uint64)
}

// hasGlobMeta reports whether a path pattern contains glob
// metacharacters. A literal path with none is treated as a single file
// to (re)open even before it exists.
func hasGlobMeta(p string) bool {
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '*', '?', '[':
			return true
		}
	}
	return false
}

// String formats the probe for log statements.
func (p *FileTailProbe) String() string {
	return fmt.Sprintf("FileTailProbe{paths=%v, parser=%s}", p.config.Paths, p.config.Parser.Type)
}

// KeepsPartialResults marks the self-metrics returned with an unreadable-path
// error as valid: one bad path must not hide the conduit's own throughput.
func (p *FileTailProbe) KeepsPartialResults() bool { return true }
