package configuration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/extension"
)

const noOutputAgentYAML = "config_version: 3\nagent:\n  key: agent-key-0001\nremote:\n  enabled: true\n"
const noOutputHTTPFragment = "http:\n  type: http\n  params:\n    port: 8080\n"
const noOutputWarning = "No output is configured: no probe runs until the server or a local file gives one"

func registerNoOutputExtension(t *testing.T, overlay func(extension.OverlayTarget)) {
	t.Helper()
	t.Cleanup(extension.ResetForTest)
	extension.Register(extension.Extension{
		Name:        "remote",
		ConfigBlock: "remote",
		New: func(extension.Host) (extension.Service, error) {
			return nil, nil
		},
		RunsWithoutOutput: func(block map[string]any, present bool) bool {
			return block["enabled"] == true
		},
		Overlay: overlay,
	})
}

func stopConfiguration(t *testing.T, lc *LocalConfiguration) {
	t.Helper()
	t.Cleanup(func() {
		if err := lc.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown configuration: %v", err)
		}
	})
}

func startNoOutputConfiguration(t *testing.T, root string) (*LocalConfiguration, *keyLogBuffer, error) {
	t.Helper()
	base, buf := newKeyLogger()
	lc := NewLocalConfiguration(&cliArgs.ParsedArgs{
		ConfigPath: filepath.Join(root, "agent.yaml"),
	}, base)
	lc.newWatcher = func() (*fsnotify.Watcher, error) {
		return nil, errors.New("no watcher")
	}
	agentstate.ResetEventsForTest()
	stopConfiguration(t, lc)
	err := lc.Start(context.Background())
	return lc, buf, err
}

func TestStartWithoutOutputRequiresReachableExtension(t *testing.T) {
	tests := []struct {
		name     string
		yaml     string
		register bool
	}{
		{name: "without extension", yaml: noOutputAgentYAML},
		{name: "extension disabled", yaml: strings.Replace(noOutputAgentYAML, "enabled: true", "enabled: false", 1), register: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTestFile(t, root, "agent.yaml", tc.yaml)
			if tc.register {
				registerNoOutputExtension(t, nil)
			} else {
				t.Cleanup(extension.ResetForTest)
			}
			_, _, err := startNoOutputConfiguration(t, root)
			if !errors.Is(err, extension.ErrNoOutput) {
				t.Fatalf("Start error = %v, want ErrNoOutput", err)
			}
		})
	}
}

func TestStartWithoutOutputWarnsOnce(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", noOutputAgentYAML)
	registerNoOutputExtension(t, nil)
	lc, buf, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !lc.GetConfiguration().NoOutput {
		t.Fatal("GetConfiguration().NoOutput = false, want true")
	}
	for i := 0; i < 2; i++ {
		if err := lc.Reload(); err != nil {
			t.Fatalf("Reload %d: %v", i+1, err)
		}
	}
	if got := strings.Count(buf.String(), noOutputWarning); got != 1 {
		t.Fatalf("warning count = %d, want 1; log:\n%s", got, buf.String())
	}
}

func TestRunningReloadRefusesToRemoveLastOutputButRestoreAllowsIt(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", noOutputAgentYAML)
	writeTestFile(t, root, "strategies.d/00-http.yaml", noOutputHTTPFragment)
	registerNoOutputExtension(t, nil)
	lc, _, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "strategies.d", "00-http.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := lc.Reload(); !errors.Is(err, extension.ErrNoOutput) {
		t.Fatalf("Reload error = %v, want ErrNoOutput", err)
	}
	if got := len(lc.GetConfiguration().StorageConfig); got != 1 {
		t.Fatalf("outputs after refused reload = %d, want 1", got)
	}
	if err := lc.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	cfg := lc.GetConfiguration()
	if len(cfg.StorageConfig) != 0 || !cfg.NoOutput {
		t.Fatalf("configuration after Restore = %+v, want no output", cfg)
	}
}

