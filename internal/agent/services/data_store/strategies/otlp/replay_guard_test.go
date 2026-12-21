package otlp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
)

func TestHeadGuard_TimeoutGrowsThenStuck(t *testing.T) {
	g := newHeadGuard(10*time.Millisecond, 40*time.Millisecond)
	if got := g.attemptTimeout("a"); got != 10*time.Millisecond {
		t.Fatalf("first timeout = %v, want 10ms", got)
	}
	g.noteTimeout("a", 10*time.Millisecond)
	if got := g.attemptTimeout("a"); got != 20*time.Millisecond {
		t.Fatalf("second timeout = %v, want 20ms", got)
	}
	g.noteTimeout("a", 20*time.Millisecond)
	if got := g.attemptTimeout("a"); got != 40*time.Millisecond {
		t.Fatalf("third timeout = %v, want 40ms", got)
	}
	g.noteTimeout("a", 40*time.Millisecond)
	if got := g.attemptTimeout("a"); got != 40*time.Millisecond {
		t.Fatalf("capped timeout = %v, want 40ms", got)
	}
	if g.stuck("a") {
		t.Fatal("head stuck after only one attempt at cap")
	}
	g.noteTimeout("a", 40*time.Millisecond)
	if !g.stuck("a") {
		t.Fatal("head not stuck after two attempts at cap")
	}
	if got := g.attempts("a"); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
	if got := g.attemptTimeout("b"); got != 10*time.Millisecond {
		t.Fatalf("other file timeout = %v, want 10ms", got)
	}
	if g.stuck("b") {
		t.Fatal("other file reported stuck")
	}
	g.noteTimeout("b", 10*time.Millisecond)
	if g.stuck("a") {
		t.Fatal("previous head remained stuck after name change")
	}
	if got := g.attemptTimeout("a"); got != 10*time.Millisecond {
		t.Fatalf("previous head timeout = %v, want base 10ms", got)
	}
	g.noteDone("b")
	if got := g.attemptTimeout("b"); got != 10*time.Millisecond {
		t.Fatalf("completed file timeout = %v, want base 10ms", got)
	}

	var nilGuard *headGuard
	if got := nilGuard.attemptTimeout("a"); got != replayExportTimeout {
		t.Fatalf("nil guard timeout = %v, want %v", got, replayExportTimeout)
	}
	if nilGuard.stuck("a") {
		t.Fatal("nil guard reported stuck")
	}
	if got := nilGuard.attempts("a"); got != 0 {
		t.Fatalf("nil guard attempts = %d, want 0", got)
	}
	nilGuard.noteTimeout("a", time.Millisecond)
	nilGuard.noteDone("a")

	if got := newHeadGuard(20*time.Millisecond, 5*time.Millisecond).attemptTimeout("x"); got != 20*time.Millisecond {
		t.Fatalf("timeout with max below base = %v, want 20ms", got)
	}
}

