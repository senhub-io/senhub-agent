//go:build linux || windows || darwin || aix

package process

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
)

func readPSFixture(t *testing.T) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", "ps.txt"))
	if err != nil {
		t.Fatalf("reading ps fixture: %v", err)
	}
	return out
}

func TestListProcessesFromPS(t *testing.T) {
	out := readPSFixture(t)
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "ps" || !slices.Equal(args, aixstat.PsArgs()) {
			t.Errorf("unexpected command: %s %v", name, args)
		}
		return out, nil
	}
	startOf := func(int32) (time.Time, bool) { return time.Time{}, false }
	now := time.Unix(1766400000, 0)

	t.Run("no filter", func(t *testing.T) {
		snaps, err := listProcessesFromPS(context.Background(), run, config{}, now, startOf)
		if err != nil {
			t.Fatalf("listing processes: %v", err)
		}
		if len(snaps) != 5 {
			t.Fatalf("got %d snapshots, want 5", len(snaps))
		}

		var oracle *processSnapshot
		for i := range snaps {
			if snaps[i].pid == 3014752 {
				oracle = &snaps[i]
				break
			}
		}
		if oracle == nil {
			t.Fatal("oracle process not found")
		}
		if oracle.owner != "oracle" {
			t.Errorf("owner = %q, want oracle", oracle.owner)
		}
		if oracle.cpuPct != 2.4 {
			t.Errorf("cpuPct = %v, want 2.4", oracle.cpuPct)
		}
		if oracle.rss != 524288*1024 {
			t.Errorf("rss = %d, want %d", oracle.rss, 524288*1024)
		}
		if oracle.vms != 98304*1024 {
			t.Errorf("vms = %d, want %d", oracle.vms, 98304*1024)
		}
		if oracle.threads != 1 {
			t.Errorf("threads = %d, want 1", oracle.threads)
		}
		if oracle.fds != -1 {
			t.Errorf("fds = %d, want -1", oracle.fds)
		}
	})

	t.Run("by name", func(t *testing.T) {
		cfg := config{byName: regexp.MustCompile(`^(oracle|tnslsnr)$`)}
		snaps, err := listProcessesFromPS(context.Background(), run, cfg, now, startOf)
		if err != nil {
			t.Fatalf("listing processes: %v", err)
		}
		if len(snaps) != 2 {
			t.Fatalf("got %d snapshots, want 2", len(snaps))
		}
	})

	t.Run("by user", func(t *testing.T) {
		snaps, err := listProcessesFromPS(context.Background(), run, config{byUser: "root"}, now, startOf)
		if err != nil {
			t.Fatalf("listing processes: %v", err)
		}
		if len(snaps) != 2 {
			t.Fatalf("got %d snapshots, want 2", len(snaps))
		}
	})
}

func TestPsinfoStart(t *testing.T) {
	data := make([]byte, 200)
	binary.BigEndian.PutUint64(data[psinfoStartOffset:psinfoStartOffset+8], uint64(1766400000))
	binary.BigEndian.PutUint32(data[psinfoStartOffset+8:psinfoStartOffset+12], 500000000)

	got, ok := psinfoStart(data)
	if !ok {
		t.Fatal("psinfoStart rejected valid data")
	}
	want := time.Unix(1766400000, 500000000)
	if !got.Equal(want) {
		t.Fatalf("start = %v, want %v", got, want)
	}

	if _, ok := psinfoStart(make([]byte, psinfoStartOffset+11)); ok {
		t.Fatal("psinfoStart accepted short data")
	}

	zero := make([]byte, 200)
	binary.BigEndian.PutUint32(zero[psinfoStartOffset+8:psinfoStartOffset+12], 500000000)
	if _, ok := psinfoStart(zero); ok {
		t.Fatal("psinfoStart accepted zero seconds")
	}
}

func TestReadPsinfoStart(t *testing.T) {
	procRoot := t.TempDir()
	pid := int32(3014752)
	dir := filepath.Join(procRoot, strconv.FormatInt(int64(pid), 10))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("creating proc directory: %v", err)
	}

	data := make([]byte, 200)
	binary.BigEndian.PutUint64(data[psinfoStartOffset:psinfoStartOffset+8], uint64(1766400000))
	binary.BigEndian.PutUint32(data[psinfoStartOffset+8:psinfoStartOffset+12], 500000000)
	if err := os.WriteFile(filepath.Join(dir, "psinfo"), data, 0o600); err != nil {
		t.Fatalf("writing psinfo: %v", err)
	}

	got, ok := readPsinfoStart(procRoot, pid)
	if !ok {
		t.Fatal("readPsinfoStart rejected valid data")
	}
	want := time.Unix(1766400000, 500000000)
	if !got.Equal(want) {
		t.Fatalf("start = %v, want %v", got, want)
	}
}

func TestProcessStart(t *testing.T) {
	now := time.Unix(1766400000, 987654321)
	elapsed := 2*time.Hour + 3*time.Second
	estimated := now.Add(-elapsed)
	fallback := estimated.Truncate(time.Second).UnixMilli()

	t.Run("psinfo agrees", func(t *testing.T) {
		fromPsinfo := estimated.Add(1500 * time.Millisecond)
		if got := processStart(now, elapsed, fromPsinfo, true); got != fromPsinfo.UnixMilli() {
			t.Fatalf("start = %d, want %d", got, fromPsinfo.UnixMilli())
		}
	})

	t.Run("psinfo disagrees", func(t *testing.T) {
		fromPsinfo := estimated.Add(time.Hour)
		if got := processStart(now, elapsed, fromPsinfo, true); got != fallback {
			t.Fatalf("start = %d, want fallback %d", got, fallback)
		}
	})

	t.Run("no psinfo", func(t *testing.T) {
		if got := processStart(now, elapsed, time.Time{}, false); got != fallback {
			t.Fatalf("start = %d, want fallback %d", got, fallback)
		}
	})
}

func TestListProcessesFromPSError(t *testing.T) {
	runErr := errors.New("ps failed")
	run := func(context.Context, string, ...string) ([]byte, error) {
		return nil, runErr
	}

	_, err := listProcessesFromPS(context.Background(), run, config{}, time.Now(), nil)
	if !errors.Is(err, runErr) {
		t.Fatalf("error = %v, want wrapped runner error", err)
	}
	if !strings.Contains(err.Error(), "running ps") {
		t.Fatalf("error = %q, want running ps context", err)
	}
}
