package otlp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOTLPQueueFile(t *testing.T, dir, name string, savedAt time.Time, units int) string {
	t.Helper()

	content, err := encodeWireFile(savedAt, units, []byte("request"))
	if err != nil {
		t.Fatalf("encodeWireFile() error = %v", err)
	}

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
	return path
}

func TestScanQueuedOnDiskCountsAndAges(t *testing.T) {
	resetQueueScanCacheForTest()
	t.Cleanup(resetQueueScanCacheForTest)

	persistencePath := t.TempDir()
	metricDir := filepath.Join(persistencePath, "metricqueue")
	if err := os.MkdirAll(metricDir, 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	now := time.Now()
	oldestSavedAt := now.Add(-30 * time.Minute)
	paths := []string{
		writeOTLPQueueFile(t, metricDir, "metric-00000000000000000001.q", oldestSavedAt, 10),
		writeOTLPQueueFile(t, metricDir, "metric-00000000000000000002.q", now.Add(-10*time.Minute), 5),
		writeOTLPQueueFile(t, metricDir, "metric-00000000000000000003.q", now.Add(-3*time.Hour), 7),
		writeOTLPQueueFile(t, metricDir, "metric-00000000000000000004.q.tmp", now, 20),
	}

	otherPath := filepath.Join(metricDir, "other.txt")
	if err := os.WriteFile(otherPath, []byte("other"), 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", otherPath, err)
	}
	paths = append(paths, otherPath)

	params := map[string]any{
		"endpoint": "collector.example:4317",
		"persistence": map[string]any{
			"path":                  persistencePath,
			"metrics_queue_max_age": "1h",
		},
	}

	items, oldest, ok := ScanQueuedOnDisk(params)
	if !ok {
		t.Fatal("ScanQueuedOnDisk() ok = false, want true")
	}
	if items != 15 {
		t.Errorf("ScanQueuedOnDisk() items = %d, want 15", items)
	}
	difference := oldest.Sub(oldestSavedAt)
	if difference < 0 {
		difference = -difference
	}
	if difference >= time.Second {
		t.Errorf("ScanQueuedOnDisk() oldest = %v, want within one second of %v", oldest, oldestSavedAt)
	}

	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("Stat(%q) after scan error = %v", path, err)
		}
	}
}

func TestScanQueuedOnDiskEmptyAndOff(t *testing.T) {
	resetQueueScanCacheForTest()
	t.Cleanup(resetQueueScanCacheForTest)

	persistencePath := t.TempDir()
	params := map[string]any{
		"endpoint": "collector.example:4317",
		"persistence": map[string]any{
			"path": persistencePath,
		},
	}

	items, oldest, ok := ScanQueuedOnDisk(params)
	if !ok {
		t.Fatal("ScanQueuedOnDisk() ok = false, want true")
	}
	if items != 0 {
		t.Errorf("ScanQueuedOnDisk() items = %d, want 0", items)
	}
	if !oldest.IsZero() {
		t.Errorf("ScanQueuedOnDisk() oldest = %v, want zero time", oldest)
	}

	resetQueueScanCacheForTest()
	invalidParams := map[string]any{
		"endpoint": "collector.example:4317",
		"protocol": "smoke",
	}
	if _, _, ok := ScanQueuedOnDisk(invalidParams); ok {
		t.Error("ScanQueuedOnDisk() with invalid params ok = true, want false")
	}
}

func TestScanQueuedOnDiskCaches(t *testing.T) {
	resetQueueScanCacheForTest()
	t.Cleanup(resetQueueScanCacheForTest)

	persistencePath := t.TempDir()
	metricDir := filepath.Join(persistencePath, "metricqueue")
	if err := os.MkdirAll(metricDir, 0o750); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	params := map[string]any{
		"endpoint": "collector.example:4317",
		"persistence": map[string]any{
			"path": persistencePath,
		},
	}

	now := time.Now()
	writeOTLPQueueFile(t, metricDir, "metric-00000000000000000001.q", now, 4)

	items, _, ok := ScanQueuedOnDisk(params)
	if !ok {
		t.Fatal("first ScanQueuedOnDisk() ok = false, want true")
	}
	if items != 4 {
		t.Fatalf("first ScanQueuedOnDisk() items = %d, want 4", items)
	}

	writeOTLPQueueFile(t, metricDir, "metric-00000000000000000002.q", now, 6)

	items, _, ok = ScanQueuedOnDisk(params)
	if !ok {
		t.Fatal("second ScanQueuedOnDisk() ok = false, want true")
	}
	if items != 4 {
		t.Errorf("cached ScanQueuedOnDisk() items = %d, want 4", items)
	}

	resetQueueScanCacheForTest()
	items, _, ok = ScanQueuedOnDisk(params)
	if !ok {
		t.Fatal("ScanQueuedOnDisk() after reset ok = false, want true")
	}
	if items != 10 {
		t.Errorf("ScanQueuedOnDisk() after reset items = %d, want 10", items)
	}
}
