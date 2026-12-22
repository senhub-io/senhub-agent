package configuration

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

func TestLoadFromDiskWithRemovedMultiFile(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent.yaml")
	senhubPath := filepath.Join(dir, "strategies.d", "20-senhub.yaml")
	eventPath := filepath.Join(dir, "strategies.d", "30-event.yaml")

	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
`)
	writeFile(t, filepath.Join(dir, "strategies.d", "10-http.yaml"), `http:
  port: 8080
`)
	writeFile(t, senhubPath, `senhub:
  interval: 5s
`)
	writeFile(t, eventPath, `event:
  server_url: https://events.example.com
`)
	writeFile(t, filepath.Join(dir, "probes.d", "10-cpu.yaml"), `- name: cpu
  type: cpu
  params: {}
`)

	got, notices, err := LoadFromDiskWithRemoved(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDiskWithRemoved: %v", err)
	}
	if len(got.Storage) != 1 || got.Storage[0].Name != "http" {
		t.Fatalf("Storage = %#v, want exactly [http]", got.Storage)
	}
	if len(notices) != 2 {
		t.Fatalf("got %d notices, want 2: %#v", len(notices), notices)
	}

	wantFiles := map[string]string{"senhub": senhubPath, "event": eventPath}
	for output, wantFile := range wantFiles {
		found := false
		for _, notice := range notices {
			if notice.Output != output {
				continue
			}
			found = true
			if notice.File != wantFile || !filepath.IsAbs(notice.File) {
				t.Errorf("%s notice File = %q, want absolute %q", output, notice.File, wantFile)
			}
			if notice.RemovedIn != "0.7.5" {
				t.Errorf("%s notice RemovedIn = %q", output, notice.RemovedIn)
			}
			info, ok := LookupRemovedOutput(output)
			if !ok || notice.Replacement != info.Replacement {
				t.Errorf("%s notice Replacement = %q", output, notice.Replacement)
			}
		}
		if !found {
			t.Errorf("missing notice for %s", output)
		}
	}

	again, err := LoadFromDisk(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDisk: %v", err)
	}
	if !reflect.DeepEqual(got, again) {
		t.Fatalf("LoadFromDisk data differs:\nfirst: %#v\nsecond: %#v", got, again)
	}
}

func TestLoadFromDiskWithRemovedMonolithicPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent-config.yaml")
	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
storage:
  - name: senhub
    params:
      interval: 5s
  - name: http
    params:
      port: 8080
  - name: otlp
    params:
      endpoint: http://127.0.0.1:4318
probes:
  - name: cpu
    type: cpu
    params: {}
`)

	got, notices, err := LoadFromDiskWithRemoved(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDiskWithRemoved: %v", err)
	}
	if len(got.Storage) != 2 || got.Storage[0].Name != "http" || got.Storage[1].Name != "otlp" {
		t.Fatalf("Storage = %#v, want [http otlp]", got.Storage)
	}
	if len(notices) != 1 || notices[0].Output != "senhub" || notices[0].File != configPath || notices[0].RemovedIn != "0.7.5" {
		t.Fatalf("notices = %#v, want one senhub notice for %s", notices, configPath)
	}
}

