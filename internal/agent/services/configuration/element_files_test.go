package configuration

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func writeLayout(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	agentYAML := "agent:\n  name: test\n"
	if content, ok := files["agent.yaml"]; ok {
		agentYAML = content
	}

	for name, content := range files {
		if name == "agent.yaml" {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("create parent directory for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	configPath := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(configPath, []byte(agentYAML), 0o600); err != nil {
		t.Fatalf("write agent.yaml: %v", err)
	}
	return configPath
}

func TestProbeSourceFilesCountsProbesPerFile(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"probes.d/10-one.yaml": "- name: a\n  type: redis\n  params:\n    host: localhost\n",
		"probes.d/20-two.yaml": "- name: b\n  type: ping\n- name: c\n  type: ping\n",
	})

	want := map[string]elementFile{
		"a": {File: "probes.d/10-one.yaml", Count: 1},
		"b": {File: "probes.d/20-two.yaml", Count: 2},
		"c": {File: "probes.d/20-two.yaml", Count: 2},
	}
	if got := probeSourceFiles(configPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("probeSourceFiles() = %#v, want %#v", got, want)
	}
}

func TestProbeSourceFilesNilWhenMonolithic(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"agent.yaml":           "probes:\n  - name: a\n    type: redis\n",
		"probes.d/10-one.yaml": "- name: b\n  type: ping\n",
	})

	if got := probeSourceFiles(configPath); got != nil {
		t.Fatalf("probeSourceFiles() = %#v, want nil", got)
	}
}

func TestOutputSourceFiles(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"strategies.d/00-http.yaml": "http:\n  port: 8080\n",
		"strategies.d/20-otlp.yaml": "otlp:\n  endpoint: http://localhost:4318\n",
		"strategies.d/30-two.yaml":  "prometheus:\n  port: 9100\nstatsd:\n  port: 8125\n",
	})

	want := map[string]elementFile{
		"http":       {File: "strategies.d/00-http.yaml", Count: 1},
		"otlp":       {File: "strategies.d/20-otlp.yaml", Count: 1},
		"prometheus": {File: "strategies.d/30-two.yaml", Count: 2},
		"statsd":     {File: "strategies.d/30-two.yaml", Count: 2},
	}
	if got := outputSourceFiles(configPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("outputSourceFiles() = %#v, want %#v", got, want)
	}
}

func TestListDetachedFiles(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"probes.d/20-redis.yaml.detached":    "- name: redis\n  type: redis\n",
		"probes.d/30-bad.yaml.detached":      "::: not yaml [",
		"probes.d/40-live.yaml":              "- name: live\n  type: ping\n",
		"strategies.d/20-otlp.yaml.detached": "otlp:\n  endpoint: http://localhost:4318\n",
		"strategies.d/30-two.yaml.detached":  "otlp:\n  endpoint: http://localhost:4318\nhttp:\n  port: 8080\n",
	})

	want := []extension.DetachedFile{
		{Kind: "probe", Name: "redis", Type: "redis", File: "probes.d/20-redis.yaml.detached"},
		{Kind: "probe", File: "probes.d/30-bad.yaml.detached", Unreadable: true},
		{Kind: "output", Name: "otlp", Type: "otlp", File: "strategies.d/20-otlp.yaml.detached"},
		{Kind: "output", File: "strategies.d/30-two.yaml.detached", Unreadable: true},
	}
	if got := ListDetachedFiles(configPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("ListDetachedFiles() = %#v, want %#v", got, want)
	}
}

