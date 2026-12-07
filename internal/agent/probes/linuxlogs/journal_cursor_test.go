package linuxlogs

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuildJournalctlArgsAfterCursor(t *testing.T) {
	cfg := LinuxLogsProbeConfig{Priority: DefaultPriority}
	args := buildJournalctlArgs(cfg, "s=abc;i=1")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--after-cursor=s=abc;i=1") {
		t.Fatalf("expected --after-cursor, got %v", args)
	}
	if strings.Contains(joined, "--since=now") {
		t.Fatalf("did not expect --since=now, got %v", args)
	}

	cfg.IncludeBoot = true
	args = buildJournalctlArgs(cfg, "s=abc;i=1")
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "--after-cursor=s=abc;i=1") {
		t.Fatalf("expected --after-cursor with include_boot, got %v", args)
	}
	if strings.Contains(joined, "--since") {
		t.Fatalf("did not expect --since with include_boot, got %v", args)
	}

	cfg = LinuxLogsProbeConfig{Priority: DefaultPriority}
	if got := buildJournalctlArgs(cfg, ""); strings.Join(got, " ") != "--output=json --no-pager --follow --since=now --priority=7" {
		t.Fatalf("unexpected args without cursor: %v", got)
	}
}

func TestDrainReaderReportsCursors(t *testing.T) {
	lines := "not json\n" +
		`{"MESSAGE":"a","__CURSOR":"s=1"}` + "\n" +
		`{"MESSAGE":"","__CURSOR":"s=2"}` + "\n" +
		`{"MESSAGE":"b","__CURSOR":"s=3"}` + "\n"
	var got []string
	var emitted atomic.Uint64
	drainReader(bufio.NewReader(strings.NewReader(lines)), testLogger(), "p", nil, &emitted,
		func(c string) { got = append(got, c) })
	if strings.Join(got, ",") != "s=1,s=2,s=3" {
		t.Fatalf("unexpected cursors: %v", got)
	}
}

func TestCursorStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := newCursorStore(dir, "probe")
	s.note("s=42")
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode is %v", info.Mode().Perm())
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(s.path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	info2, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if !info2.ModTime().Equal(old) {
		t.Fatal("unchanged flush rewrote the file")
	}
	s2 := newCursorStore(dir, "probe")
	if got := s2.load(nil); got != "s=42" {
		t.Fatalf("loaded %q", got)
	}
}

func TestCursorStoreMemoryOnly(t *testing.T) {
	s := newCursorStore("", "probe")
	s.note("s=mem")
	if s.current() != "s=mem" {
		t.Fatal("cursor not kept in memory")
	}
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	if s.path != "" {
		t.Fatal("memory-only store has a path")
	}
}

func TestCursorStoreMalformedFiles(t *testing.T) {
	cases := map[string][]byte{
		"empty":    {},
		"newline":  []byte("a\nb"),
		"too_long": []byte(strings.Repeat("x", 5000)),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s := newCursorStore(dir, "probe")
			if err := os.WriteFile(s.path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if got := s.load(nil); got != "" {
				t.Fatalf("loaded %q", got)
			}
			if _, err := os.Stat(s.path); !os.IsNotExist(err) {
				t.Fatal("malformed file was not removed")
			}
		})
	}
}

func TestCursorStoreReset(t *testing.T) {
	dir := t.TempDir()
	s := newCursorStore(dir, "probe")
	s.note("s=1")
	if err := s.flush(); err != nil {
		t.Fatal(err)
	}
	if err := s.reset(); err != nil {
		t.Fatal(err)
	}
	if s.current() != "" {
		t.Fatal("cursor not cleared")
	}
	if _, err := os.Stat(s.path); !os.IsNotExist(err) {
		t.Fatal("file not removed")
	}
	if err := s.reset(); err != nil {
		t.Fatalf("second reset: %v", err)
	}
}

func TestCursorStoreFileName(t *testing.T) {
	s := newCursorStore("/tmp", "linux logs/1")
	if got := filepath.Base(s.path); !strings.HasPrefix(got, "linux_logs-linux_logs_1-") || !strings.HasSuffix(got, ".cursor") {
		t.Fatalf("unexpected file name %q", got)
	}
	if a, b := newCursorStore("/tmp", "a b"), newCursorStore("/tmp", "a_b"); a.path == b.path {
		t.Fatalf("two probe names share the cursor file %q", a.path)
	}
	if got := filepath.Base(newCursorStore("/tmp", "linux-logs-test").path); got != "linux_logs-linux-logs-test.cursor" {
		t.Fatalf("a clean name changed: %q", got)
	}
}
