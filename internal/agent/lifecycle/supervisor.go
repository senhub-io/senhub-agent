package lifecycle

import (
	"context"
	"errors"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/logger"
)

var (
	errStillStarting = errors.New("service still starting")
	errStartFailed   = errors.New("service start failed")
)

type startingService struct {
	svc  Service
	done chan struct{}
	err  error
}

func (e *startingService) GetName() string {
	return e.svc.GetName()
}

func (e *startingService) Start(ctx context.Context) error {
	return e.svc.Start(ctx)
}

func (e *startingService) StopBudget() time.Duration {
	return stopBudget(e.svc)
}

// The wait is shorter than the whole stop budget because the entry point
// caps the entire stop; a start that ignores cancellation must still leave
// the outputs time to flush.
func (e *startingService) Shutdown(ctx context.Context) error {
	waitCtx, cancel := context.WithTimeout(ctx, DefaultStopBudget)
	defer cancel()

	select {
	case <-e.done:
	case <-waitCtx.Done():
		return errStillStarting
	}

	if e.err != nil {
		return errStartFailed
	}
	return e.svc.Shutdown(ctx)
}

// Supervisor starts a fixed set of services in order and stops them in
// reverse, giving each its own stop budget.
//
// It owns the run context: Start derives a cancellable context from the
// caller's, hands it to every service, and cancels it in Shutdown before
// the first Shutdown call. Services therefore see cancellation first and
// Shutdown second — the ordering the contract promises, and the reason
// no service needs a quit channel of its own.
//
// A Shutdown that overlaps Start also takes ownership of the service whose
// Start is still running, so that service cannot be missed.
type Supervisor struct {
	logger *logger.ModuleLogger

	mu       sync.Mutex
	started  []Service
	starting *startingService
	stopping bool
	cancel   context.CancelFunc
}

// NewSupervisor builds a supervisor logging under the "lifecycle" module.
func NewSupervisor(baseLogger *logger.Logger) *Supervisor {
	return &Supervisor{logger: logger.NewModuleLogger(baseLogger, "lifecycle")}
}

// Start brings up services in the given order and records the ones that
// came up, so Shutdown never calls a service that failed to start.
//
// A failing service does not abort the sequence: the agent starts what
// it can and reports the failures to the caller, which decides whether
// a partial agent is worth keeping alive. The returned slice is nil when
// everything started.
//
// If Shutdown arrives during the sequence, Start hands any in-flight
// service to Shutdown and returns nil, even after an earlier failure: the
// caller exits the process on start errors, which would cut the stop short.
func (s *Supervisor) Start(ctx context.Context, services ...Service) []error {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.mu.Unlock()

	var errs []error
	stopped := false
	for _, svc := range services {
		s.mu.Lock()
		if s.stopping {
			s.mu.Unlock()
			stopped = true
			break
		}
		entry := &startingService{svc: svc, done: make(chan struct{})}
		s.starting = entry
		s.mu.Unlock()

		s.logger.Debug().Str("service", svc.GetName()).Msg("Starting service")

		err := svc.Start(runCtx)

		s.mu.Lock()
		entry.err = err
		if s.starting == entry {
			s.starting = nil
		}
		if err == nil && !s.stopping {
			s.started = append(s.started, svc)
		}
		stopping := s.stopping
		s.mu.Unlock()
		close(entry.done)

		if stopping {
			s.logger.Debug().
				Str("service", svc.GetName()).
				Err(err).
				Msg("Service start ended during the stop")
			stopped = true
			break
		}

		if err != nil {
			s.logger.Error().
				Str("service", svc.GetName()).
				Err(err).
				Msg("Failed to start service")
			errs = append(errs, err)
			continue
		}

		s.logger.Info().Str("service", svc.GetName()).Msg("Service started")
	}
	if stopped {
		return nil
	}
	return errs
}

