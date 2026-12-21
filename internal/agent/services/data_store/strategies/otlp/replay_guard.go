package otlp

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// replayStuckAfter requires repeated at-cap timeouts before a head can yield
// to the file behind it.
const replayStuckAfter = 2

// replayDropReason keeps slow-request drops distinct from retention and
// capacity eviction in the drop counter.
const replayDropReason = "replay_timeout"

// replayTimeoutCap keeps the retry ceiling at least as long as the base
// attempt, including when the configured transport timeout is shorter.
func replayTimeoutCap(exportTimeout time.Duration) time.Duration {
	if exportTimeout < replayExportTimeout {
		return replayExportTimeout
	}
	return exportTimeout
}

// headGuard remembers the current head's consecutive timeouts so only a
// persistently slow file receives longer attempts. A nil guard disables
// guarding for the legacy drain wrappers.
type headGuard struct {
	mu       sync.Mutex
	base     time.Duration
	max      time.Duration
	name     string
	timeouts int
	atCap    int
}

// newHeadGuard normalizes the attempt bounds so every queue starts with a
// usable base timeout and a ceiling no smaller than it.
func newHeadGuard(base, max time.Duration) *headGuard {
	if base <= 0 {
		base = replayExportTimeout
	}
	if max < base {
		max = base
	}
	return &headGuard{base: base, max: max}
}

// attemptTimeout grows only the file that has been timing out, leaving a new
// head at the base timeout.
func (g *headGuard) attemptTimeout(name string) time.Duration {
	if g == nil {
		return replayExportTimeout
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if name != g.name {
		return g.base
	}
	timeout := g.base
	for i := 0; i < g.timeouts && timeout < g.max; i++ {
		if timeout > g.max/2 {
			timeout = g.max
			continue
		}
		timeout *= 2
		if timeout > g.max {
			timeout = g.max
		}
	}
	return timeout
}

// noteTimeout tracks consecutive at-cap attempts, which distinguish a slow
// head from a single unlucky request.
func (g *headGuard) noteTimeout(name string, used time.Duration) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if name != g.name {
		g.name = name
		g.timeouts = 0
		g.atCap = 0
	}
	g.timeouts++
	if used >= g.max {
		g.atCap++
	}
}

// noteDone clears the history after delivery so a later file starts with
// fresh backoff.
func (g *headGuard) noteDone(name string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if name == g.name {
		g.name = ""
		g.timeouts = 0
		g.atCap = 0
	}
}

// stuck reports whether the head has exhausted the at-cap retries needed
// before yielding.
func (g *headGuard) stuck(name string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return name == g.name && g.atCap >= replayStuckAfter
}

// attempts supplies the retry count for the drop warning.
func (g *headGuard) attempts(name string) int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if name != g.name {
		return 0
	}
	return g.timeouts
}

// errReplayTimeout lets the drain recognize a timeout without treating every
// send error as permission to drop.
var errReplayTimeout = errors.New("replay attempt timed out")

// replayTimeoutError preserves both the sentinel and the transport error for
// classification and diagnostics.
type replayTimeoutError struct{ err error }

// Error keeps the transport cause visible in replayer logs.
func (e *replayTimeoutError) Error() string {
	return "replay attempt timed out: " + e.err.Error()
}

// Unwrap exposes both the sentinel and its cause to errors.Is and errors.As.
func (e *replayTimeoutError) Unwrap() []error {
	return []error{errReplayTimeout, e.err}
}

