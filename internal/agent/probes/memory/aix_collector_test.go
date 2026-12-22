package memory

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

const (
	aixSvmonKey   = "svmon -G -O unit=KB"
	aixVMStatVKey = "vmstat -v"
	aixLSPSKey    = "lsps -s"
	aixVMStatSKey = "vmstat -s"
)

type fakeAIXMemoryRunner struct {
	outputs map[string]string
	errs    map[string]error
	calls   []string
}

func (f *fakeAIXMemoryRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if err := f.errs[key]; err != nil {
		return nil, err
	}
	out, ok := f.outputs[key]
	if !ok {
		return nil, fmt.Errorf("unexpected command %q", key)
	}
	return []byte(out), nil
}

func readAIXMemoryFixture(t *testing.T, name string) string {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(out)
}

func newTestAIXMemoryCollector(fake *fakeAIXMemoryRunner) *aixMemoryCollector {
	log := logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"})
	collector := newAIXMemoryCollector(log, fake.run)
	collector.hostTags = func() ([]tags.Tag, error) {
		return []tags.Tag{{Key: "host.name", Value: "lpar-test"}}, nil
	}
	return collector
}

func findAIXMemoryPoint(points []data_store.DataPoint, name string) (data_store.DataPoint, bool) {
	for _, point := range points {
		if point.Name == name {
			return point, true
		}
	}
	return data_store.DataPoint{}, false
}

func requireAIXMemoryValue(t *testing.T, points []data_store.DataPoint, name string, want float64) {
	t.Helper()
	point, ok := findAIXMemoryPoint(points, name)
	if !ok {
		t.Fatalf("datapoint %s not found", name)
	}
	tolerance := 1e-9 * math.Max(1, math.Abs(want))
	if math.IsNaN(point.Value) || math.Abs(point.Value-want) > tolerance {
		t.Fatalf("datapoint %s: got %v, want %v", name, point.Value, want)
	}
}

func requireNoAIXMemoryPoint(t *testing.T, points []data_store.DataPoint, name string) {
	t.Helper()
	if point, ok := findAIXMemoryPoint(points, name); ok {
		t.Fatalf("unexpected datapoint %s with value %v", name, point.Value)
	}
}

func offsetAIXMemoryCount(t *testing.T, output, label string, delta int64) string {
	t.Helper()
	lines := strings.Split(output, "\n")
	matches := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasSuffix(trimmed, label) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			t.Fatalf("malformed vmstat count line %q", line)
		}
		value, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			t.Fatalf("parse vmstat count in %q: %v", line, err)
		}
		lines[i] = strconv.FormatInt(value+delta, 10) + " " + label
		matches++
	}
	if matches != 1 {
		t.Fatalf("found %d vmstat count lines for %q, want 1", matches, label)
	}
	return strings.Join(lines, "\n")
}