// Shutdown cancels the run context, then stops the started services in
// reverse order. A service whose Start is still running is stopped first:
// its Shutdown waits for the start within a shorter bound, then stops it
// if it succeeded or abandons it so the outputs retain time to flush.
// Each service gets a context bounded by its own StopBudget, so a slow
// drain is contained: it can overrun its own budget and still leave every
// later service the full allowance. The caller's ctx remains the outer
// bound — a deadline shorter than a service's budget still wins.
//
// Reverse order matters beyond symmetry: producers (probes) stop before
// the consumer (data store), so the last collected batch reaches a
// strategy that is still accepting.
func (s *Supervisor) Shutdown(ctx context.Context) []error {
	s.mu.Lock()
	s.stopping = true
	starting := s.starting
	s.starting = nil
	cancel := s.cancel
	s.cancel = nil
	started := s.started
	s.started = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	services := make([]Service, len(started), len(started)+1)
	copy(services, started)
	if starting != nil {
		services = append(services, starting)
	}

	var errs []error
	for i := len(services) - 1; i >= 0; i-- {
		svc := services[i]
		budget := stopBudget(svc)

		s.logger.Debug().
			Str("service", svc.GetName()).
			Dur("budget", budget).
			Msg("Shutting down service")

		started := time.Now()
		svcCtx, svcCancel := context.WithTimeout(ctx, budget)
		err := shutdownBounded(svcCtx, svc, s.logger, budget)
		svcCancel()

		if errors.Is(err, errStillStarting) {
			s.logger.Warn().
				Str("service", svc.GetName()).
				Dur("duration", time.Since(started)).
				Msg("Service was still starting when the stop budget for it ran out and was abandoned")
			continue
		}
		if errors.Is(err, errStartFailed) {
			s.logger.Debug().
				Str("service", svc.GetName()).
				Dur("duration", time.Since(started)).
				Msg("Service did not finish starting; nothing to stop")
			continue
		}

		if err != nil {
			// A backend that does not answer in time is not a failed
			// shutdown: the service stopped, within its budget, without
			// delivering what it still held. Reporting it as a failure
			// made a clean stop print "forced to shutdown with error",
			// which reads like a crash in the journal.
			if errors.Is(err, context.DeadlineExceeded) {
				s.logger.Warn().
					Str("service", svc.GetName()).
					Dur("duration", time.Since(started)).
					Err(err).
					Msg("Service stopped without delivering everything it still held: its backend did not answer in time")
				continue
			}
			s.logger.Error().
				Str("service", svc.GetName()).
				Dur("duration", time.Since(started)).
				Err(err).
				Msg("Failed to shut down service")
			errs = append(errs, err)
			continue
		}
		s.logger.Info().
			Str("service", svc.GetName()).
			Dur("duration", time.Since(started)).
			Msg("Service shut down")
	}
	return errs
}

// TotalStopBudget is the wall-clock the supervisor needs at worst to
// stop the given services: every budget spent in full, one after the
// other. The process entry point uses it to size the context it hands
// to Shutdown, so the last service in the sequence is not handed an
// already-expired deadline (the failure mode of the single global
// budget this replaces).
func TotalStopBudget(services ...Service) time.Duration {
	var total time.Duration
	for _, svc := range services {
		total += stopBudget(svc)
	}
	return total
}

// shutdownGrace is how long past its deadline a service may take to
// notice it. A Shutdown that ignores its context would otherwise hold the
// whole stop past what the service manager allows, and the process would
// be killed with nothing flushed.
const shutdownGrace = 250 * time.Millisecond

// shutdownBounded runs svc.Shutdown and stops waiting for it shortly
// after ctx is done. The abandoned call keeps running; the process is
// about to exit.
func shutdownBounded(ctx context.Context, svc Service, log *logger.ModuleLogger, budget time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- svc.Shutdown(ctx) }()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(shutdownGrace):
		log.Warn().
			Str("service", svc.GetName()).
			Dur("budget", budget).
			Msg("Service did not stop within its budget and was abandoned: what it still held is lost")
		return context.DeadlineExceeded
	}
}
