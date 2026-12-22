package lifecycle

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

type eventRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *eventRecorder) add(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *eventRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *eventRecorder) count(event string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, candidate := range r.events {
		if candidate == event {
			count++
		}
	}
	return count
}

type scriptedService struct {
	name     string
	budget   time.Duration
	start    func(context.Context) error
	recorder *eventRecorder

	mu             sync.Mutex
	shutdownCtxErr error
}

func newScriptedService(name string, budget time.Duration, recorder *eventRecorder, start func(context.Context) error) *scriptedService {
	return &scriptedService{
		name:     name,
		budget:   budget,
		start:    start,
		recorder: recorder,
	}
}

func (s *scriptedService) GetName() string {
	return s.name
}

func (s *scriptedService) Start(ctx context.Context) error {
	s.recorder.add("start:" + s.name)
	var err error
	if s.start != nil {
		err = s.start(ctx)
	}
	if err == nil {
		s.recorder.add("started:" + s.name)
	}
	return err
}

func (s *scriptedService) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.shutdownCtxErr = ctx.Err()
	s.mu.Unlock()
	s.recorder.add("stop:" + s.name)
	return nil
}

func (s *scriptedService) StopBudget() time.Duration {
	return s.budget
}

func (s *scriptedService) shutdownContextError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shutdownCtxErr
}

func newTestSupervisor() *Supervisor {
	return NewSupervisor(logger.NewLogger(&cliArgs.ParsedArgs{}))
}

func waitForSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-signal:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", description)
	}
}

func waitForErrors(t *testing.T, result <-chan []error, timeout time.Duration, description string) []error {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case errs := <-result:
		return errs
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", description)
		return nil
	}
}

func requireNoErrors(t *testing.T, errs []error) {
	t.Helper()
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func requireEvents(t *testing.T, recorder *eventRecorder, want ...string) {
	t.Helper()
	got := recorder.snapshot()
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
}

func TestShutdownDuringStartStopsTheStartingServiceFirst(t *testing.T) {
	recorder := &eventRecorder{}
	entered := make(chan struct{})
	outputs := newScriptedService("outputs", 0, recorder, nil)
	probes := newScriptedService("probes", 0, recorder, func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return nil
	})
	late := newScriptedService("late", 0, recorder, nil)
	supervisor := newTestSupervisor()

	startResult := make(chan []error, 1)
	go func() {
		startResult <- supervisor.Start(context.Background(), outputs, probes, late)
	}()

	waitForSignal(t, entered, "probes to enter Start")
	shutdownResult := make(chan []error, 1)
	go func() {
		shutdownResult <- supervisor.Shutdown(context.Background())
	}()

	requireNoErrors(t, waitForErrors(t, shutdownResult, 2*time.Second, "Shutdown"))
	requireNoErrors(t, waitForErrors(t, startResult, 2*time.Second, "Start"))
	requireEvents(t, recorder,
		"start:outputs",
		"started:outputs",
		"start:probes",
		"started:probes",
		"stop:probes",
		"stop:outputs",
	)
}

func TestShutdownDoesNotWaitForeverForAStuckStart(t *testing.T) {
	recorder := &eventRecorder{}
	entered := make(chan struct{})
	release := make(chan struct{})
	outputs := newScriptedService("outputs", 0, recorder, nil)
	probes := newScriptedService("probes", 100*time.Millisecond, recorder, func(ctx context.Context) error {
		close(entered)
		<-release
		return nil
	})
	supervisor := newTestSupervisor()

	startResult := make(chan []error, 1)
	t.Cleanup(func() {
		close(release)
		waitForErrors(t, startResult, 2*time.Second, "Start after releasing the stuck service")
	})
	go func() {
		startResult <- supervisor.Start(context.Background(), outputs, probes)
	}()

	waitForSignal(t, entered, "probes to enter Start")
	shutdownResult := make(chan []error, 1)
	go func() {
		shutdownResult <- supervisor.Shutdown(context.Background())
	}()

	requireNoErrors(t, waitForErrors(t, shutdownResult, 2*time.Second, "Shutdown with a stuck Start"))
	if count := recorder.count("stop:probes"); count != 0 {
		t.Fatalf("stop:probes occurred %d times, want none", count)
	}
	if count := recorder.count("stop:outputs"); count != 1 {
		t.Fatalf("stop:outputs occurred %d times, want exactly one", count)
	}
	if err := outputs.shutdownContextError(); err != nil {
		t.Fatalf("outputs Shutdown context error = %v, want nil", err)
	}
}

