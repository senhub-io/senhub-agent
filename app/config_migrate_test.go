package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const monolithicConfig = `config_version: 2
agent:
  key: "k"
storage:
  - name: http
    params: {port: 8080}
probes:
  - name: cpu
    type: cpu
`

func runMigrate(t *testing.T, path string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code := runMigrateConfig(path, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRunMigrateConfigEmptyPath(t *testing.T) {
	code, _, stderr := runMigrate(t, "")
	if code == 0 {
		t.Fatal("empty config path returned exit code 0, want non-zero")
	}
	if !strings.Contains(stderr, "no config path") {
		t.Errorf("stderr = %q, want it to contain \"no config path\"", stderr)
	}
}

func TestRunMigrateConfigMonolithic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(path, []byte(monolithicConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runMigrate(t, path)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "backup written") {
		t.Errorf("stdout = %q, want it to contain \"backup written\"", stdout)
	}
	if !strings.Contains(stdout, "Migration complete") {
		t.Errorf("stdout = %q, want it to contain \"Migration complete\"", stdout)
	}

	// The backup file announced on stdout must exist.
	backup := ""
	for _, line := range strings.Split(stdout, "\n") {
		if trimmed := strings.TrimSpace(line); strings.HasPrefix(trimmed, "[OK] backup written:") {
			backup = strings.TrimSpace(strings.TrimPrefix(trimmed, "[OK] backup written:"))
		}
	}
	if backup == "" {
		t.Fatalf("stdout does not announce a backup path: %q", stdout)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Errorf("announced backup %q does not exist: %v", backup, err)
	}

	// agent.yaml must no longer carry probes; probes.d/ must have fragments.
	agentYAML, err := os.ReadFile(filepath.Join(dir, "agent.yaml"))
	if err != nil {
		t.Fatalf("reading agent.yaml: %v", err)
	}
	if strings.Contains(string(agentYAML), "probes:") {
		t.Errorf("agent.yaml still contains \"probes:\":\n%s", agentYAML)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "probes.d"))
	if err != nil || len(entries) == 0 {
		t.Errorf("probes.d/ contains no fragment files (err: %v)", err)
	}
}

func TestRunMigrateConfigIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(path, []byte(monolithicConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runMigrate(t, path); code != 0 {
		t.Fatalf("first run: exit code = %d, want 0; stderr = %q", code, stderr)
	}
	code, stdout, stderr := runMigrate(t, path)
	if code != 0 {
		t.Fatalf("second run: exit code = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "nothing to do") {
		t.Errorf("second run stdout = %q, want it to contain \"nothing to do\"", stdout)
	}
}

func TestRunMigrateConfigMissingFile(t *testing.T) {
	code, _, _ := runMigrate(t, filepath.Join(t.TempDir(), "absent.yaml"))
	if code == 0 {
		t.Error("missing config file returned exit code 0, want non-zero")
	}
}

func TestRunMigrateConfigInvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	invalid := "probes: ["
	if err := os.WriteFile(path, []byte(invalid), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, _ := runMigrate(t, path)
	if code == 0 {
		t.Error("invalid YAML returned exit code 0, want non-zero")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != invalid {
		t.Errorf("source file was modified on failure:\nbefore: %q\nafter:  %q", invalid, after)
	}
}
