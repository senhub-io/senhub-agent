package probes

import (
	"context"
	"errors"
	"runtime"
	"time"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/types/datapoint"
)

const (
	RunOnceOK      = "ok"
	RunOnceFailed  = "failed"
	RunOnceTimeout = "timeout"
	RunOnceRefused = "refused"

	RefusedUnknownType = "unknown_type"
	RefusedNotTestable = "not_testable"
	RefusedPlatform    = "unsupported_platform"
)

type RunOnceRequest struct {
	Name     string
	Type     string
	Params   map[string]interface{}
	Deadline time.Duration
}

type RunOnceResult struct {
	Status   string
	Reason   string
	Error    string
	Duration time.Duration
	Points   []datapoint.DataPoint

	// Done is closed once nothing of the test runs any more: the
	// collection goroutine has returned and the teardown has finished.
	// RunOnce may return before that when a probe ignores its deadline.
	Done <-chan struct{}
}

type runOnceOutcome struct {
	data []datapoint.DataPoint
	err  error
}

func closedDone() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// RunOnce runs one testable probe synchronously and returns its result. It never schedules probes, provides an entity source, modifies agent state, or produces output.
func RunOnce(ctx context.Context, req RunOnceRequest, baseLogger *logger.Logger) RunOnceResult {
	return runOnceWith(ctx, req, baseLogger, spec.For)
}

func runOnceWith(ctx context.Context, req RunOnceRequest, baseLogger *logger.Logger, lookupSpec func(string) (spec.Probe, bool)) (result RunOnceResult) {
	log := logger.NewModuleLogger(baseLogger, "probe.test")

	constructor, ok := LookupProbeConstructor(req.Type)
	if !ok {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedUnknownType, Done: closedDone()}
	}

	probeSpec, ok := lookupSpec(req.Type)
	if !ok || !probeSpec.Testable {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedNotTestable, Done: closedDone()}
	}
	if !probeSpec.RunsOn(runtime.GOOS) {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedPlatform, Done: closedDone()}
	}

	started := time.Now()
	defer func() {
		result.Duration = time.Since(started)
	}()

	params := make(map[string]interface{}, len(req.Params))
	for key, value := range req.Params {
		params[key] = value
	}

	var probe types.Probe
	var constructorErr error
	buildPanicked := false
	func() {
		defer func() {
			if recover() != nil {
				buildPanicked = true
			}
		}()
		types.CollectParamIssues(func() {
			probe, constructorErr = constructor(params, baseLogger)
		})
	}()
	if buildPanicked {
		return RunOnceResult{Status: RunOnceFailed, Error: "the probe could not be built", Done: closedDone()}
	}
	if constructorErr != nil {
		return RunOnceResult{Status: RunOnceFailed, Error: constructorErr.Error(), Done: closedDone()}
	}

	if named, ok := probe.(interface{ SetName(string) }); ok {
		named.SetName(req.Name)
	}
	if typed, ok := probe.(interface{ SetProbeType(string) }); ok {
		typed.SetProbeType(req.Type)
	}

	if _, ok := probe.(types.ProbeWithCallback); ok {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedNotTestable, Done: closedDone()}
	}
	if _, ok := probe.(types.ListenerProbe); ok {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedNotTestable, Done: closedDone()}
	}
	if !probe.ShouldStart() {
		return RunOnceResult{Status: RunOnceRefused, Reason: RefusedPlatform, Done: closedDone()}
	}

	deadline := req.Deadline
	if deadline <= 0 {
		deadline = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	outcomes := make(chan runOnceOutcome, 1)
	finished := make(chan struct{})
	quit := make(chan struct{})
	done := make(chan struct{})
	result.Done = done

	go func() {
		defer close(finished)
		defer func() {
			if recover() != nil {
				outcomes <- runOnceOutcome{err: errors.New("the probe panicked")}
			}
		}()

		if err := probe.OnStart(quit); err != nil {
			outcomes <- runOnceOutcome{err: err}
			return
		}

		var data []datapoint.DataPoint
		var err error
		if collector, ok := probe.(types.ContextCollector); ok {
			data, err = collector.CollectContext(runCtx)
		} else {
			data, err = probe.Collect()
		}
		outcomes <- runOnceOutcome{data: data, err: err}
	}()

	select {
	case outcome := <-outcomes:
		if outcome.err == nil {
			result.Status = RunOnceOK
			result.Points = (&ProbePoller{Probe: probe}).withIdentityTags(outcome.data)
		} else {
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				result.Status = RunOnceTimeout
			} else {
				result.Status = RunOnceFailed
			}
			result.Error = outcome.err.Error()
		}
	case <-runCtx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			result.Status = RunOnceFailed
			result.Error = "cancelled"
		} else {
			result.Status = RunOnceTimeout
			result.Error = "no result within the deadline"
		}
	}

	runOnceTeardown(probe, req.Type, quit, finished, done, log)
	return result
}

func runOnceTeardown(probe types.Probe, probeType string, quit chan struct{}, finished chan struct{}, done chan struct{}, log *logger.ModuleLogger) {
	close(quit)

	teardownDone := make(chan struct{})
	go func() {
		defer close(teardownDone)
		defer close(done)
		<-finished

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Debug().Str("probe_type", probeType).Msg("probe test teardown: OnShutdown panicked")
			}
		}()
		if err := probe.OnShutdown(shutdownCtx); err != nil {
			log.Debug().Str("probe_type", probeType).Msg("probe test teardown: OnShutdown returned an error")
		}
	}()

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-teardownDone:
	case <-timer.C:
	}
}