func TestRunningWithoutOutputAcceptsProbeReloadAndOutputReturn(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", noOutputAgentYAML)
	writeTestFile(t, root, "probes.d/01-host.yaml", "- name: cpu\n  type: cpu\n  params:\n    interval: 60\n")
	registerNoOutputExtension(t, nil)
	lc, _, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	writeTestFile(t, root, "probes.d/01-host.yaml", "- name: cpu\n  type: cpu\n  params:\n    interval: 30\n")
	if err := lc.Reload(); err != nil {
		t.Fatalf("probe Reload: %v", err)
	}
	writeTestFile(t, root, "strategies.d/00-http.yaml", noOutputHTTPFragment)
	if err := lc.Reload(); err != nil {
		t.Fatalf("output Reload: %v", err)
	}
	cfg := lc.GetConfiguration()
	if len(cfg.StorageConfig) != 1 || cfg.NoOutput {
		t.Fatalf("configuration after output return = %+v, want one output", cfg)
	}
}

func TestRestoreWithoutEnabledExtensionIsRefused(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", strings.Replace(noOutputAgentYAML, "enabled: true", "enabled: false", 1))
	writeTestFile(t, root, "strategies.d/00-http.yaml", noOutputHTTPFragment)
	registerNoOutputExtension(t, nil)
	lc, _, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "strategies.d", "00-http.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := lc.Restore(); !errors.Is(err, extension.ErrNoOutput) {
		t.Fatalf("Restore error = %v, want ErrNoOutput", err)
	}
}

func TestOverlayOutputOnAnAgentWithoutOutput(t *testing.T) {
	registerTestOutputSpecs()
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", noOutputAgentYAML)
	add := true
	registerNoOutputExtension(t, func(target extension.OverlayTarget) {
		if !add {
			return
		}
		target.AddOutput(extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: true,
			Params:  map[string]any{"endpoint": "https://a.example"},
		})
	})
	lc, buf, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(lc.GetConfiguration().StorageConfig) != 1 {
		t.Fatal("overlay output is missing")
	}
	if strings.Contains(buf.String(), noOutputWarning) {
		t.Fatalf("unexpected no-output warning:\n%s", buf.String())
	}

	add = false
	if err := lc.Reload(); !errors.Is(err, extension.ErrNoOutput) {
		t.Fatalf("Reload without an output: got %v, want %v", err, extension.ErrNoOutput)
	}
	if len(lc.GetConfiguration().StorageConfig) != 1 {
		t.Fatal("output was lost after the rejected reload")
	}
	if err := lc.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !lc.GetConfiguration().NoOutput {
		t.Fatal("NoOutput is false after Restore")
	}
	if got := strings.Count(buf.String(), noOutputWarning); got != 1 {
		t.Fatalf("no-output warning count after Restore: got %d, want 1\n%s", got, buf.String())
	}
	if err := lc.Reload(); err != nil {
		t.Fatalf("Reload without an overlay output: %v", err)
	}
	if got := strings.Count(buf.String(), noOutputWarning); got != 1 {
		t.Fatalf("no-output warning count after Reload: got %d, want 1\n%s", got, buf.String())
	}

	add = true
	if err := lc.Reload(); err != nil {
		t.Fatalf("Reload with an overlay output: %v", err)
	}
	if len(lc.GetConfiguration().StorageConfig) != 1 {
		t.Fatal("overlay output is missing after Reload")
	}
	add = false
	if err := lc.Restore(); err != nil {
		t.Fatalf("second Restore: %v", err)
	}
	if !lc.GetConfiguration().NoOutput {
		t.Fatal("NoOutput is false after the second Restore")
	}
	if got := strings.Count(buf.String(), noOutputWarning); got != 2 {
		t.Fatalf("no-output warning count after the second Restore: got %d, want 2\n%s", got, buf.String())
	}
}

