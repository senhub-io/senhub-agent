//go:build linux

package linuxlogs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/lifecycle"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/services/sensor"
	"senhub-agent.go/internal/agent/types/datapoint"
)

type stopTestConfig struct{}

func (stopTestConfig) GetName() string {
	return "stop-test-config"
}

func (stopTestConfig) Start(context.Context) error {
	return nil
}

func (stopTestConfig) Shutdown(context.Context) error {
	return nil
}

func (stopTestConfig) GetConfiguration() configuration.ConfigurationData {
	return configuration.ConfigurationData{
		Probes: []configuration.ProbeConfig{
			{
				Name:   "linux-logs-test",
				Type:   "linux_logs",
				Params: map[string]interface{}{},
			},
		},
	}
}

func (stopTestConfig) OnConfigChanged(func(string)) {}

type stopTestOutputs struct {
	cursorFile string

	mu               sync.Mutex
	cursorAtShutdown string
}

func (o *stopTestOutputs) GetName() string {
	return "stop-test-outputs"
}

func (o *stopTestOutputs) Start(context.Context) error {
	return nil
}

func (o *stopTestOutputs) Shutdown(context.Context) error {
	contents, err := os.ReadFile(o.cursorFile)
	o.mu.Lock()
	o.cursorAtShutdown = strings.TrimSpace(string(contents))
	o.mu.Unlock()
	return err
}

func (o *stopTestOutputs) cursorSnapshot() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cursorAtShutdown
}

func TestStopDuringCatchUpSavesTheLastLineHandedOver(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	cursorFile := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorFile, []byte("b1=5"), 0o600); err != nil {
		t.Fatalf("write previous cursor: %v", err)
	}

	_, argsFile := writeFakeJournalctl(t, `case "$*" in
    *--follow*) exec sleep 30 ;;
esac
i=6
while :; do
    echo "{\"MESSAGE\":\"m$i\",\"__CURSOR\":\"b1=$i\"}"
    i=$((i+1))
done`)

	ch := agentstate.SubscribeLogsFor("catchup-test", 1<<16)
	defer agentstate.UnsubscribeLogs(ch)

	var collectorMu sync.Mutex
	collectorCount := 0
	collectorLastBody := ""
	finishCollector := make(chan struct{})
	collectorDone := make(chan struct{})
	var finishOnce sync.Once
	finish := func() {
		finishOnce.Do(func() { close(finishCollector) })
	}
	defer func() {
		finish()
		select {
		case <-collectorDone:
		case <-time.After(3 * time.Second):
		}
	}()

	go func() {
		defer close(collectorDone)
		for {
			select {
			case record, ok := <-ch:
				if !ok {
					return
				}
				if record.ProducerProbeName == "linux-logs-test" {
					collectorMu.Lock()
					collectorCount++
					collectorLastBody = record.Body
					collectorMu.Unlock()
				}
			case <-finishCollector:
				for {
					select {
					case record, ok := <-ch:
						if !ok {
							return
						}
						if record.ProducerProbeName == "linux-logs-test" {
							collectorMu.Lock()
							collectorCount++
							collectorLastBody = record.Body
							collectorMu.Unlock()
						}
					default:
						return
					}
				}
			}
		}
	}()

	provider := &stopTestConfig{}
	outputs := &stopTestOutputs{cursorFile: cursorFile}
	baseLogger := logger.NewLogger(&cliArgs.ParsedArgs{})
	sensors := sensor.NewSensor(func([]datapoint.DataPoint, data_store.StrategyRouter) error {
		return nil
	}, provider, baseLogger)
	sup := lifecycle.NewSupervisor(baseLogger)

	startResult := make(chan []error, 1)
	go func() {
		startResult <- sup.Start(context.Background(), outputs, sensors)
	}()

	waitForLinuxLogsTest(t, 10*time.Second, "200 collected records", func() bool {
		collectorMu.Lock()
		defer collectorMu.Unlock()
		return collectorCount >= 200
	})

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		lifecycle.TotalStopBudget(outputs, sensors),
	)
	defer cancel()

	shutdownStarted := time.Now()
	shutdownErr := sup.Shutdown(shutdownCtx)
	shutdownElapsed := time.Since(shutdownStarted)
	cursorAfterShutdown, cursorReadErr := os.ReadFile(cursorFile)

	if shutdownErr != nil {
		t.Fatalf("shutdown supervisor: %v", shutdownErr)
	}
	if shutdownElapsed >= 3*time.Second {
		t.Fatalf("shutdown took %s", shutdownElapsed)
	}
	if cursorReadErr != nil {
		t.Fatalf("read cursor after shutdown: %v", cursorReadErr)
	}

	select {
	case err := <-startResult:
		if err != nil {
			t.Fatalf("supervisor start returned an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for supervisor start to return")
	}

	finish()
	select {
	case <-collectorDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out finishing log collector")
	}

	collectorMu.Lock()
	lastBody := collectorLastBody
	collectorMu.Unlock()

	trimmedBody := strings.TrimSpace(lastBody)
	if !strings.HasPrefix(trimmedBody, "m") {
		t.Fatalf("unexpected last log body %q", lastBody)
	}
	last, err := strconv.Atoi(strings.TrimPrefix(trimmedBody, "m"))
	if err != nil {
		t.Fatalf("parse last log body %q: %v", lastBody, err)
	}
	wantCursor := fmt.Sprintf("b1=%d", last)

	if got := outputs.cursorSnapshot(); got != wantCursor {
		t.Fatalf("cursor at outputs shutdown = %q, want %q", got, wantCursor)
	}
	if got := string(cursorAfterShutdown); got != wantCursor {
		t.Fatalf("cursor file after shutdown = %q, want %q", got, wantCursor)
	}

	argsData, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read journalctl args: %v", err)
	}
	argsLines := strings.Split(strings.TrimSuffix(string(argsData), "\n"), "\n")
	if len(argsLines) != 1 || argsLines[0] == "" {
		t.Fatalf("journalctl args lines = %q, want exactly one", string(argsData))
	}
	if strings.Contains(argsLines[0], "--follow") {
		t.Fatalf("unexpected follow run in args %q", argsLines[0])
	}
}

