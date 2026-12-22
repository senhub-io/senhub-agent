//go:build linux

package linuxlogs

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

// catchUpTimeout bounds the one-shot (non --follow) journalctl run that
// reads the tail of the previous boot before the follow process starts.
const catchUpTimeout = 2 * time.Minute

// journalReader is the live wrapper around a `journalctl` subprocess
// on Linux. The subprocess runs with --follow so it emits records
// continuously; we drain its stdout line-by-line.
//
// Lifecycle:
//   - newJournalReader: spawn the subprocess + drain goroutine
//   - stop: send SIGTERM, wait briefly, escalate to SIGKILL on
//     deadline. Drain goroutine exits when stdout closes.
type journalReader struct {
	cmd       *exec.Cmd
	stdout    io.ReadCloser
	probeName string
	log       *logger.ModuleLogger
	emitted   *atomic.Uint64
	tracker   *exitTracker
	startedAt time.Time

	// startCursor is the position this reader resumed from, and entries
	// counts what it decoded: together they tell a refused cursor apart
	// from an ordinary death.
	startCursor string
	entries     atomic.Uint64

	wg     sync.WaitGroup
	stopMu sync.Mutex
	done   bool
}

// newJournalReader performs any required catch-up and then spawns
// `journalctl` with the configured flags and starts goroutines draining
// its stdout and stderr. A stop requested before or during catch-up
// returns errStopped without starting the --follow subprocess. Otherwise,
// the subprocess is asynchronous; failures arrive via the drain
// goroutine's logging.
func newJournalReader(quit <-chan struct{}, cfg LinuxLogsProbeConfig, log *logger.ModuleLogger, probeName string, logTargets []string, emitted *atomic.Uint64, cursors *cursorStore) (*journalReader, error) {
	select {
	case <-quit:
		return nil, errStopped
	default:
	}

	startCursor := cursors.current()

	if startCursor != "" {
		// journalctl --follow --after-cursor skips to the current boot
		// when the cursor belongs to an earlier boot: after a reboot the
		// tail of the previous boot would be silently lost. Read that tail
		// first with a one-shot (no --follow) run, then follow from the
		// last cursor it produced.
		if catchUpFromCursor(quit, cfg, log, probeName, logTargets, emitted, cursors, startCursor) {
			return nil, errStopped
		}
	}

	// Do not start following if the stop arrived as the catch-up finished.
	select {
	case <-quit:
		return nil, errStopped
	default:
	}

	// After a catch-up, the position of its last entry: nothing is read twice.
	followCursor := cursors.current()
	args := buildJournalctlArgs(cfg, followCursor)
	cmd := exec.Command("journalctl", args...)
	// Detach the subprocess from our process group so its stdin is
	// completely closed and signals reach only it (not back to us
	// when we sent SIGTERM via the group).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	// stderr piped to a logger so transient warnings ("journalctl: --
	// no entries --" etc.) are visible during debug.
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("start journalctl: %w", err)
	}

	r := &journalReader{
		cmd:         cmd,
		stdout:      stdout,
		probeName:   probeName,
		log:         log,
		emitted:     emitted,
		tracker:     newExitTracker(),
		startedAt:   time.Now(),
		startCursor: followCursor,
	}

	r.wg.Add(2)
	go func() {
		defer r.wg.Done()
		drainReader(bufio.NewReader(stdout), log, probeName, logTargets, emitted, func(cursor string) {
			r.entries.Add(1)
			cursors.note(cursor)
		})
	}()
	go func() {
		defer r.wg.Done()
		drainStderr(bufio.NewReader(stderr), log)
	}()

	// Monitor goroutine: the sole owner of cmd.Wait(). It waits for the
	// drain goroutines first — StdoutPipe/StderrPipe forbid Wait before
	// all reads complete, and the pipes reach EOF exactly when the
	// process exits — then reaps the subprocess and classifies the exit.
	// A death that stop() did not request is flagged unexpected so
	// Collect() can report the probe unhealthy; before this the drain
	// goroutines just returned silently and journalctl death was
	// invisible.
	go func() {
		r.wg.Wait()
		err := r.cmd.Wait()
		stopRequested := func() bool {
			return r.tracker.isStopping() || agentstate.ShuttingDown()
		}
		if expectedAtShutdown(err, stopRequested, shutdownGrace) {
			r.tracker.markStopping()
		}
		r.tracker.recordExit(err)
		if r.tracker.exitedUnexpectedly() {
			log.Error().Err(err).Msg("journalctl subprocess died unexpectedly; linux_logs probe is no longer collecting")
		}
	}()

	log.Info().
		Strs("argv", args).
		Int("pid", cmd.Process.Pid).
		Msg("journalctl subprocess started")
	return r, nil
}