func TestStartCancelledByShutdownIsNotShutDown(t *testing.T) {
	recorder := &eventRecorder{}
	entered := make(chan struct{})
	outputs := newScriptedService("outputs", 0, recorder, nil)
	probes := newScriptedService("probes", 0, recorder, func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	})
	supervisor := newTestSupervisor()

	startResult := make(chan []error, 1)
	go func() {
		startResult <- supervisor.Start(context.Background(), outputs, probes)
	}()

	waitForSignal(t, entered, "probes to enter Start")
	shutdownResult := make(chan []error, 1)
	go func() {
		shutdownResult <- supervisor.Shutdown(context.Background())
	}()

	requireNoErrors(t, waitForErrors(t, startResult, 2*time.Second, "Start"))
	requireNoErrors(t, waitForErrors(t, shutdownResult, 2*time.Second, "Shutdown"))
	if count := recorder.count("stop:probes"); count != 0 {
		t.Fatalf("stop:probes occurred %d times, want none", count)
	}
	if count := recorder.count("stop:outputs"); count != 1 {
		t.Fatalf("stop:outputs occurred %d times, want exactly one", count)
	}
}

func TestStartAfterShutdownStartsNothing(t *testing.T) {
	recorder := &eventRecorder{}
	service := newScriptedService("service", 0, recorder, nil)
	supervisor := newTestSupervisor()

	shutdownResult := make(chan []error, 1)
	go func() {
		shutdownResult <- supervisor.Shutdown(context.Background())
	}()
	requireNoErrors(t, waitForErrors(t, shutdownResult, 2*time.Second, "Shutdown"))

	startResult := make(chan []error, 1)
	go func() {
		startResult <- supervisor.Start(context.Background(), service)
	}()
	requireNoErrors(t, waitForErrors(t, startResult, 2*time.Second, "Start"))
	requireEvents(t, recorder)
}

func TestFailedStartIsStillReported(t *testing.T) {
	recorder := &eventRecorder{}
	startErr := errors.New("start failed")
	first := newScriptedService("first", 0, recorder, nil)
	failed := newScriptedService("failed", 0, recorder, func(context.Context) error {
		return startErr
	})
	third := newScriptedService("third", 0, recorder, nil)
	supervisor := newTestSupervisor()

	startResult := make(chan []error, 1)
	go func() {
		startResult <- supervisor.Start(context.Background(), first, failed, third)
	}()
	startErrs := waitForErrors(t, startResult, 2*time.Second, "Start")
	if len(startErrs) != 1 || !errors.Is(startErrs[0], startErr) {
		t.Fatalf("Start errors = %v, want only %v", startErrs, startErr)
	}

	shutdownResult := make(chan []error, 1)
	go func() {
		shutdownResult <- supervisor.Shutdown(context.Background())
	}()
	requireNoErrors(t, waitForErrors(t, shutdownResult, 2*time.Second, "Shutdown"))
	requireEvents(t, recorder,
		"start:first",
		"started:first",
		"start:failed",
		"start:third",
		"started:third",
		"stop:third",
		"stop:first",
	)
}

func TestConcurrentStartAndShutdown(t *testing.T) {
	for iteration := 0; iteration < 200; iteration++ {
		recorder := &eventRecorder{}
		services := []Service{
			newScriptedService("first", 0, recorder, nil),
			newScriptedService("second", 0, recorder, nil),
			newScriptedService("third", 0, recorder, nil),
		}
		supervisor := newTestSupervisor()
		startResult := make(chan []error, 1)
		shutdownResult := make(chan []error, 1)

		go func() {
			startResult <- supervisor.Start(context.Background(), services...)
		}()
		go func() {
			shutdownResult <- supervisor.Shutdown(context.Background())
		}()

		timer := time.NewTimer(5 * time.Second)
		for startResult != nil || shutdownResult != nil {
			select {
			case <-startResult:
				startResult = nil
			case <-shutdownResult:
				shutdownResult = nil
			case <-timer.C:
				t.Fatalf("iteration %d: Start and Shutdown did not both return within 5s", iteration)
			}
		}
		timer.Stop()

		for _, service := range services {
			name := service.GetName()
			started := recorder.count("started:" + name)
			stopped := recorder.count("stop:" + name)
			if started > 1 {
				t.Fatalf("iteration %d: %s has %d started events, want at most one", iteration, name, started)
			}
			if started == 1 && stopped != 1 {
				t.Fatalf("iteration %d: %s has one started event and %d stop events, want exactly one", iteration, name, stopped)
			}
			if started == 0 && stopped != 0 {
				t.Fatalf("iteration %d: %s has no started event and %d stop events, want none", iteration, name, stopped)
			}
		}
	}
}
