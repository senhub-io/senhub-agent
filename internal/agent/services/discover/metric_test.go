package discover

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTestMetric(read func() ([]Listener, error), applied func() []ProbeTarget, cat Catalog, clk *fakeClock) *UncoveredMetric {
	return &UncoveredMetric{
		readListeners: read,
		appliedProbes: applied,
		cat:           cat,
		localHost:     func() LocalHost { return NewLocalHost("", "", nil) },
		warn:          nil,
		ttl:           60 * time.Second,
		maxAge:        5 * time.Minute,
		now:           clk.Now,
	}
}

func waitUntil(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("condition not met within %v", d)
		}
		time.Sleep(time.Millisecond)
	}
}

func metricCatalog() Catalog {
	return NewCatalog([]CatalogEntry{{Type: "postgresql", DefaultPorts: []uint32{5432}}})
}

var listenersOne = []Listener{{Port: 5432, Transport: "tcp", ProcessVisible: true}}

func TestUncoveredRecomputeComputesValue(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	m := newTestMetric(
		func() ([]Listener, error) { return listenersOne, nil },
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)
	m.recompute()
	v, ok := m.Uncovered()
	if !ok {
		t.Fatalf("ok = false, want true")
	}
	if v != 1 {
		t.Fatalf("v = %d, want 1", v)
	}
}

func TestUncoveredValueNonBlockingAndSingleFlight(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	release := make(chan struct{})
	var calls int32
	m := newTestMetric(
		func() ([]Listener, error) {
			atomic.AddInt32(&calls, 1)
			<-release
			return listenersOne, nil
		},
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, ok := m.Uncovered()
			if ok || v != 0 {
				t.Errorf("during blocked read: got (%d,%v), want (0,false)", v, ok)
			}
		}()
	}
	wg.Wait()

	// The recompute goroutine may not have reached read() yet when wg.Wait
	// returns; wait for it to start. Then settle briefly: if single-flight
	// were broken, every one of the 50 callers would have launched its own
	// recompute and read would be called many times. While read stays
	// blocked, a correct single-flight guard holds the count at exactly 1.
	waitUntil(t, 2*time.Second, func() bool {
		return atomic.LoadInt32(&calls) >= 1
	})
	time.Sleep(50 * time.Millisecond)
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("read calls = %d, want exactly 1 (single-flight)", got)
	}

	close(release)
	waitUntil(t, 2*time.Second, func() bool {
		_, ok := m.Uncovered()
		return ok
	})
	v, ok := m.Uncovered()
	if !ok {
		t.Fatalf("ok = false, want true")
	}
	if v != 1 {
		t.Fatalf("v = %d, want 1", v)
	}
}

func TestUncoveredValueServesWithinTTLNoRecompute(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	var calls int32
	m := newTestMetric(
		func() ([]Listener, error) {
			atomic.AddInt32(&calls, 1)
			return listenersOne, nil
		},
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)
	m.recompute()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("read calls after recompute = %d, want 1", got)
	}
	clk.Advance(30 * time.Second)

	v, ok := m.Uncovered()
	if !ok || v != 1 {
		t.Fatalf("got (%d,%v), want (1,true)", v, ok)
	}
	time.Sleep(20 * time.Millisecond)
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("read calls = %d, want 1 (no recompute within ttl)", got)
	}
}

func TestUncoveredValueRefreshesAfterTTL(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	var calls int32
	m := newTestMetric(
		func() ([]Listener, error) {
			atomic.AddInt32(&calls, 1)
			return listenersOne, nil
		},
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)
	m.recompute()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("read calls after recompute = %d, want 1", got)
	}
	clk.Advance(90 * time.Second)

	v, ok := m.Uncovered()
	if !ok || v != 1 {
		t.Fatalf("got (%d,%v), want (1,true)", v, ok)
	}
	waitUntil(t, 2*time.Second, func() bool {
		return atomic.LoadInt32(&calls) == 2
	})
}

func TestUncoveredValueDropsBeyondMaxAge(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	m := newTestMetric(
		func() ([]Listener, error) { return listenersOne, nil },
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)
	m.recompute()
	clk.Advance(6 * time.Minute)

	v, ok := m.Uncovered()
	if ok {
		t.Fatalf("ok = true, want false beyond maxAge")
	}
	if v != 0 {
		t.Fatalf("v = %d, want 0", v)
	}
}

func TestUncoveredValueKeepsOldValueOnError(t *testing.T) {
	clk := &fakeClock{t: time.Unix(0, 0)}
	var calls int32
	var mu sync.Mutex
	fail := false
	m := newTestMetric(
		func() ([]Listener, error) {
			atomic.AddInt32(&calls, 1)
			mu.Lock()
			f := fail
			mu.Unlock()
			if f {
				return nil, errors.New("boom")
			}
			return listenersOne, nil
		},
		func() []ProbeTarget { return nil },
		metricCatalog(),
		clk,
	)
	m.recompute()

	mu.Lock()
	fail = true
	mu.Unlock()

	clk.Advance(90 * time.Second)
	v, ok := m.Uncovered()
	if !ok || v != 1 {
		t.Fatalf("got (%d,%v), want (1,true)", v, ok)
	}
	waitUntil(t, 2*time.Second, func() bool {
		return atomic.LoadInt32(&calls) == 2
	})
	v, ok = m.Uncovered()
	if !ok || v != 1 {
		t.Fatalf("after failed recompute: got (%d,%v), want (1,true)", v, ok)
	}
}