// isReplayTimeout recognizes deadline failures across contexts, gRPC and
// network transports so only actual timeouts advance the guard.
func isReplayTimeout(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if s, ok := status.FromError(err); ok && s.Code() == codes.DeadlineExceeded {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// dropStuck removes a head only after the file behind it was acknowledged,
// proving that the backend is alive rather than generally unavailable.
func (q *diskQueue) dropStuck(name string, attempts int) {
	q.mu.Lock()
	path := filepath.Join(q.dir, name)
	info, _ := os.Stat(path)
	savedAt, units, _ := q.inspect(path)
	if err := os.Remove(path); err != nil {
		q.mu.Unlock()
		return
	}
	if info != nil {
		q.sizeBytes -= info.Size()
	}
	q.records -= units
	if q.sizeBytes < 0 {
		q.sizeBytes = 0
	}
	if q.records < 0 {
		q.records = 0
	}
	if len(q.listLocked()) == 0 {
		q.records, q.sizeBytes = 0, 0
	}
	if q.records == 0 {
		q.oldestAt = time.Time{}
	}
	q.publishLocked()
	q.mu.Unlock()

	agentstate.AddOTLPDropped(replayDropReason, units)
	if q.logger != nil {
		var size int64
		if info != nil {
			size = info.Size()
		}
		event := q.logger.Warn().
			Str("file", name).
			Int("units", units).
			Str("unit", q.unit).
			Int64("bytes", size).
			Int("attempts", attempts)
		if !savedAt.IsZero() {
			event = event.Dur("age", q.now().Sub(savedAt))
		}
		event.Msg(q.label + ": dropped a batch the collector did not acknowledge in time after repeated attempts, while it acknowledged the one behind it")
	}
}

// drainGuarded lets a repeatedly at-cap head yield once so a request behind
// it can prove whether the backend is still acknowledging traffic.
func (q *wireQueue) drainGuarded(guard *headGuard, send func(name string, request []byte, units int) error) (int, error) {
	replayed := 0
	setAside := ""
	files := q.files()
	for i, name := range files {
		request, units, err := q.readRequest(name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // evicted by the size cap or the age sweep meanwhile
			}
			// Corrupt or too-new file: drop it so it can't wedge the queue.
			q.removeFile(name)
			if q.logger != nil {
				q.logger.Warn().Err(err).Str("file", name).Msg(q.label + ": dropping unreadable file")
			}
			continue
		}
		if setAside == "" && i < len(files)-1 && guard.stuck(name) {
			setAside = name
			continue
		}
		switch sendErr := send(name, request, units); {
		case sendErr == nil:
			replayed += units
			agentstate.IncrementOTLPReplayed(q.signal, units)
			q.removeFile(name)
			if setAside != "" {
				n, err := q.settleStuck(guard, setAside, send)
				replayed += n
				setAside = ""
				if err != nil {
					return replayed, err
				}
			}
		case errors.Is(sendErr, errBatchDiscarded):
			q.removeFile(name)
		default:
			return replayed, sendErr
		}
	}
	return replayed, nil
}

// settleStuck gives the set-aside head one final attempt after the file
// behind it was acknowledged.
func (q *wireQueue) settleStuck(guard *headGuard, name string, send func(name string, request []byte, units int) error) (int, error) {
	request, units, err := q.readRequest(name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			guard.noteDone(name)
			return 0, nil
		}
		q.removeFile(name)
		if q.logger != nil {
			q.logger.Warn().Err(err).Str("file", name).Msg(q.label + ": dropping unreadable file")
		}
		guard.noteDone(name)
		return 0, nil
	}
	switch sendErr := send(name, request, units); {
	case sendErr == nil:
		agentstate.IncrementOTLPReplayed(q.signal, units)
		q.removeFile(name)
		return units, nil
	case errors.Is(sendErr, errBatchDiscarded):
		q.removeFile(name)
		return 0, nil
	case errors.Is(sendErr, errReplayTimeout):
		q.dropStuck(name, guard.attempts(name))
		guard.noteDone(name)
		return 0, nil
	default:
		return 0, sendErr
	}
}

// drainGuarded applies the same slow-head yield to log batches without
// changing partial-batch remainder handling.
func (q *logsQueue) drainGuarded(guard *headGuard, send func(name string, records []persistedLogRecord) error) (int, error) {
	replayed := 0
	setAside := ""
	files := q.files()
	for i, name := range files {
		path := filepath.Join(q.dir, name)
		b, err := q.readBatchFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // evicted by the size cap or the age sweep meanwhile
			}
			// Corrupt or too-new file: drop it so it can't wedge the queue.
			q.removeFile(name)
			if q.logger != nil {
				q.logger.Warn().Err(err).Str("file", name).Msg("OTLP logs queue: dropping unreadable file")
			}
			continue
		}
		if setAside == "" && i < len(files)-1 && guard.stuck(name) {
			setAside = name
			continue
		}
		switch sendErr := send(name, b.Records); {
		case sendErr == nil:
			replayed += len(b.Records)
			agentstate.IncrementOTLPLogsReplayed(len(b.Records))
			q.removeFile(name)
			if setAside != "" {
				n, err := q.settleStuck(guard, setAside, send)
				replayed += n
				setAside = ""
				if err != nil {
					return replayed, err
				}
			}
		case errors.Is(sendErr, errBatchDiscarded):
			q.removeFile(name)
		default:
			q.keepRemainder(name, b, sendErr)
			return replayed, sendErr
		}
	}
	return replayed, nil
}

// settleStuck retries a set-aside log batch only after its successor was
// acknowledged, and preserves any remainder on other failures.
func (q *logsQueue) settleStuck(guard *headGuard, name string, send func(name string, records []persistedLogRecord) error) (int, error) {
	path := filepath.Join(q.dir, name)
	b, err := q.readBatchFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			guard.noteDone(name)
			return 0, nil
		}
		q.removeFile(name)
		if q.logger != nil {
			q.logger.Warn().Err(err).Str("file", name).Msg("OTLP logs queue: dropping unreadable file")
		}
		guard.noteDone(name)
		return 0, nil
	}
	switch sendErr := send(name, b.Records); {
	case sendErr == nil:
		units := len(b.Records)
		agentstate.IncrementOTLPLogsReplayed(units)
		q.removeFile(name)
		return units, nil
	case errors.Is(sendErr, errBatchDiscarded):
		q.removeFile(name)
		return 0, nil
	case errors.Is(sendErr, errReplayTimeout):
		q.dropStuck(name, guard.attempts(name))
		guard.noteDone(name)
		return 0, nil
	default:
		q.keepRemainder(name, b, sendErr)
		return 0, sendErr
	}
}

// keepRemainder preserves partially delivered log records when a guarded
// drain stops.
func (q *logsQueue) keepRemainder(name string, b logBatch, sendErr error) {
	var rem *replayRemainderError
	if errors.As(sendErr, &rem) {
		if len(rem.remaining) == 0 {
			q.removeFile(name)
		} else {
			q.rewriteFile(name, b, rem.remaining)
		}
	}
}
