package cpu

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v3/load"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

type fakeAIX struct {
	outputs map[string]string
	errs    map[string]error
	calls   []string
}

func (f *fakeAIX) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if err, ok := f.errs[key]; ok {
		return nil, err
	}
	out, ok := f.outputs[key]
	if !ok {
		return nil, fmt.Errorf("unexpected command: %s", key)
	}
	return []byte(out), nil
}

func readAIXCPUFixture(t *testing.T, name string) string {
	t.Helper()
	out, err := os.ReadFile("../aixstat/testdata/" + name) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(out)
}

func newSharedAIXCPUFake(t *testing.T) *fakeAIX {
	t.Helper()
	return &fakeAIX{
		outputs: map[string]string{
			"lparstat 1 1": readAIXCPUFixture(t, "lparstat_shared.txt"),
			"lparstat -i":  readAIXCPUFixture(t, "lparstat_i_shared.txt"),
			"vmstat -s":    readAIXCPUFixture(t, "vmstat_s.txt"),
			"ps -e -o pid": readAIXCPUFixture(t, "ps.txt"),
		},
		errs: map[string]error{},
	}
}

func newTestAIXCPUCollector(fake *fakeAIX) *aixCPUCollector {
	c := newAIXCPUCollector(
		logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}),
		fake.Run,
	)
	c.hostTags = func() ([]tags.Tag, error) {
		return []tags.Tag{{Key: "host.name", Value: "lpar-test"}}, nil
	}
	c.loadAvg = func() (*load.AvgStat, error) {
		return &load.AvgStat{Load1: 1.5, Load5: 1.2, Load15: 1.0}, nil
	}
	return c
}

func findPoint(points []data_store.DataPoint, name string) (data_store.DataPoint, bool) {
	for _, point := range points {
		if point.Name == name {
			return point, true
		}
	}
	return data_store.DataPoint{}, false
}

func tagValue(dp data_store.DataPoint, key string) string {
	for _, tag := range dp.Tags {
		if tag.Key == key {
			return tag.Value
		}
	}
	return ""
}

func requireAIXCPUPoint(t *testing.T, points []data_store.DataPoint, name string, want float64) data_store.DataPoint {
	t.Helper()
	point, ok := findPoint(points, name)
	if !ok {
		t.Fatalf("metric %s not found", name)
	}
	if math.Abs(point.Value-want) > 1e-6 {
		t.Fatalf("metric %s: got %v, want %v", name, point.Value, want)
	}
	return point
}

func requireNoAIXCPUPoint(t *testing.T, points []data_store.DataPoint, name string) {
	t.Helper()
	if _, ok := findPoint(points, name); ok {
		t.Fatalf("metric %s unexpectedly present", name)
	}
}

func replaceAIXVMStatCounts(t *testing.T, out string, deltas map[string]float64) string {
	t.Helper()
	lines := strings.Split(out, "\n")
	for label, delta := range deltas {
		found := false
		for i, line := range lines {
			if !strings.Contains(line, label) {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) == 0 {
				t.Fatalf("invalid vmstat line for %s", label)
			}
			value, err := strconv.ParseFloat(fields[0], 64)
			if err != nil {
				t.Fatalf("parse counter for %s: %v", label, err)
			}
			replacement := strconv.FormatFloat(value+delta, 'f', -1, 64)
			lines[i] = strings.Replace(line, fields[0], replacement, 1)
			found = true
			break
		}
		if !found {
			t.Fatalf("vmstat counter %s not found", label)
		}
	}
	return strings.Join(lines, "\n")
}

