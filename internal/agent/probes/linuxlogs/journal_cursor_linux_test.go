//go:build linux

package linuxlogs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

func writeFakeJournalctl(t *testing.T, body string) (binDir, argsFile string) {
	t.Helper()
	binDir = t.TempDir()
	argsFile = filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\n" +
		"echo \"$@\" >> " + argsFile + "\n" +
		strings.ReplaceAll(body, "@@ARGS@@", argsFile)
	if err := os.WriteFile(filepath.Join(binDir, "journalctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	return binDir, argsFile
}

func newTestProbe(t *testing.T) *LinuxLogsProbe {
	t.Helper()
	probe, err := NewLinuxLogsProbe(map[string]interface{}{}, logger.NewLogger(&cliArgs.ParsedArgs{}))
	if err != nil {
		t.Fatal(err)
	}
	p := probe.(*LinuxLogsProbe)
	p.SetName("linux-logs-test")
	return p
}

func TestLinuxLogsProbeResumesFromCursor(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)

	// The catch-up run (no --follow) finds nothing after s=2 and exits.
	_, argsFile := writeFakeJournalctl(t,
		`case "$*" in *--follow*) ;; *) exit 0 ;; esac`+"\n"+
			`echo '{"MESSAGE":"one","__CURSOR":"s=1"}'`+"\n"+
			`echo '{"MESSAGE":"two","__CURSOR":"s=2"}'`+"\n"+
			"exec sleep 30\n")

	runProbe := func(t *testing.T, wantCursor string, wantRuns int) {
		t.Helper()
		quit := make(chan struct{})
		p := newTestProbe(t)
		if err := p.OnStart(quit); err != nil {
			t.Fatalf("OnStart: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			// Wait for this run's journalctl to have recorded its arguments
			// too: on a resumed start the cursor is already the expected one.
			data, _ := os.ReadFile(argsFile)
			runs := len(strings.Split(strings.TrimSpace(string(data)), "\n"))
			if p.cursors.current() == wantCursor && len(data) > 0 && runs >= wantRuns {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := p.OnShutdown(ctx); err != nil {
			t.Fatalf("OnShutdown: %v", err)
		}
		close(quit)
	}

	runProbe(t, "s=2", 1)

	data, err := os.ReadFile(filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "s=2" {
		t.Fatalf("cursor file holds %q", data)
	}

	runProbe(t, "s=2", 3)

	argsRun2, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	runs := strings.Split(strings.TrimSpace(string(argsRun2)), "\n")
	if len(runs) < 3 {
		t.Fatalf("expected a first run, then a catch-up and a follow run, got %d", len(runs))
	}
	if !strings.Contains(runs[2], "--follow") || !strings.Contains(runs[2], "--after-cursor=s=2") {
		t.Fatalf("follow run after the restart: %q", runs[2])
	}
	if strings.Contains(runs[2], "--since=now") {
		t.Fatalf("follow run after the restart still uses --since=now: %q", runs[2])
	}
}

func TestLinuxLogsProbeRejectedCursor(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)

	_, argsFile := writeFakeJournalctl(t,
		`case "$*" in`+"\n"+
			`  *--after-cursor*) exit 1 ;;`+"\n"+
			`esac`+"\n"+
			"exec sleep 30\n")

	cursorPath := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorPath, []byte("s=bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	quit := make(chan struct{})
	p := newTestProbe(t)
	if err := p.OnStart(quit); err != nil {
		t.Fatalf("OnStart: %v", err)
	}
	defer close(quit)

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cursorPath); os.IsNotExist(err) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(cursorPath); !os.IsNotExist(err) {
		t.Fatal("cursor file was not removed after journalctl refused it")
	}

	for time.Now().Before(deadline) {
		data, err := os.ReadFile(argsFile)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			for i, l := range lines {
				if i > 0 && strings.Contains(l, "--since=now") {
					return
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("respawn did not restart with --since=now")
}