func TestSIGTERMDeathOfCatchUpDuringAStopIsNotAFailure(t *testing.T) {
	writeFakeJournalctl(t, `echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
kill -TERM $$
sleep 5`)

	quit := make(chan struct{})
	timer := time.AfterFunc(200*time.Millisecond, func() { close(quit) })
	defer timer.Stop()

	var buf catchUpArgsTestBuffer
	zl := zerolog.New(&buf).Level(zerolog.DebugLevel)
	log := logger.NewModuleLogger(&zl, "probe.linux_logs.x")
	var emitted atomic.Uint64
	cursors := newCursorStore(t.TempDir(), "linux-logs-test")

	result := make(chan bool, 1)
	go func() {
		result <- catchUpFromCursor(
			quit,
			LinuxLogsProbeConfig{},
			log,
			"linux-logs-test",
			nil,
			&emitted,
			cursors,
			"b1=5",
		)
	}()

	var stopped bool
	select {
	case stopped = <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for catch-up to return")
	}

	if !stopped {
		t.Fatal("catch-up did not report a stop")
	}
	if strings.Contains(buf.String(), `"level":"warn"`) {
		t.Fatalf("unexpected warning log: %s", buf.String())
	}
	if got := cursors.current(); got != "b1=6" {
		t.Fatalf("current cursor = %q, want b1=6", got)
	}
}

func TestSIGTERMDeathOfCatchUpOutsideAStopIsReported(t *testing.T) {
	writeFakeJournalctl(t, `echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
kill -TERM $$
sleep 5`)

	quit := make(chan struct{})
	var buf catchUpArgsTestBuffer
	zl := zerolog.New(&buf).Level(zerolog.DebugLevel)
	log := logger.NewModuleLogger(&zl, "probe.linux_logs.x")
	var emitted atomic.Uint64
	cursors := newCursorStore(t.TempDir(), "linux-logs-test")

	result := make(chan bool, 1)
	go func() {
		result <- catchUpFromCursor(
			quit,
			LinuxLogsProbeConfig{},
			log,
			"linux-logs-test",
			nil,
			&emitted,
			cursors,
			"b1=5",
		)
	}()

	var stopped bool
	select {
	case stopped = <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for catch-up to return")
	}

	if stopped {
		t.Fatal("catch-up incorrectly reported a stop")
	}
	if !strings.Contains(buf.String(), "journal catch-up run failed") {
		t.Fatalf("missing catch-up failure log: %s", buf.String())
	}
}

