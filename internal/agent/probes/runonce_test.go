package probes

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/types/datapoint"
)

type runOnceFakeProbe struct {
	*types.BaseProbe
	startCalls    atomic.Int32
	shutdownCalls atomic.Int32
	refuseStart   bool
	points        []datapoint.DataPoint
	collectErr    error
	collectFn     func() ([]datapoint.DataPoint, error)
	onShutdown    func()
}

func newRunOnceFakeProbe() *runOnceFakeProbe {
	return &runOnceFakeProbe{BaseProbe: &types.BaseProbe{}}
}

func (p *runOnceFakeProbe) ShouldStart() bool {
	return !p.refuseStart
}

func (p *runOnceFakeProbe) GetInterval() time.Duration {
	return time.Second
}

func (p *runOnceFakeProbe) OnStart(chan struct{}) error {
	p.startCalls.Add(1)
	return nil
}

func (p *runOnceFakeProbe) OnShutdown(context.Context) error {
	p.shutdownCalls.Add(1)
	if p.onShutdown != nil {
		p.onShutdown()
	}
	return nil
}

func (p *runOnceFakeProbe) Collect() ([]datapoint.DataPoint, error) {
	if p.collectFn != nil {
		return p.collectFn()
	}
	return p.points, p.collectErr
}

type runOnceListenerProbe struct {
	*runOnceFakeProbe
}

func (p *runOnceListenerProbe) ListenerHealth() error {
	return nil
}

type runOnceContextProbe struct {
	*runOnceFakeProbe
}

func (p *runOnceContextProbe) CollectContext(ctx context.Context) ([]datapoint.DataPoint, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

var runOnceTestSpecs = map[string]spec.Probe{}

func registerRunOnceProbe(t *testing.T, probeType string, testable bool, constructor ProbeConstructor) {
	t.Helper()
	probeConstructors[probeType] = constructor
	runOnceTestSpecs[probeType] = spec.Probe{Type: probeType, Testable: testable}
	t.Cleanup(func() {
		delete(probeConstructors, probeType)
		delete(runOnceTestSpecs, probeType)
	})
}

func runOnceForTest(t *testing.T, req RunOnceRequest) RunOnceResult {
	t.Helper()
	lookupSpec := func(probeType string) (spec.Probe, bool) {
		probeSpec, ok := runOnceTestSpecs[probeType]
		return probeSpec, ok
	}
	return runOnceWith(context.Background(), req, logger.NewLogger(&cliArgs.ParsedArgs{}), lookupSpec)
}

func runOnceHasTag(point datapoint.DataPoint, key, value string) bool {
	for _, tag := range point.Tags {
		if tag.Key == key && tag.Value == value {
			return true
		}
	}
	return false
}

func waitForRunOnceShutdown(t *testing.T, probe *runOnceFakeProbe) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for probe.shutdownCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := probe.shutdownCalls.Load(); got != 1 {
		t.Fatalf("OnShutdown calls = %d, want 1", got)
	}
}

func TestRunOnceOKAddsIdentityTagsAndRunsLifecycleOnce(t *testing.T) {
	const probeType = "runonce_test_ok"
	probe := newRunOnceFakeProbe()
	probe.points = []datapoint.DataPoint{
		{Name: "first", Value: 1},
		{Name: "second", Value: 2},
	}
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	result := runOnceForTest(t, RunOnceRequest{
		Name:     "example",
		Type:     probeType,
		Deadline: time.Second,
	})
	if result.Status != RunOnceOK {
		t.Fatalf("status = %q, error = %q; want %q", result.Status, result.Error, RunOnceOK)
	}
	if len(result.Points) != 2 {
		t.Fatalf("points = %d, want 2", len(result.Points))
	}
	for _, point := range result.Points {
		if !runOnceHasTag(point, "probe_name", "example") {
			t.Errorf("point %q has no probe_name tag: %#v", point.Name, point.Tags)
		}
		if !runOnceHasTag(point, "probe_type", probeType) {
			t.Errorf("point %q has no probe_type tag: %#v", point.Name, point.Tags)
		}
	}
	if got := probe.startCalls.Load(); got != 1 {
		t.Errorf("OnStart calls = %d, want 1", got)
	}
	waitForRunOnceShutdown(t, probe)
}

func TestRunOnceDoesNotModifyCallerParams(t *testing.T) {
	const probeType = "runonce_test_params"
	registerRunOnceProbe(t, probeType, true, func(params map[string]interface{}, _ *logger.Logger) (types.Probe, error) {
		params["existing"] = "changed"
		params["added"] = "new"
		return newRunOnceFakeProbe(), nil
	})

	params := map[string]interface{}{"existing": "original"}
	result := runOnceForTest(t, RunOnceRequest{Type: probeType, Params: params, Deadline: time.Second})
	if result.Status != RunOnceOK {
		t.Fatalf("status = %q, error = %q; want %q", result.Status, result.Error, RunOnceOK)
	}
	if got := params["existing"]; got != "original" {
		t.Errorf("caller param changed to %#v", got)
	}
	if _, exists := params["added"]; exists {
		t.Error("constructor added a key to the caller's map")
	}
}

func TestRunOnceRefusesUnknownType(t *testing.T) {
	result := runOnceForTest(t, RunOnceRequest{Type: "runonce_test_unknown"})
	if result.Status != RunOnceRefused || result.Reason != RefusedUnknownType {
		t.Fatalf("result = %#v, want refused/%q", result, RefusedUnknownType)
	}
}