func TestOverlayLearnsWhetherTheLoadWasAccepted(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "agent.yaml", noOutputAgentYAML)
	writeTestFile(t, root, "strategies.d/00-http.yaml", noOutputHTTPFragment)

	var loads []bool
	t.Cleanup(extension.ResetForTest)
	extension.Register(extension.Extension{
		Name:        "remote",
		ConfigBlock: "remote",
		New: func(extension.Host) (extension.Service, error) {
			return nil, nil
		},
		RunsWithoutOutput: func(block map[string]any, present bool) bool {
			return block["enabled"] == true
		},
		Overlay: func(extension.OverlayTarget) {},
		OverlayLoaded: func(accepted bool) {
			loads = append(loads, accepted)
		},
	})

	lc, _, err := startNoOutputConfiguration(t, root)
	if err != nil {
		t.Fatal(err)
	}
	loads = nil

	if err := lc.Reload(); err != nil {
		t.Fatalf("Reload with the HTTP output failed: %v", err)
	}
	if len(loads) != 1 || !loads[0] {
		t.Fatalf("loads after accepted reload = %v, want [true]", loads)
	}

	if err := os.Remove(filepath.Join(root, "strategies.d", "00-http.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := lc.Reload(); err == nil {
		t.Fatal("Reload without the HTTP output succeeded, want error")
	}
	if len(loads) != 2 || !loads[0] || loads[1] {
		t.Fatalf("loads after refused reload = %v, want [true false]", loads)
	}

	writeTestFile(t, root, "strategies.d/00-http.yaml", noOutputHTTPFragment)
	writeTestFile(t, root, "probes.d/01-bad.yaml", "- name: bad\n  params: {}\n")
	if err := lc.Reload(); err == nil {
		t.Fatal("Reload with an invalid probe succeeded, want error")
	}
	if len(loads) != 3 || loads[2] {
		t.Fatalf("loads after invalid probe = %v, want [true false false]", loads)
	}
}

func TestWatcherShowsTheOverlayARemovedOutput(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "agent.yaml"), []byte(noOutputAgentYAML), 0o600); err != nil {
		t.Fatalf("write agent.yaml: %v", err)
	}
	strategies := filepath.Join(root, "strategies.d")
	if err := os.Mkdir(strategies, 0o750); err != nil {
		t.Fatalf("create strategies.d: %v", err)
	}
	fragment := filepath.Join(strategies, "00-http.yaml")
	if err := os.WriteFile(fragment, []byte(noOutputHTTPFragment), 0o600); err != nil {
		t.Fatalf("write HTTP fragment: %v", err)
	}

	var seen atomic.Int64
	registerNoOutputExtension(t, func(target extension.OverlayTarget) {
		seen.Store(int64(len(target.Outputs())))
	})
	base, buf := newKeyLogger()
	lc := NewLocalConfiguration(&cliArgs.ParsedArgs{
		ConfigPath: filepath.Join(root, "agent.yaml"),
	}, base)
	agentstate.ResetEventsForTest()
	stopConfiguration(t, lc)
	if err := lc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitFor := func(description string, condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			if condition() {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s\n%s", description, buf.String())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	if err := os.Remove(fragment); err != nil {
		t.Fatalf("remove HTTP fragment: %v", err)
	}
	waitFor("the overlay to see zero outputs and the reload refusal to be logged", func() bool {
		return seen.Load() == 0 && strings.Contains(buf.String(), "put the local file back")
	})
	if got := len(lc.GetConfiguration().StorageConfig); got != 1 {
		t.Fatalf("outputs after removing the fragment: got %d, want 1", got)
	}

	if err := os.WriteFile(fragment, []byte(noOutputHTTPFragment), 0o600); err != nil {
		t.Fatalf("restore HTTP fragment: %v", err)
	}
	waitFor("the overlay to see the restored output", func() bool {
		return seen.Load() == 1
	})
	if got := len(lc.GetConfiguration().StorageConfig); got != 1 {
		t.Fatalf("outputs after restoring the fragment: got %d, want 1", got)
	}
}