func TestAIXCPUCollectorSharedFirstCycle(t *testing.T) {
	fake := newSharedAIXCPUFake(t)
	collector := newTestAIXCPUCollector(fake)

	points, err := collector.Collect(time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	requireAIXCPUPoint(t, points, "cpu_user", 12.4)
	requireAIXCPUPoint(t, points, "cpu_system", 4.1)
	requireAIXCPUPoint(t, points, "cpu_iowait", 0.8)
	requireAIXCPUPoint(t, points, "cpu_idle", 82.7)
	requireAIXCPUPoint(t, points, "cpu_usage_total", 16.5)
	requireAIXCPUPoint(t, points, "cpu_count", 16)
	requireAIXCPUPoint(t, points, "cpu_lpar_entc", 30.5)
	requireAIXCPUPoint(t, points, "cpu_lpar_entitlement", 2)
	requireAIXCPUPoint(t, points, "cpu_lpar_pool_size", 24)
	requireAIXCPUPoint(t, points, "cpu_lpar_pool_idle", 18.42)
	requireAIXCPUPoint(t, points, "cpu_lpar_vcpus", 4)
	requireAIXCPUPoint(t, points, "cpu_lpar_smt", 4)
	requireAIXCPUPoint(t, points, "cpu_load1", 1.5)
	requireAIXCPUPoint(t, points, "cpu_load5", 1.2)
	requireAIXCPUPoint(t, points, "cpu_load15", 1.0)
	requireAIXCPUPoint(t, points, "cpu_processes_total", 5)

	physc := requireAIXCPUPoint(t, points, "cpu_lpar_physc", 0.61)
	if got := tagValue(physc, "lpar_type"); got != "shared" {
		t.Fatalf("lpar_type: got %q, want shared", got)
	}
	if got := tagValue(physc, "lpar_mode"); got != "uncapped" {
		t.Fatalf("lpar_mode: got %q, want uncapped", got)
	}
	if got := tagValue(physc, "host.name"); got != "lpar-test" {
		t.Fatalf("host.name: got %q, want lpar-test", got)
	}

	requireNoAIXCPUPoint(t, points, "cpu_context_switches")
	requireNoAIXCPUPoint(t, points, "cpu_interrupts")
}

func TestAIXCPUCollectorKernelRates(t *testing.T) {
	fake := newSharedAIXCPUFake(t)
	collector := newTestAIXCPUCollector(fake)
	first := time.Unix(1_700_000_000, 0)

	if _, err := collector.Collect(first); err != nil {
		t.Fatalf("first Collect: %v", err)
	}

	original := fake.outputs["vmstat -s"]
	fake.outputs["vmstat -s"] = replaceAIXVMStatCounts(t, original, map[string]float64{
		"cpu context switches": 5000,
		"device interrupts":    1000,
	})

	points, err := collector.Collect(first.Add(10 * time.Second))
	if err != nil {
		t.Fatalf("second Collect: %v", err)
	}
	requireAIXCPUPoint(t, points, "cpu_context_switches", 500)
	requireAIXCPUPoint(t, points, "cpu_interrupts", 100)
}

func TestAIXCPUCollectorBackwardsCounterSkipsRate(t *testing.T) {
	fake := newSharedAIXCPUFake(t)
	collector := newTestAIXCPUCollector(fake)
	first := time.Unix(1_700_000_000, 0)

	if _, err := collector.Collect(first); err != nil {
		t.Fatalf("first Collect: %v", err)
	}

	original := fake.outputs["vmstat -s"]
	fake.outputs["vmstat -s"] = replaceAIXVMStatCounts(t, original, map[string]float64{
		"cpu context switches": -1,
		"device interrupts":    -1,
	})

	points, err := collector.Collect(first.Add(10 * time.Second))
	if err != nil {
		t.Fatalf("second Collect: %v", err)
	}
	requireNoAIXCPUPoint(t, points, "cpu_context_switches")
	requireNoAIXCPUPoint(t, points, "cpu_interrupts")
}

func TestAIXCPUCollectorDedicatedLPAR(t *testing.T) {
	fake := newSharedAIXCPUFake(t)
	fake.outputs["lparstat 1 1"] = readAIXCPUFixture(t, "lparstat_dedicated.txt")
	collector := newTestAIXCPUCollector(fake)

	points, err := collector.Collect(time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	requireNoAIXCPUPoint(t, points, "cpu_lpar_entitlement")
	requireNoAIXCPUPoint(t, points, "cpu_lpar_physc")
	vcpus, ok := findPoint(points, "cpu_lpar_vcpus")
	if !ok {
		t.Fatal("metric cpu_lpar_vcpus not found")
	}
	if got := tagValue(vcpus, "lpar_type"); got != "dedicated" {
		t.Fatalf("lpar_type: got %q, want dedicated", got)
	}
}

func TestAIXCPUCollectorLparstatFailureDoesNotStopOtherSources(t *testing.T) {
	fake := newSharedAIXCPUFake(t)
	fake.errs["lparstat 1 1"] = errors.New("lparstat unavailable")
	collector := newTestAIXCPUCollector(fake)

	points, err := collector.Collect(time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	requireAIXCPUPoint(t, points, "cpu_load1", 1.5)
	requireAIXCPUPoint(t, points, "cpu_processes_total", 5)
	if !collector.failing["lparstat"] {
		t.Fatal("lparstat failure was not recorded")
	}
}

func TestAIXCPUCollectorAllSourcesFail(t *testing.T) {
	fake := &fakeAIX{
		outputs: map[string]string{},
		errs:    map[string]error{},
	}
	collector := newTestAIXCPUCollector(fake)
	collector.loadAvg = func() (*load.AvgStat, error) {
		return nil, errors.New("load average unavailable")
	}

	if _, err := collector.Collect(time.Unix(1_700_000_000, 0)); err == nil {
		t.Fatal("Collect succeeded, want an error")
	}
}
