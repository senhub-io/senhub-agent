//go:build !windows

package logicaldisk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
)

func readAIXFixture(t *testing.T, name string) []byte {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("..", "aixstat", "testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	return out
}

func newAIXTestCollector(run aixstat.Runner) *unixLogicalDiskCollector {
	return &unixLogicalDiskCollector{
		logger: logger.NewModuleLogger(logger.NewLogger(&cliArgs.ParsedArgs{Env: "test"}), "probe.logicaldisk"),
		runAIX: run,
	}
}

func TestGetMountPointsAIX(t *testing.T) {
	out := readAIXFixture(t, "mount.txt")
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name != "mount" || len(args) != 0 {
			t.Errorf("unexpected command: %s %v", name, args)
		}
		return out, nil
	}
	collector := newAIXTestCollector(run)

	mounts, err := collector.getMountPointsAIX()
	if err != nil {
		t.Fatalf("getting mounts: %v", err)
	}
	if len(mounts) != 12 {
		t.Fatalf("got %d mounts, want 12", len(mounts))
	}

	var root, backup *mountInfo
	for i := range mounts {
		switch mounts[i].mountpoint {
		case "/":
			root = &mounts[i]
		case "/backup":
			backup = &mounts[i]
		}
	}
	if root == nil {
		t.Fatal("root mount not found")
	}
	if root.device != "/dev/hd4" {
		t.Errorf("root device = %q, want /dev/hd4", root.device)
	}
	if root.fstype != "jfs2" {
		t.Errorf("root fstype = %q, want jfs2", root.fstype)
	}
	if backup == nil {
		t.Fatal("backup mount not found")
	}
	if backup.device != "nfs-srv:/export/backup" {
		t.Errorf("backup device = %q, want nfs-srv:/export/backup", backup.device)
	}
	if backup.fstype != "nfs3" {
		t.Errorf("backup fstype = %q, want nfs3", backup.fstype)
	}
}

func TestAIXDiskIOPoints(t *testing.T) {
	disks, err := aixstat.ParseIostatD(readAIXFixture(t, "iostat_d.txt"))
	if err != nil {
		t.Fatalf("parsing iostat: %v", err)
	}

	base := make([]tags.Tag, 2, 8)
	base[0] = tags.Tag{Key: "host", Value: "aix01"}
	base[1] = tags.Tag{Key: "environment", Value: "test", Private: true}
	original := append([]tags.Tag(nil), base...)
	ts := time.Unix(1766400000, 0)

	points := aixDiskIOPoints(disks, base, ts)
	if len(points) != 6 {
		t.Fatalf("got %d points, want 6", len(points))
	}

	found := false
	for _, point := range points {
		if point.Name != "diskio_read_bytes" {
			continue
		}
		for _, tag := range point.Tags {
			if tag.Key == "device" && tag.Value == "hdisk1" {
				found = true
				want := float64(512339120 * 1024)
				if point.Value != want {
					t.Errorf("hdisk1 read bytes = %v, want %v", point.Value, want)
				}
				if !point.Timestamp.Equal(ts) {
					t.Errorf("timestamp = %v, want %v", point.Timestamp, ts)
				}
			}
		}
	}
	if !found {
		t.Fatal("hdisk1 read point not found")
	}
	if !reflect.DeepEqual(base, original) {
		t.Fatalf("base tags mutated: got %v, want %v", base, original)
	}
}

func TestGetMountPointsAIXError(t *testing.T) {
	runErr := errors.New("mount failed")
	run := func(context.Context, string, ...string) ([]byte, error) {
		return nil, runErr
	}
	collector := newAIXTestCollector(run)

	_, err := collector.getMountPointsAIX()
	if !errors.Is(err, runErr) {
		t.Fatalf("error = %v, want wrapped runner error", err)
	}
}
