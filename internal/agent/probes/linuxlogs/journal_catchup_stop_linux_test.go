//go:build linux

package linuxlogs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLinuxLogsProbeStopInterruptsCatchUp(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	cursorPath := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorPath, []byte("b1=5"), 0o600); err != nil {
		t.Fatal(err)
	}

	testDir := t.TempDir()
	pidFile := filepath.Join(testDir, "catchup.pid")
	followMarker := filepath.Join(testDir, "follow")
	writeFakeJournalctl(t, fmt.Sprintf(`case "$*" in
*--follow*)
	echo follow > %q
	exec sleep 30
	;;
*)
	echo '{"MESSAGE":"tail","__CURSOR":"b1=6"}'
	echo $$ > %q
	exec sleep 60
	;;
esac
`, followMarker, pidFile))

	p := newTestProbe(t)
	quit := make(chan struct{})
	quitClosed := false
	defer func() {
		if !quitClosed {
			close(quit)
		}
	}()

	onStartReturned := make(chan error, 1)
	go func() {
		onStartReturned <- p.OnStart(quit)
	}()

	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && parsed > 0 {
				pid = parsed
				t.Cleanup(func() {
					if t.Failed() {
						_ = syscall.Kill(pid, syscall.SIGKILL)
					}
				})
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("catch-up journalctl did not write its PID within 5s")
		}
		time.Sleep(20 * time.Millisecond)
	}

	close(quit)
	quitClosed = true
	select {
	case err := <-onStartReturned:
		if err != nil {
			t.Fatalf("OnStart after stop: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("OnStart did not return within 3s after stop")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	shutdownReturned := make(chan error, 1)
	go func() {
		shutdownReturned <- p.OnShutdown(ctx)
	}()
	select {
	case err := <-shutdownReturned:
		if err != nil {
			t.Fatalf("OnShutdown: %v", err)
		}
		if ctx.Err() != nil {
			t.Fatalf("OnShutdown returned after its deadline: %v", ctx.Err())
		}
	case <-ctx.Done():
		t.Fatalf("OnShutdown did not return within its deadline: %v", ctx.Err())
	}

	deadline = time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("catch-up process %d still exists after stop; kill error: %v", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if _, err := os.Stat(followMarker); err == nil {
		t.Fatal("journalctl --follow was started after the stop")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checking follow marker: %v", err)
	}

	if reader := p.currentReader(); reader != nil {
		t.Fatal("reader is non-nil after an interrupted catch-up")
	}

	data, err := os.ReadFile(cursorPath)
	if err != nil {
		t.Fatalf("reading saved cursor: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "b1=6" {
		t.Fatalf("saved cursor is %q, want %q", got, "b1=6")
	}
}
