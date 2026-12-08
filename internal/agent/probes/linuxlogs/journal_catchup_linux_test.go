//go:build linux

package linuxlogs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLinuxLogsProbeCatchesUpAcrossBoot(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("SENHUB_STATE_DIR", stateDir)
	cursorPath := filepath.Join(stateDir, "linux_logs-linux-logs-test.cursor")
	if err := os.WriteFile(cursorPath, []byte("b1=5"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, argsFile := writeFakeJournalctl(t, `case "$*" in
*--follow*)
	echo '{"MESSAGE":"boot2-second","__CURSOR":"b2=2"}'
	exec sleep 30
	;;
*)
	echo '{"MESSAGE":"boot1-tail-6","__CURSOR":"b1=6"}'
	echo '{"MESSAGE":"Journal stopped","__CURSOR":"b1=7"}'
	echo '{"MESSAGE":"boot2-first","__CURSOR":"b2=1"}'
	exit 0
	;;
esac
`)

	p := newTestProbe(t)
	quit := make(chan struct{})
	if err := p.OnStart(quit); err != nil {
		t.Fatalf("OnStart: %v", err)
	}

	// The non-follow read goes to the end of the journal, new boot
	// included, so the follow run starts from a cursor of the current boot.
	deadline := time.Now().Add(10 * time.Second)
	for p.cursors.current() != "b2=2" {
		if time.Now().After(deadline) {
			t.Fatalf("follow run never delivered b2=2; cursor is %q", p.cursors.current())
		}
		time.Sleep(20 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.OnShutdown(ctx); err != nil {
		t.Fatalf("OnShutdown: %v", err)
	}
	close(quit)

	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("reading args file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 journalctl invocations, got %d: %q", len(lines), lines)
	}
	if !strings.Contains(lines[0], "--after-cursor=b1=5") || strings.Contains(lines[0], "--follow") {
		t.Fatalf("catch-up args wrong: %q", lines[0])
	}
	if !strings.Contains(lines[1], "--follow") || !strings.Contains(lines[1], "--after-cursor=b2=1") {
		t.Fatalf("follow args wrong: %q", lines[1])
	}
	if got := p.emitted.Load(); got != 4 {
		t.Fatalf("expected 4 emitted entries, got %d", got)
	}
}

func TestBuildCatchUpArgs_NoFollow(t *testing.T) {
	got := buildCatchUpArgs(LinuxLogsProbeConfig{Priority: 7}, "s=x")
	want := []string{"--output=json", "--no-pager", "--after-cursor=s=x", "--priority=7"}
	if len(got) != len(want) {
		t.Fatalf("buildCatchUpArgs = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("buildCatchUpArgs = %q, want %q", got, want)
		}
	}
}