func TestRenameElementFileRoundTrip(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		content string
	}{
		{
			name:    "probe",
			file:    "probes.d/20-redis.yaml",
			content: "- name: redis\n  type: redis\n",
		},
		{
			name:    "output",
			file:    "strategies.d/20-otlp.yaml",
			content: "otlp:\n  endpoint: http://localhost:4318\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := writeLayout(t, map[string]string{tt.file: tt.content})
			original := filepath.Join(filepath.Dir(configPath), filepath.FromSlash(tt.file))
			detached := original + ".detached"

			if err := RenameElementFile(configPath, tt.file, true); err != nil {
				t.Fatalf("detach: %v", err)
			}
			if _, err := os.Stat(original); !os.IsNotExist(err) {
				t.Fatalf("original still exists or returned an unexpected error: %v", err)
			}
			// #nosec G304 - path is under the test directory
			raw, err := os.ReadFile(detached)
			if err != nil {
				t.Fatalf("read detached file: %v", err)
			}
			if string(raw) != tt.content {
				t.Fatalf("detached content = %q, want %q", raw, tt.content)
			}

			if err := RenameElementFile(configPath, tt.file, true); err == nil {
				t.Fatal("second detach succeeded, want an error")
			}

			if err := RenameElementFile(configPath, tt.file, false); err != nil {
				t.Fatalf("reattach: %v", err)
			}
			if _, err := os.Stat(detached); !os.IsNotExist(err) {
				t.Fatalf("detached file still exists or returned an unexpected error: %v", err)
			}
			// #nosec G304 - path is under the test directory
			raw, err = os.ReadFile(original)
			if err != nil {
				t.Fatalf("read restored file: %v", err)
			}
			if string(raw) != tt.content {
				t.Fatalf("restored content = %q, want %q", raw, tt.content)
			}
		})
	}
}

func TestRenameElementFileNeverOverwrites(t *testing.T) {
	const (
		file            = "probes.d/20-redis.yaml"
		plainContent    = "- name: plain\n  type: ping\n"
		detachedContent = "- name: detached\n  type: redis\n"
	)

	configPath := writeLayout(t, map[string]string{
		file:               plainContent,
		file + ".detached": detachedContent,
	})

	if err := RenameElementFile(configPath, file, true); err == nil {
		t.Fatal("detach succeeded, want an error")
	}
	if err := RenameElementFile(configPath, file, false); err == nil {
		t.Fatal("reattach succeeded, want an error")
	}

	root := filepath.Dir(configPath)
	// #nosec G304 - path is under the test directory
	plain, err := os.ReadFile(filepath.Join(root, "probes.d", "20-redis.yaml"))
	if err != nil {
		t.Fatalf("read original: %v", err)
	}
	// #nosec G304 - path is under the test directory
	detached, err := os.ReadFile(filepath.Join(root, "probes.d", "20-redis.yaml.detached"))
	if err != nil {
		t.Fatalf("read detached file: %v", err)
	}
	if string(plain) != plainContent {
		t.Fatalf("original content = %q, want %q", plain, plainContent)
	}
	if string(detached) != detachedContent {
		t.Fatalf("detached content = %q, want %q", detached, detachedContent)
	}
}

func TestRenameElementFileRefusesBadPaths(t *testing.T) {
	paths := []string{
		"20-redis.yaml",
		"probes.d/../agent.yaml",
		"probes.d/sub/x.yaml",
		"probes.d/.hidden.yaml",
		"probes.d/x.txt",
		"probes.d/x.yaml.detached",
		"/etc/passwd",
		"other.d/x.yaml",
		`probes.d\x.yaml`,
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			configPath := writeLayout(t, nil)
			if err := RenameElementFile(configPath, path, true); err == nil {
				t.Fatalf("RenameElementFile(%q) succeeded, want an error", path)
			}
		})
	}
}

func TestRenameElementFileRefusesMonolithic(t *testing.T) {
	const file = "probes.d/20-redis.yaml"
	const content = "- name: redis\n  type: redis\n"

	configPath := writeLayout(t, map[string]string{
		"agent.yaml": "agent:\n  name: test\nstorage:\n  otlp:\n    endpoint: http://localhost:4318\n",
		file:         content,
	})

	if err := RenameElementFile(configPath, file, true); err == nil {
		t.Fatal("RenameElementFile() succeeded for a monolithic configuration")
	}

	original := filepath.Join(filepath.Dir(configPath), "probes.d", "20-redis.yaml")
	// #nosec G304 - path is under the test directory
	raw, err := os.ReadFile(original)
	if err != nil {
		t.Fatalf("read original: %v", err)
	}
	if string(raw) != content {
		t.Fatalf("original content = %q, want %q", raw, content)
	}
	if _, err := os.Stat(original + ".detached"); !os.IsNotExist(err) {
		t.Fatalf("detached file exists or returned an unexpected error: %v", err)
	}
}