// buildCatchUpArgs returns the journalctl arguments for the one-shot
// catch-up read: the same as buildJournalctlArgs produces, minus the
// "--follow" element.
func buildCatchUpArgs(cfg LinuxLogsProbeConfig, cursor string) []string {
	withFollow := buildJournalctlArgs(cfg, cursor)
	out := make([]string, 0, len(withFollow))
	for _, a := range withFollow {
		if a == "--follow" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// catchUpFromCursor runs a one-shot journalctl (no --follow) from the
// saved cursor so the tail of the previous boot is shipped before the
// follow process takes over. Failures are logged but never fatal: the
// follow process is started regardless. Closing quit cancels the run and
// reports stopped so the caller does not start the follow process; a
// SIGTERM within the shutdown grace is treated as a stop as well.
func catchUpFromCursor(quit <-chan struct{}, cfg LinuxLogsProbeConfig, log *logger.ModuleLogger, probeName string, logTargets []string, emitted *atomic.Uint64, cursors *cursorStore, cursor string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), catchUpTimeout)
	defer cancel()

	go func() {
		select {
		case <-quit:
			cancel()
		case <-ctx.Done():
		}
	}()

	args := buildCatchUpArgs(cfg, cursor)
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

	log.Debug().Strs("args", args).Msg("Reading the journal from the saved position")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		log.Warn().Err(err).Strs("argv", args).Msg("journal catch-up: stdout pipe failed; continuing with --follow")
		return false
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		log.Warn().Err(err).Strs("argv", args).Msg("journal catch-up: stderr pipe failed; continuing with --follow")
		return false
	}

	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		log.Warn().Err(err).Strs("argv", args).Msg("journal catch-up: could not start journalctl; continuing with --follow")
		return false
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		drainStderr(bufio.NewReader(stderr), log)
	}()

	started := time.Now()
	var n uint64
	drainReader(bufio.NewReader(stdout), log, probeName, logTargets, emitted, func(c string) {
		n++
		cursors.note(c)
	})

	waitErr := cmd.Wait()
	wg.Wait()
	if waitErr != nil {
		quitClosed := func() bool {
			select {
			case <-quit:
				return true
			default:
				return false
			}
		}
		// The service manager signals the whole control group, so journalctl
		// can die of SIGTERM just before quit is closed.
		if quitClosed() || expectedAtShutdown(waitErr, quitClosed, shutdownGrace) {
			log.Info().
				Uint64("entries", n).
				Msg("Journal catch-up interrupted by a stop")
			return true
		}
		log.Warn().Err(waitErr).
			Uint64("entries", n).
			Msg("journal catch-up run failed; continuing with --follow")
		return false
	}
	log.Info().
		Uint64("entries", n).
		Dur("took", time.Since(started)).
		Msg("Journal caught up from the saved position")
	return false
}

// drainStderr reads journalctl warnings/errors and surfaces them as
// debug-level log lines. We don't elevate them — journalctl can be
// chatty during boot ("Journal file ... not found") and in normal
// rotation, and those messages are not actionable for an operator.
func drainStderr(r *bufio.Reader, log *logger.ModuleLogger) {
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			log.Debug().Str("source", "journalctl_stderr").Msg(line)
		}
		if err != nil {
			return
		}
	}
}

// stop terminates the journalctl subprocess and waits for the drain
// goroutines to exit. SIGTERM first; if the process hasn't exited
// before the caller's deadline (or 5 s by default) we escalate to
// SIGKILL.
func (r *journalReader) stop(ctx context.Context) error {
	r.stopMu.Lock()
	if r.done {
		r.stopMu.Unlock()
		// The caller saves the journal position as soon as stop returns.
		select {
		case <-r.tracker.waitCh():
			return nil
		case <-ctx.Done():
			return fmt.Errorf("waiting for journal reader to stop: %w", ctx.Err())
		}
	}
	r.done = true
	r.stopMu.Unlock()

	if r.cmd == nil || r.cmd.Process == nil {
		return nil
	}

	// Declare the exit expected before signalling, so the monitor
	// goroutine classifies the resulting death as a requested stop and
	// not an unexpected one.
	r.tracker.markStopping()

	// SIGTERM is the polite shutdown for journalctl --follow.
	_ = r.cmd.Process.Signal(syscall.SIGTERM)

	// Compute a deadline: caller's context wins; otherwise 5s default.
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Second)
	}

	select {
	case <-r.tracker.waitCh():
		// journalctl returns non-zero on signal — that's expected, not
		// a probe failure.
		if err := r.tracker.err(); err != nil {
			r.log.Debug().Err(err).Msg("journalctl exited with non-zero status (expected on signal)")
		}
		return nil
	case <-time.After(time.Until(deadline)):
		_ = r.cmd.Process.Kill()
		// SIGKILL closes the pipes, the drains return and the monitor
		// reaps the process; wait for that so we don't leak it.
		<-r.tracker.waitCh()
		return fmt.Errorf("journalctl did not exit before deadline; killed")
	}
}

// waitCh is closed when the subprocess exit has been recorded — the supervisor
// selects on it to learn the reader died.
func (r *journalReader) waitCh() <-chan struct{} { return r.tracker.waitCh() }

// exitedUnexpectedly reports whether the subprocess died without a stop().
func (r *journalReader) exitedUnexpectedly() bool { return r.tracker.exitedUnexpectedly() }

// uptime is how long the subprocess has been (or was) running. The supervisor
// uses it to distinguish an isolated death from a fast crash-loop.
func (r *journalReader) uptime() time.Duration { return time.Since(r.startedAt) }

// rejectedCursor reports whether journalctl died at once, before reading
// anything, after being started from a saved position: a malformed cursor
// makes it exit immediately. A later death on a quiet journal is an
// ordinary one and keeps the position.
func (r *journalReader) rejectedCursor() bool {
	return r.startCursor != "" && r.tracker.exitedUnexpectedly() && r.entries.Load() == 0 &&
		r.uptime() < cursorRefusalWindow
}

// healthErr reports the reader unhealthy when the journalctl subprocess
// died without a stop() request. Collect() surfaces this so an operator
// sees the probe go unhealthy instead of it silently shipping nothing.
func (r *journalReader) healthErr() error {
	if !r.tracker.exitedUnexpectedly() {
		return nil
	}
	if err := r.tracker.err(); err != nil {
		return fmt.Errorf("journalctl subprocess exited unexpectedly: %w", err)
	}
	return fmt.Errorf("journalctl subprocess exited unexpectedly")
}