func TestRunOnceRefusesNotTestableSpec(t *testing.T) {
	const probeType = "runonce_test_not_testable"
	registerRunOnceProbe(t, probeType, false, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return newRunOnceFakeProbe(), nil
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType})
	if result.Status != RunOnceRefused || result.Reason != RefusedNotTestable {
		t.Fatalf("result = %#v, want refused/%q", result, RefusedNotTestable)
	}
}

func TestRunOnceRefusesListenerProbe(t *testing.T) {
	const probeType = "runonce_test_listener"
	probe := &runOnceListenerProbe{runOnceFakeProbe: newRunOnceFakeProbe()}
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType})
	if result.Status != RunOnceRefused || result.Reason != RefusedNotTestable {
		t.Fatalf("result = %#v, want refused/%q", result, RefusedNotTestable)
	}
	if got := probe.startCalls.Load(); got != 0 {
		t.Errorf("OnStart calls = %d, want 0", got)
	}
	if got := probe.shutdownCalls.Load(); got != 0 {
		t.Errorf("OnShutdown calls = %d, want 0", got)
	}
}

func TestRunOnceConstructorError(t *testing.T) {
	const probeType = "runonce_test_constructor_error"
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return nil, errors.New("constructor failed")
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType})
	if result.Status != RunOnceFailed || result.Error != "constructor failed" {
		t.Fatalf("result = %#v, want failed with constructor error", result)
	}
}

func TestRunOnceConstructorPanic(t *testing.T) {
	const probeType = "runonce_test_constructor_panic"
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		panic("constructor panic")
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType})
	if result.Status != RunOnceFailed || result.Error != "the probe could not be built" {
		t.Fatalf("result = %#v, want recovered constructor failure", result)
	}
}

func TestRunOnceCollectErrorReturnsNoPoints(t *testing.T) {
	const probeType = "runonce_test_collect_error"
	probe := newRunOnceFakeProbe()
	probe.points = []datapoint.DataPoint{{Name: "unused", Value: 1}}
	probe.collectErr = errors.New("collect failed")
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType, Deadline: time.Second})
	if result.Status != RunOnceFailed || result.Error != "collect failed" {
		t.Fatalf("result = %#v, want failed with collect error", result)
	}
	if len(result.Points) != 0 {
		t.Fatalf("points = %d, want 0", len(result.Points))
	}
}

func TestRunOnceContextCollectorDeadline(t *testing.T) {
	const probeType = "runonce_test_context_timeout"
	probe := &runOnceContextProbe{runOnceFakeProbe: newRunOnceFakeProbe()}
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	started := time.Now()
	result := runOnceForTest(t, RunOnceRequest{Type: probeType, Deadline: 50 * time.Millisecond})
	elapsed := time.Since(started)
	if result.Status != RunOnceTimeout {
		t.Fatalf("status = %q, error = %q; want %q", result.Status, result.Error, RunOnceTimeout)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("RunOnce took %s, want less than 2s", elapsed)
	}
}

func TestRunOnceShutdownWaitsForBlockingCollect(t *testing.T) {
	const probeType = "runonce_test_collect_order"
	probe := newRunOnceFakeProbe()
	var mu sync.Mutex
	var order []string
	record := func(event string) {
		mu.Lock()
		order = append(order, event)
		mu.Unlock()
	}
	probe.collectFn = func() ([]datapoint.DataPoint, error) {
		record("collect_start")
		time.Sleep(300 * time.Millisecond)
		record("collect_end")
		return nil, nil
	}
	probe.onShutdown = func() {
		record("shutdown")
	}
	registerRunOnceProbe(t, probeType, true, func(map[string]interface{}, *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	result := runOnceForTest(t, RunOnceRequest{Type: probeType, Deadline: 50 * time.Millisecond})
	if result.Status != RunOnceTimeout {
		t.Fatalf("status = %q, error = %q; want %q", result.Status, result.Error, RunOnceTimeout)
	}

	mu.Lock()
	gotOrder := slices.Clone(order)
	mu.Unlock()
	wantOrder := []string{"collect_start", "collect_end", "shutdown"}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("ordering = %v, want %v", gotOrder, wantOrder)
	}
}

func TestRunOnceDoneClosesAfterTeardown(t *testing.T) {
	probe := newRunOnceFakeProbe()
	probe.collectFn = func() ([]datapoint.DataPoint, error) {
		time.Sleep(300 * time.Millisecond)
		return nil, nil
	}

	const probeType = "runonce_done_after_teardown"
	registerRunOnceProbe(t, probeType, true, func(_ map[string]interface{}, _ *logger.Logger) (types.Probe, error) {
		return probe, nil
	})

	result := runOnceForTest(t, RunOnceRequest{
		Type:     probeType,
		Deadline: 50 * time.Millisecond,
	})
	if result.Status != RunOnceTimeout {
		t.Fatalf("RunOnce status = %q, want %q", result.Status, RunOnceTimeout)
	}

	select {
	case <-result.Done:
	case <-time.After(2 * time.Second):
		t.Fatal("Done was not closed within 2 seconds")
	}

	if calls := probe.shutdownCalls.Load(); calls != 1 {
		t.Fatalf("OnShutdown calls when Done closed = %d, want 1", calls)
	}
}

func TestRunOnceDoneClosedOnRefusal(t *testing.T) {
	result := runOnceForTest(t, RunOnceRequest{Type: "runonce_done_unknown_type"})
	if result.Status != RunOnceRefused {
		t.Fatalf("RunOnce status = %q, want %q", result.Status, RunOnceRefused)
	}

	select {
	case <-result.Done:
	default:
		t.Fatal("Done is not closed on refusal")
	}
}