func TestElementDirWritable(t *testing.T) {
	configPath := writeLayout(t, nil)
	root := filepath.Dir(configPath)
	probesDir := filepath.Join(root, "probes.d")
	if err := os.Mkdir(probesDir, 0o750); err != nil {
		t.Fatalf("create probes.d: %v", err)
	}

	if err := ElementDirWritable(configPath, "probes.d"); err != nil {
		t.Fatalf("ElementDirWritable(probes.d): %v", err)
	}
	entries, err := os.ReadDir(probesDir)
	if err != nil {
		t.Fatalf("read probes.d: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("probes.d has %d leftover entries, want none", len(entries))
	}

	if err := ElementDirWritable(configPath, "etc"); err == nil {
		t.Fatal("ElementDirWritable(etc) succeeded, want an error")
	}
	if err := ElementDirWritable(configPath, "strategies.d"); err == nil {
		t.Fatal("ElementDirWritable() succeeded for a missing strategies.d")
	}
}

func TestElementDirWritableReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only directory permissions are not enforced")
	}

	configPath := writeLayout(t, nil)
	probesDir := filepath.Join(filepath.Dir(configPath), "probes.d")
	if err := os.Mkdir(probesDir, 0o750); err != nil {
		t.Fatalf("create probes.d: %v", err)
	}
	// #nosec G302 - the test needs a read-only directory
	if err := os.Chmod(probesDir, 0o555); err != nil {
		t.Fatalf("make probes.d read-only: %v", err)
	}
	t.Cleanup(func() {
		// #nosec G302 - the test needs a read-only directory
		if err := os.Chmod(probesDir, 0o750); err != nil {
			t.Errorf("restore probes.d permissions: %v", err)
		}
	})

	if err := ElementDirWritable(configPath, "probes.d"); err == nil {
		t.Fatal("ElementDirWritable() succeeded in a read-only directory")
	}
}

func TestLoaderIgnoresDetachedFile(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"probes.d/20-redis.yaml.detached": "- name: redis\n  type: redis\n",
		"probes.d/10-ping.yaml":           "- name: p\n  type: ping\n",
	})

	data, err := LoadFromDisk(configPath, nil)
	if err != nil {
		t.Fatalf("LoadFromDisk(): %v", err)
	}
	if len(data.Probes) != 1 || data.Probes[0].Name != "p" || data.Probes[0].Type != "ping" {
		t.Fatalf("loaded probes = %#v, want only probe p of type ping", data.Probes)
	}

	ignored := ignoredFragments(filepath.Join(filepath.Dir(configPath), "probes.d"))
	if len(ignored) != 0 {
		t.Fatalf("ignoredFragments() = %v, want empty", ignored)
	}
}

func TestOverlayTargetReportsFiles(t *testing.T) {
	configPath := writeLayout(t, map[string]string{
		"probes.d/20-two.yaml":      "- name: b\n  type: ping\n- name: c\n  type: ping\n",
		"strategies.d/20-otlp.yaml": "otlp:\n  endpoint: http://localhost:4318\n",
	})

	data, err := LoadFromDisk(configPath, nil)
	if err != nil {
		t.Fatalf("LoadFromDisk(): %v", err)
	}
	target := &overlayTarget{cfg: &data, configPath: configPath}

	probes := target.Probes()
	if len(probes) != 2 {
		t.Fatalf("Probes() returned %d probes, want 2: %#v", len(probes), probes)
	}
	for i, name := range []string{"b", "c"} {
		probe := probes[i]
		if probe.Name != name || probe.Type != "ping" {
			t.Errorf("probe %d = %#v, want name %q and type ping", i, probe, name)
		}
		if probe.File != "probes.d/20-two.yaml" || probe.FileProbes != 2 {
			t.Errorf("probe %q source = %q with count %d, want probes.d/20-two.yaml with count 2", name, probe.File, probe.FileProbes)
		}
	}

	wantOutputs := []extension.OverlayOutput{
		{Name: "otlp", Type: "otlp", File: "strategies.d/20-otlp.yaml", FileOutputs: 1, Params: map[string]any{"endpoint": "http://localhost:4318"}, TargetParams: []string{"endpoint"}},
	}
	if got := target.Outputs(); !reflect.DeepEqual(got, wantOutputs) {
		t.Fatalf("Outputs() = %#v, want %#v", got, wantOutputs)
	}
}