func TestAIXMemoryCollectorSvmonPath(t *testing.T) {
	fake := &fakeAIXMemoryRunner{
		outputs: map[string]string{
			aixSvmonKey:   readAIXMemoryFixture(t, "svmon_g_kb.txt"),
			aixVMStatSKey: readAIXMemoryFixture(t, "vmstat_s.txt"),
		},
		errs: map[string]error{},
	}
	collector := newTestAIXMemoryCollector(fake)

	points, err := collector.Collect(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	const totalKB = 33554432.0
	const freeKB = 1484892.0
	const cachedKB = 17751328.0
	const usedKB = 14318212.0
	requireAIXMemoryValue(t, points, "memory_total", totalKB*1024)
	requireAIXMemoryValue(t, points, "memory_free", freeKB*1024)
	requireAIXMemoryValue(t, points, "memory_cached", cachedKB*1024)
	requireAIXMemoryValue(t, points, "memory_used", usedKB*1024)
	requireAIXMemoryValue(t, points, "memory_used_percent", usedKB/totalKB*100)
	requireAIXMemoryValue(t, points, "swap_total", 8388608.0*1024)
	requireAIXMemoryValue(t, points, "swap_used", 84724.0*1024)
	requireAIXMemoryValue(t, points, "swap_free", (8388608.0-84724.0)*1024)
	requireNoAIXMemoryPoint(t, points, "memory_page_faults")
}

func TestAIXMemoryCollectorPageFaultRate(t *testing.T) {
	vmstatS := readAIXMemoryFixture(t, "vmstat_s.txt")
	fake := &fakeAIXMemoryRunner{
		outputs: map[string]string{
			aixSvmonKey:   readAIXMemoryFixture(t, "svmon_g_kb.txt"),
			aixVMStatSKey: vmstatS,
		},
		errs: map[string]error{},
	}
	collector := newTestAIXMemoryCollector(fake)
	first := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	if _, err := collector.Collect(first); err != nil {
		t.Fatalf("first Collect: %v", err)
	}
	fake.outputs[aixVMStatSKey] = offsetAIXMemoryCount(
		t, vmstatS, "total address trans. faults", 3000,
	)
	points, err := collector.Collect(first.Add(30 * time.Second))
	if err != nil {
		t.Fatalf("second Collect: %v", err)
	}
	requireAIXMemoryValue(t, points, "memory_page_faults", 100)
}

func TestAIXMemoryCollectorVMStatFallback(t *testing.T) {
	fake := &fakeAIXMemoryRunner{
		outputs: map[string]string{
			aixVMStatVKey: readAIXMemoryFixture(t, "vmstat_v.txt"),
			aixLSPSKey:    readAIXMemoryFixture(t, "lsps_s.txt"),
			aixVMStatSKey: readAIXMemoryFixture(t, "vmstat_s.txt"),
		},
		errs: map[string]error{
			aixSvmonKey: errors.New("permission denied"),
		},
	}
	collector := newTestAIXMemoryCollector(fake)

	points, err := collector.Collect(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	const totalPages = 8388608.0
	const freePages = 371222.0
	const cachedPages = 3114822.0
	const usedPages = totalPages - freePages - cachedPages
	requireAIXMemoryValue(t, points, "memory_total", totalPages*aixstat.PageSize)
	requireAIXMemoryValue(t, points, "memory_free", freePages*aixstat.PageSize)
	requireAIXMemoryValue(t, points, "memory_cached", cachedPages*aixstat.PageSize)
	requireAIXMemoryValue(t, points, "memory_used", usedPages*aixstat.PageSize)
	requireAIXMemoryValue(t, points, "memory_used_percent", usedPages/totalPages*100)

	const swapTotal = 8192.0 * 1024 * 1024
	requireAIXMemoryValue(t, points, "swap_total", swapTotal)
	requireAIXMemoryValue(t, points, "swap_used_percent", 2)
	requireAIXMemoryValue(t, points, "swap_used", swapTotal*2/100)
	requireAIXMemoryValue(t, points, "swap_free", swapTotal*98/100)
}

func TestAIXMemoryCollectorFallbackFailure(t *testing.T) {
	fake := &fakeAIXMemoryRunner{
		outputs: map[string]string{},
		errs: map[string]error{
			aixSvmonKey:   errors.New("permission denied"),
			aixVMStatVKey: errors.New("vmstat failed"),
		},
	}
	collector := newTestAIXMemoryCollector(fake)

	_, err := collector.Collect(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC))
	if err == nil {
		t.Fatal("Collect succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "svmon") || !strings.Contains(err.Error(), "vmstat -v") {
		t.Fatalf("error %q does not name both failures", err)
	}
}

func TestAIXMemoryCollectorFailureRecovery(t *testing.T) {
	fake := &fakeAIXMemoryRunner{
		outputs: map[string]string{
			aixVMStatVKey: readAIXMemoryFixture(t, "vmstat_v.txt"),
			aixLSPSKey:    readAIXMemoryFixture(t, "lsps_s.txt"),
			aixVMStatSKey: readAIXMemoryFixture(t, "vmstat_s.txt"),
		},
		errs: map[string]error{
			aixSvmonKey: errors.New("permission denied"),
		},
	}
	collector := newTestAIXMemoryCollector(fake)
	first := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	if _, err := collector.Collect(first); err != nil {
		t.Fatalf("first Collect: %v", err)
	}
	if !collector.failing["svmon"] {
		t.Fatal("svmon is not marked as failing after the first failure")
	}
	if _, err := collector.Collect(first.Add(10 * time.Second)); err != nil {
		t.Fatalf("second Collect: %v", err)
	}
	if !collector.failing["svmon"] {
		t.Fatal("svmon is not marked as failing after the second failure")
	}

	delete(fake.errs, aixSvmonKey)
	fake.outputs[aixSvmonKey] = readAIXMemoryFixture(t, "svmon_g_kb.txt")
	if _, err := collector.Collect(first.Add(20 * time.Second)); err != nil {
		t.Fatalf("recovery Collect: %v", err)
	}
	if collector.failing["svmon"] {
		t.Fatal("svmon is still marked as failing after recovery")
	}
}