func TestOtherDeathOfCatchUpDuringAStopWindowIsReported(t *testing.T) {
	writeFakeJournalctl(t, `echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
exit 3`)

	quit := make(chan struct{})
	timer := time.AfterFunc(2*time.Second, func() { close(quit) })
	defer timer.Stop()

	var buf catchUpArgsTestBuffer
	zl := zerolog.New(&buf).Level(zerolog.DebugLevel)
	log := logger.NewModuleLogger(&zl, "probe.linux_logs.x")
	var emitted atomic.Uint64
	cursors := newCursorStore(t.TempDir(), "linux-logs-test")

	result := make(chan bool, 1)
	go func() {
		result <- catchUpFromCursor(
			quit,
			LinuxLogsProbeConfig{},
			log,
			"linux-logs-test",
			nil,
			&emitted,
			cursors,
			"b1=5",
		)
	}()

	var stopped bool
	select {
	case stopped = <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for catch-up to return")
	}

	if stopped {
		t.Fatal("catch-up incorrectly reported a stop")
	}
	if !strings.Contains(buf.String(), "journal catch-up run failed") {
		t.Fatalf("missing catch-up failure log: %s", buf.String())
	}
}

func TestInterruptedStartSavesThePositionItself(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	cursorFile := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorFile, []byte("b1=5"), 0o600); err != nil {
		t.Fatalf("write previous cursor: %v", err)
	}

	marker := filepath.Join(stateDir, "catchup-line-written")
	writeFakeJournalctl(t, fmt.Sprintf(`echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
touch %q
exec sleep 60`, marker))

	p := newTestProbe(t)
	quit := make(chan struct{})
	var quitOnce sync.Once
	stop := func() {
		quitOnce.Do(func() { close(quit) })
	}
	defer stop()

	startResult := make(chan error, 1)
	go func() {
		startResult <- p.OnStart(quit)
	}()

	waitForLinuxLogsTest(t, 5*time.Second, "catch-up marker", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	time.Sleep(100 * time.Millisecond)
	stop()

	select {
	case err := <-startResult:
		if err != nil {
			t.Fatalf("start returned an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for start to return")
	}

	contents, err := os.ReadFile(cursorFile)
	if err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if got := string(contents); got != "b1=6" {
		t.Fatalf("cursor file = %q, want b1=6", got)
	}
}

func TestInterruptedRespawnSavesThePosition(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	cursorFile := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorFile, []byte("b1=5"), 0o600); err != nil {
		t.Fatalf("write previous cursor: %v", err)
	}

	marker := filepath.Join(stateDir, "respawn-line-written")
	writeFakeJournalctl(t, fmt.Sprintf(`case "$*" in
    *--follow*)
        echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
        exit 1
        ;;
    *--after-cursor=b1=6*)
        echo '{"MESSAGE":"m7","__CURSOR":"b1=7"}'
        touch %q
        exec sleep 60
        ;;
    *)
        exit 0
        ;;
esac`, marker))

	p := newTestProbe(t)
	quit := make(chan struct{})
	var quitOnce sync.Once
	stop := func() {
		quitOnce.Do(func() { close(quit) })
	}
	defer stop()

	startResult := make(chan error, 1)
	go func() {
		startResult <- p.OnStart(quit)
	}()

	select {
	case err := <-startResult:
		if err != nil {
			t.Fatalf("start returned an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for start to return")
	}

	waitForLinuxLogsTest(t, 5*time.Second, "respawn marker", func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	time.Sleep(100 * time.Millisecond)

	closedAt := time.Now()
	stop()
	waitForLinuxLogsTest(
		t,
		time.Until(closedAt.Add(time.Second)),
		"respawn cursor to be saved",
		func() bool {
			contents, err := os.ReadFile(cursorFile)
			return err == nil && string(contents) == "b1=7"
		},
	)
}

func TestStopWaitsForTheDrainStartedByTheSupervisor(t *testing.T) {
	writeFakeJournalctl(t, `trap 'sleep 0.4; echo "{\"MESSAGE\":\"m7\",\"__CURSOR\":\"b1=7\"}"; exit 0' TERM
echo '{"MESSAGE":"m6","__CURSOR":"b1=6"}'
while :; do sleep 0.05; done`)
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	p := newTestProbe(t)

	quit := make(chan struct{})
	if err := p.OnStart(quit); err != nil {
		t.Fatalf("OnStart() error = %v", err)
	}
	waitForLinuxLogsTest(t, 5*time.Second, "initial journal cursor", func() bool {
		return p.cursors.current() == "b1=6"
	})

	close(quit)
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.OnShutdown(ctx); err != nil {
		t.Fatalf("OnShutdown() error = %v", err)
	}

	cursorPath := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	got, err := os.ReadFile(cursorPath)
	if err != nil {
		t.Fatalf("reading cursor file: %v", err)
	}
	if string(got) != "b1=7" {
		t.Fatalf("cursor file = %q, want %q", got, "b1=7")
	}
}

func waitForLinuxLogsTest(t *testing.T, timeout time.Duration, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