func TestLoadFromDiskWithRemovedDropsInlineEvent(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent-config.yaml")
	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
storage:
  - name: event
    params:
      server_url: https://events.example.com
  - name: http
    params:
      port: 8080
`)

	got, notices, err := LoadFromDiskWithRemoved(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDiskWithRemoved: %v", err)
	}
	if len(got.Storage) != 1 || got.Storage[0].Name != "http" {
		t.Fatalf("Storage = %#v, want exactly [http]", got.Storage)
	}
	if len(notices) != 1 || notices[0].Output != "event" || notices[0].File != configPath {
		t.Fatalf("notices = %#v, want one event notice for %s", notices, configPath)
	}
}

func TestLoadFromDiskWithRemovedLogStrategies(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent-config.yaml")
	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
storage:
  - name: otlp
    params:
      endpoint: http://127.0.0.1:4318
probes:
  - name: ev
    type: event
    log_strategies: [event]
    params:
      port: 8090
  - name: mixed
    type: cpu
    log_strategies: [event, otlp]
    params: {}
`)

	got, notices, err := LoadFromDiskWithRemoved(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDiskWithRemoved: %v", err)
	}

	var evFound, mixedFound bool
	for i := range got.Probes {
		switch got.Probes[i].Name {
		case "ev":
			evFound = true
			if want := []string{"event"}; !reflect.DeepEqual(got.Probes[i].LogStrategies, want) {
				t.Errorf("ev LogStrategies = %#v, want %#v", got.Probes[i].LogStrategies, want)
			}
		case "mixed":
			mixedFound = true
			if want := []string{"otlp"}; !reflect.DeepEqual(got.Probes[i].LogStrategies, want) {
				t.Errorf("mixed LogStrategies = %#v, want %#v", got.Probes[i].LogStrategies, want)
			}
		}
	}
	if !evFound || !mixedFound {
		t.Fatalf("probes = %#v, want ev and mixed", got.Probes)
	}

	if len(notices) != 2 {
		t.Fatalf("notices = %#v, want two probe notices", notices)
	}
	for _, notice := range notices {
		switch notice.Probe {
		case "ev":
			if !notice.NoLogOutput {
				t.Errorf("ev notice NoLogOutput = false, want true")
			}
		case "mixed":
			if notice.NoLogOutput {
				t.Errorf("mixed notice NoLogOutput = true, want false")
			}
		}
	}
	seen := map[string]bool{}
	for _, notice := range notices {
		if notice.Output != "event" || notice.RemovedIn != "0.7.5" {
			t.Errorf("unexpected notice: %#v", notice)
		}
		seen[notice.Probe] = true
	}
	if !seen["ev"] || !seen["mixed"] {
		t.Errorf("notice probes = %#v, want ev and mixed", seen)
	}
}

func TestLoadFromDiskWithRemovedEnvironmentLogStrategies(t *testing.T) {
	t.Setenv("SENHUB_PROBE_EVX_TYPE", "event")
	t.Setenv("SENHUB_PROBE_EVX_LOG_STRATEGIES", "event,otlp")

	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent.yaml")
	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
`)

	got, notices, err := LoadFromDiskWithRemoved(configPath, loaderTestLogger(t))
	if err != nil {
		t.Fatalf("LoadFromDiskWithRemoved: %v", err)
	}

	found := false
	for _, probe := range got.Probes {
		if !strings.EqualFold(probe.Name, "evx") {
			continue
		}
		found = true
		if want := []string{"otlp"}; !reflect.DeepEqual(probe.LogStrategies, want) {
			t.Errorf("evx LogStrategies = %#v, want %#v", probe.LogStrategies, want)
		}
	}
	if !found {
		t.Fatalf("probes = %#v, want env probe evx", got.Probes)
	}

	foundNotice := false
	for _, notice := range notices {
		if strings.EqualFold(notice.Probe, "evx") && notice.Output == "event" {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Errorf("notices = %#v, want an event notice for evx", notices)
	}
}

func TestLoadFromDiskRemovedOutputWarningDeduplicated(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent-config.yaml")
	writeFile(t, configPath, `config_version: 2
agent:
  key: "k1"
  mode: offline
storage:
  - name: senhub
    params:
      interval: 5s
  - name: http
    params:
      port: 8080
`)

	var buf bytes.Buffer
	l := zerolog.New(&buf).Level(zerolog.WarnLevel)
	log := logger.NewModuleLogger((*logger.Logger)(&l), "t")
	for i := 0; i < 2; i++ {
		if _, err := LoadFromDisk(configPath, log); err != nil {
			t.Fatalf("load %d: %v", i+1, err)
		}
	}

	warnings := 0
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, `"level":"warn"`) &&
			strings.Contains(line, `"output":"senhub"`) &&
			strings.Contains(line, "agent-config.yaml") {
			warnings++
		}
	}
	if warnings != 1 {
		t.Fatalf("got %d senhub warnings, want exactly 1; logs:\n%s", warnings, buf.String())
	}
}

func TestToAgentStateMapsEveryField(t *testing.T) {
	notices := []RemovedOutputNotice{{
		Output:      "event",
		File:        "/tmp/event.yaml",
		Probe:       "cpu",
		RemovedIn:   "0.7.5",
		Replacement: "replacement text",
	}}
	want := []agentstate.RemovedOutput{{
		Output:      "event",
		File:        "/tmp/event.yaml",
		Probe:       "cpu",
		RemovedIn:   "0.7.5",
		Replacement: "replacement text",
	}}
	if got := ToAgentState(notices); !reflect.DeepEqual(got, want) {
		t.Fatalf("ToAgentState() = %#v, want %#v", got, want)
	}
}