func TestReplayTimeoutCap(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "zero", in: 0, want: replayExportTimeout},
		{name: "below base", in: 2 * time.Second, want: replayExportTimeout},
		{name: "above base", in: 60 * time.Second, want: 60 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := replayTimeoutCap(tt.in); got != tt.want {
				t.Fatalf("replayTimeoutCap(%v) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

type replayTestNetError struct{}

func (replayTestNetError) Error() string   { return "network timeout" }
func (replayTestNetError) Timeout() bool   { return true }
func (replayTestNetError) Temporary() bool { return true }

var _ net.Error = replayTestNetError{}

func TestIsReplayTimeout(t *testing.T) {
	expiredCtx, cancel := context.WithTimeout(context.Background(), -time.Millisecond)
	defer cancel()
	liveCtx := context.Background()

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "nil error", ctx: liveCtx, err: nil, want: false},
		{name: "expired context", ctx: expiredCtx, err: errors.New("any error"), want: true},
		{name: "wrapped deadline", ctx: liveCtx, err: fmt.Errorf("post: %w", context.DeadlineExceeded), want: true},
		{name: "gRPC deadline", ctx: liveCtx, err: status.Error(codes.DeadlineExceeded, "x"), want: true},
		{name: "gRPC unavailable", ctx: liveCtx, err: status.Error(codes.Unavailable, "x"), want: false},
		{name: "network timeout", ctx: liveCtx, err: replayTestNetError{}, want: true},
		{name: "refused", ctx: liveCtx, err: errors.New("refused"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isReplayTimeout(tt.ctx, tt.err); got != tt.want {
				t.Fatalf("isReplayTimeout() = %v, want %v", got, tt.want)
			}
		})
	}

	timeoutErr := &replayTimeoutError{err: io.EOF}
	if !errors.Is(timeoutErr, errReplayTimeout) {
		t.Fatal("replayTimeoutError does not match errReplayTimeout")
	}
	if !errors.Is(timeoutErr, io.EOF) {
		t.Fatal("replayTimeoutError does not unwrap its cause")
	}
}

// fakeSend simulates backend outcomes without waiting for the attempt timeout.
func fakeSend(guard *headGuard, slow func(name string, request []byte, timeout time.Duration) bool) (func(name string, request []byte, units int) error, *[]string, map[string]int) {
	delivered := []string{}
	attempts := map[string]int{}
	send := func(name string, request []byte, units int) error {
		timeout := guard.attemptTimeout(name)
		payload := string(request)
		attempts[payload]++
		if slow(name, request, timeout) {
			guard.noteTimeout(name, timeout)
			return &replayTimeoutError{err: context.DeadlineExceeded}
		}
		guard.noteDone(name)
		delivered = append(delivered, payload)
		return nil
	}
	return send, &delivered, attempts
}

func TestWireQueue_StuckHeadIsDroppedOnceTheNextIsAcked(t *testing.T) {
	q := newWireQueue(metricsQueueKind, t.TempDir(), 0, testModuleLogger(t))
	for _, item := range []struct {
		payload string
		units   int
	}{{"head", 5}, {"b", 1}, {"c", 1}} {
		if err := q.enqueue([]byte(item.payload), item.units); err != nil {
			t.Fatalf("enqueue %q: %v", item.payload, err)
		}
	}

	guard := newHeadGuard(time.Millisecond, 4*time.Millisecond)
	send, delivered, attempts := fakeSend(guard, func(_ string, request []byte, _ time.Duration) bool {
		return string(request) == "head"
	})
	before := droppedBy(replayDropReason)
	for pass := 1; pass <= 10 && len(q.files()) > 0; pass++ {
		if pass == 5 && len(*delivered) != 0 {
			t.Fatalf("delivered before fifth pass: %v", *delivered)
		}
		_, _ = q.drainGuarded(guard, send)
	}

	if got := q.files(); len(got) != 0 {
		t.Fatalf("files remaining = %v, want none", got)
	}
	if want := []string{"b", "c"}; !reflect.DeepEqual(*delivered, want) {
		t.Fatalf("delivered = %v, want %v", *delivered, want)
	}
	if got := attempts["head"]; got != 5 {
		t.Fatalf("head attempts = %d, want 5", got)
	}
	if got := droppedBy(replayDropReason) - before; got != 5 {
		t.Fatalf("dropped units delta = %d, want 5", got)
	}
	if units, _ := q.pending(); units != 0 {
		t.Fatalf("pending units = %d, want 0", units)
	}
}

func TestWireQueue_DownBackendDropsNothing(t *testing.T) {
	q := newWireQueue(metricsQueueKind, t.TempDir(), 0, testModuleLogger(t))
	for _, item := range []struct {
		payload string
		units   int
	}{{"head", 5}, {"b", 1}, {"c", 1}} {
		if err := q.enqueue([]byte(item.payload), item.units); err != nil {
			t.Fatalf("enqueue %q: %v", item.payload, err)
		}
	}

	guard := newHeadGuard(time.Millisecond, 4*time.Millisecond)
	send, delivered, _ := fakeSend(guard, func(_ string, _ []byte, _ time.Duration) bool { return true })
	before := droppedBy(replayDropReason)
	for pass := 0; pass < 20; pass++ {
		_, _ = q.drainGuarded(guard, send)
	}

	if got := len(q.files()); got != 3 {
		t.Fatalf("files remaining = %d, want 3", got)
	}
	if got := droppedBy(replayDropReason) - before; got != 0 {
		t.Fatalf("dropped units delta = %d, want 0", got)
	}
	if len(*delivered) != 0 {
		t.Fatalf("delivered = %v, want none", *delivered)
	}
}

func TestWireQueue_SlowHeadWithinCapIsDelivered(t *testing.T) {
	q := newWireQueue(metricsQueueKind, t.TempDir(), 0, testModuleLogger(t))
	for _, item := range []struct {
		payload string
		units   int
	}{{"head", 5}, {"b", 1}, {"c", 1}} {
		if err := q.enqueue([]byte(item.payload), item.units); err != nil {
			t.Fatalf("enqueue %q: %v", item.payload, err)
		}
	}

	guard := newHeadGuard(time.Millisecond, 4*time.Millisecond)
	send, delivered, _ := fakeSend(guard, func(_ string, request []byte, timeout time.Duration) bool {
		return string(request) == "head" && timeout < 4*time.Millisecond
	})
	before := droppedBy(replayDropReason)
	for pass := 0; pass < 10 && len(q.files()) > 0; pass++ {
		_, _ = q.drainGuarded(guard, send)
	}

	if want := []string{"head", "b", "c"}; !reflect.DeepEqual(*delivered, want) {
		t.Fatalf("delivered = %v, want %v", *delivered, want)
	}
	if got := droppedBy(replayDropReason) - before; got != 0 {
		t.Fatalf("dropped units delta = %d, want 0", got)
	}
	if got := q.files(); len(got) != 0 {
		t.Fatalf("files remaining = %v, want none", got)
	}
}

func TestWireQueue_StuckHeadAloneIsKept(t *testing.T) {
	q := newWireQueue(metricsQueueKind, t.TempDir(), 0, testModuleLogger(t))
	if err := q.enqueue([]byte("head"), 5); err != nil {
		t.Fatalf("enqueue head: %v", err)
	}

	guard := newHeadGuard(time.Millisecond, 4*time.Millisecond)
	send, delivered, _ := fakeSend(guard, func(_ string, _ []byte, _ time.Duration) bool { return true })
	before := droppedBy(replayDropReason)
	for pass := 0; pass < 10; pass++ {
		_, _ = q.drainGuarded(guard, send)
	}

	if got := len(q.files()); got != 1 {
		t.Fatalf("files remaining = %d, want 1", got)
	}
	if got := droppedBy(replayDropReason) - before; got != 0 {
		t.Fatalf("dropped units delta = %d, want 0", got)
	}
	if len(*delivered) != 0 {
		t.Fatalf("delivered = %v, want none", *delivered)
	}
}

func TestLogsQueue_StuckHeadIsDroppedOnceTheNextIsAcked(t *testing.T) {
	q := newLogsQueue(t.TempDir(), 0, testModuleLogger(t))
	for _, records := range [][]persistedLogRecord{sampleRecords(3), sampleRecords(1), sampleRecords(1)} {
		if err := q.enqueue(records); err != nil {
			t.Fatalf("enqueue logs: %v", err)
		}
	}
	files := q.files()
	if len(files) != 3 {
		t.Fatalf("files = %d, want 3", len(files))
	}
	head := files[0]

	guard := newHeadGuard(time.Millisecond, time.Millisecond)
	delivered := 0
	send := func(name string, records []persistedLogRecord) error {
		timeout := guard.attemptTimeout(name)
		if name == head {
			guard.noteTimeout(name, timeout)
			return &replayTimeoutError{err: context.DeadlineExceeded}
		}
		guard.noteDone(name)
		delivered += len(records)
		return nil
	}

	before := droppedBy(replayDropReason)
	for pass := 0; pass < 10 && len(q.files()) > 0; pass++ {
		_, _ = q.drainGuarded(guard, send)
	}

	if delivered != 2 {
		t.Fatalf("delivered records = %d, want 2", delivered)
	}
	if got := droppedBy(replayDropReason) - before; got != 3 {
		t.Fatalf("dropped units delta = %d, want 3", got)
	}
	if got := q.files(); len(got) != 0 {
		t.Fatalf("files remaining = %v, want none", got)
	}
}

func TestMetricsReplay_StalledHeadDoesNotBlockTheQueue(t *testing.T) {
	col := &fakeCollector{protocol: "http", allow: -1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if bytes.Contains(body, []byte("stuck-marker")) {
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
			case <-timer.C:
			}
			http.Error(w, "stalled", http.StatusServiceUnavailable)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		col.serveHTTP(w, r)
	}))
	col.endpoint = strings.TrimPrefix(srv.URL, "http://")
	t.Cleanup(srv.Close)

	rig := newWireRigCfg(t, col, t.TempDir(), "metrics", 0, func(c *Config) {
		c.Compression = "none"
	})

	push := func(i int, pad string) {
		recs := []otelmapper.OtelRecord{{Name: "test.gauge", Unit: "1", Type: "gauge", Value: float64(i),
			Attributes: map[string]string{"series": "s-0000", "pad": pad}}}
		rm := buildResourceMetrics(recs, resource.NewSchemaless(), "", wireBase, wireBase.Add(time.Duration(i)*time.Second), false)
		_ = rig.mexp.Export(context.Background(), rm)
	}

	col.setDown(true)
	push(1, "stuck-marker")
	push(2, "normal")
	push(3, "normal")
	if got := rig.files(); got != 3 {
		t.Fatalf("queued files = %d, want 3", got)
	}

	col.setDown(false)
	rig.rp.guard = newHeadGuard(50*time.Millisecond, 200*time.Millisecond)
	rig.ch.healthy.Store(true)
	before := droppedBy(replayDropReason)
	for pass := 0; pass < 12 && rig.files() != 0; pass++ {
		_, _ = rig.rp.replay()
	}

	if got := rig.files(); got != 0 {
		t.Fatalf("queued files = %d, want 0", got)
	}
	if want := []int64{metricTime(2), metricTime(3)}; !reflect.DeepEqual(col.metricTimes(), want) {
		t.Fatalf("acknowledged metric times = %v, want %v", col.metricTimes(), want)
	}
	if got := droppedBy(replayDropReason) - before; got != 1 {
		t.Fatalf("dropped units delta = %d, want 1", got)
	}
}
