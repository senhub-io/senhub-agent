package configuration

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/logger"
)

const refusalLogAgentYAML = `config_version: 1
agent:
  key: 11111111-1111-4111-8111-111111111111
probes: []
storage: [{name: http}]
`

const refusalLogMessage = "Managed element not applied: a parameter names a network path"

type refusalLogConfiguration interface {
	Start(context.Context) error
	Shutdown(context.Context) error
	reloadConfiguration(bool) (bool, error)
}

type refusalLogHarness struct {
	t      *testing.T
	buf    *lockedBuffer
	zl     zerolog.Logger
	config refusalLogConfiguration

	mu     sync.Mutex
	probes []extension.ManagedProbe
}

func refusalLogSetup(t *testing.T) (*refusalLogHarness, func(string) int) {
	t.Helper()

	var buf lockedBuffer
	h := &refusalLogHarness{t: t, buf: &buf}
	h.zl = zerolog.New(h.buf)

	previousLogger := log.Logger
	log.Logger = h.zl

	extension.ResetForTest()
	extension.Register(extension.Extension{
		Name: "x",
		New: func(extension.Host) (extension.Service, error) {
			return nil, nil
		},
		Overlay: func(target extension.OverlayTarget) {
			h.mu.Lock()
			probes := append([]extension.ManagedProbe(nil), h.probes...)
			h.mu.Unlock()

			for _, probe := range probes {
				target.AddProbe(probe)
			}
		},
	})

	t.Cleanup(func() {
		log.Logger = previousLogger
		extension.ResetForTest()
	})

	return h, h.refusalLogCount
}

func (h *refusalLogHarness) refusalLogSetProbes(probes ...extension.ManagedProbe) {
	h.t.Helper()
	h.mu.Lock()
	h.probes = append([]extension.ManagedProbe(nil), probes...)
	h.mu.Unlock()
}

func (h *refusalLogHarness) refusalLogStart() {
	h.t.Helper()

	cfg := filepath.Join(h.t.TempDir(), "agent.yaml")
	if err := os.WriteFile(cfg, []byte(refusalLogAgentYAML), 0o600); err != nil {
		h.t.Fatalf("write agent.yaml: %v", err)
	}

	h.config = NewLocalConfiguration(
		&cliArgs.ParsedArgs{ConfigPath: cfg},
		(*logger.Logger)(&h.zl),
	)
	if err := h.config.Start(context.Background()); err != nil {
		h.t.Fatalf("Start: %v", err)
	}

	config := h.config
	h.t.Cleanup(func() {
		if err := config.Shutdown(context.Background()); err != nil {
			h.t.Errorf("Shutdown: %v", err)
		}
	})
}

func (h *refusalLogHarness) refusalLogReload() {
	h.t.Helper()
	if _, err := h.config.reloadConfiguration(false); err != nil {
		h.t.Fatalf("reloadConfiguration: %v", err)
	}
}

func (h *refusalLogHarness) refusalLogCount(param string) int {
	return h.refusalLogCountMatching("", param)
}

func (h *refusalLogHarness) refusalLogCountMatching(name, param string) int {
	h.t.Helper()

	paramField := `"param":` + strconv.Quote(param)
	nameField := ""
	if name != "" {
		nameField = `"name":` + strconv.Quote(name)
	}

	count := 0
	for _, line := range strings.Split(h.buf.String(), "\n") {
		if !strings.Contains(line, refusalLogMessage) || !strings.Contains(line, paramField) {
			continue
		}
		if nameField != "" && !strings.Contains(line, nameField) {
			continue
		}
		count++
	}
	return count
}

func refusalLogProbe(name, path, bookmarkPath string) extension.ManagedProbe {
	return extension.ManagedProbe{
		Name:     name,
		Type:     "filetail",
		Enabled:  true,
		Interval: 30,
		Params: map[string]any{
			"paths":         []any{path},
			"bookmark_path": bookmarkPath,
		},
	}
}

func TestRefusalLoggedOnceAtStart(t *testing.T) {
	h, count := refusalLogSetup(t)
	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		`\\marker-srv\share\a.log`,
		"/var/lib/a.bookmark",
	))
	h.refusalLogStart()

	if got := count("paths"); got != 1 {
		t.Fatalf("paths refusals after Start = %d, want 1", got)
	}

	h.refusalLogReload()
	h.refusalLogReload()

	if got := count("paths"); got != 1 {
		t.Fatalf("paths refusals after reloads = %d, want 1", got)
	}
}

func TestRefusalLoggedAgainWhenReasonChanges(t *testing.T) {
	h, count := refusalLogSetup(t)
	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		`\\marker-srv\share\a.log`,
		"/var/lib/a.bookmark",
	))
	h.refusalLogStart()

	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		"/var/log/a.log",
		`\\marker-srv\share\b`,
	))
	h.refusalLogReload()

	if got := count("bookmark_path"); got != 1 {
		t.Fatalf("bookmark_path refusals = %d, want 1", got)
	}
	if got := count("paths"); got != 1 {
		t.Fatalf("paths refusals = %d, want 1", got)
	}

	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		`\\marker-srv\share\a.log`,
		"/var/lib/a.bookmark",
	))
	h.refusalLogReload()

	if got := count("paths"); got != 2 {
		t.Fatalf("paths refusals after reason returns = %d, want 2", got)
	}
}

func TestRefusalLoggedAgainAfterItEnded(t *testing.T) {
	h, count := refusalLogSetup(t)
	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		`\\marker-srv\share\a.log`,
		"/var/lib/a.bookmark",
	))
	h.refusalLogStart()

	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		"/var/log/a.log",
		"/var/lib/a.bookmark",
	))
	h.refusalLogReload()

	if got := count("paths"); got != 1 {
		t.Fatalf("paths refusals after acceptance = %d, want 1", got)
	}

	h.refusalLogSetProbes(refusalLogProbe(
		"fleet-log",
		`\\marker-srv\share\a.log`,
		"/var/lib/a.bookmark",
	))
	h.refusalLogReload()

	if got := count("paths"); got != 2 {
		t.Fatalf("paths refusals after renewed refusal = %d, want 2", got)
	}
}

func TestRefusalLoggedPerElement(t *testing.T) {
	h, count := refusalLogSetup(t)
	h.refusalLogSetProbes(
		refusalLogProbe(
			"fleet-log",
			`\\marker-srv\share\a.log`,
			"/var/lib/a.bookmark",
		),
		refusalLogProbe(
			"fleet-log-2",
			`\\marker-srv\share\a.log`,
			"/var/lib/a.bookmark",
		),
	)
	h.refusalLogStart()

	if got := count("paths"); got != 2 {
		t.Fatalf("paths refusals = %d, want 2", got)
	}
	for _, name := range []string{"fleet-log", "fleet-log-2"} {
		if got := h.refusalLogCountMatching(name, "paths"); got != 1 {
			t.Errorf("paths refusals for %q = %d, want 1", name, got)
		}
	}
}

func TestRefusalLoggedOncePerCall(t *testing.T) {
	registerTestOutputSpecs()

	cfg := func() *LocalConfigurationData {
		return &LocalConfigurationData{
			Probes: []ProbeConfig{{
				Name:   "db",
				Type:   "x_unknown",
				Params: ProbeConfigParams{"endpoint": "local"},
			}},
			Storage: []StorageConfig{{
				Name:   "pushfix",
				Params: StorageConfigParams{"compression": "gzip"},
			}},
		}
	}

	tests := []struct {
		name    string
		refuse  func(target *overlayTarget) bool
		message string
		kind    string
		element string
	}{
		{
			name: "probe added with unresolved reference",
			refuse: func(target *overlayTarget) bool {
				return target.AddProbe(extension.ManagedProbe{
					Name:    "new",
					Type:    "x_unknown",
					Enabled: true,
					Params:  map[string]any{"mode": "${env:HOME}"},
				})
			},
			message: "Managed probe not added",
			kind:    "probe",
			element: "new",
		},
		{
			name: "probe adopted with unresolved reference",
			refuse: func(target *overlayTarget) bool {
				return target.AdoptProbe(extension.ManagedProbe{
					Name:    "db",
					Type:    "x_unknown",
					Enabled: true,
					Params:  map[string]any{"mode": "${env:HOME}"},
				})
			},
			message: "Adoption not applied",
			kind:    "probe",
			element: "db",
		},
		{
			name: "output added with unknown type",
			refuse: func(target *overlayTarget) bool {
				return target.AddOutput(extension.ManagedOutput{
					Name:    "nospec",
					Type:    "nospec",
					Enabled: true,
					Params:  map[string]any{"a": "b"},
				})
			},
			message: "Managed output not added",
			kind:    "output",
			element: "nospec",
		},
		{
			name: "output adopted with another type",
			refuse: func(target *overlayTarget) bool {
				return target.AdoptOutput(extension.ManagedOutput{
					Name:    "pushfix",
					Type:    "pullfix",
					Enabled: true,
				})
			},
			message: "Adoption not applied",
			kind:    "output",
			element: "pushfix",
		},
		{
			name: "output adopted with unresolved reference",
			refuse: func(target *overlayTarget) bool {
				return target.AdoptOutput(extension.ManagedOutput{
					Name:    "pushfix",
					Type:    "pushfix",
					Enabled: true,
					Params:  map[string]any{"compression": "${env:HOME}"},
				})
			},
			message: "Adoption not applied",
			kind:    "output",
			element: "pushfix",
		},
		{
			name: "output added with unresolved reference",
			refuse: func(target *overlayTarget) bool {
				target.cfg.Storage = nil
				return target.AddOutput(extension.ManagedOutput{
					Name:    "pushfix",
					Type:    "pushfix",
					Enabled: true,
					Params:  map[string]any{"compression": "${env:HOME}"},
				})
			},
			message: "Managed output not added",
			kind:    "output",
			element: "pushfix",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var buf lockedBuffer
			originalLogger := log.Logger
			log.Logger = zerolog.New(&buf)
			t.Cleanup(func() { log.Logger = originalLogger })

			check := func(target *overlayTarget, wantLines int) {
				t.Helper()
				if tc.refuse(target) {
					t.Fatalf("refused operation returned true; log output %q", buf.String())
				}
				if got := strings.Count(buf.String(), "\n"); got != wantLines {
					t.Fatalf("got %d log lines, want %d; log output %q", got, wantLines, buf.String())
				}
				if !strings.Contains(buf.String(), tc.message) {
					t.Fatalf("log output %q does not contain message %q", buf.String(), tc.message)
				}
			}

			first := &overlayTarget{cfg: cfg(), extension: "x"}
			check(first, 1)

			second := &overlayTarget{cfg: cfg(), extension: "x", previous: first.reported}
			check(second, 1)

			third := &overlayTarget{
				cfg:       cfg(),
				extension: "x",
				previous: map[string]string{
					"x\x00" + elementKey(tc.kind, tc.element): "other reason",
				},
			}
			check(third, 2)

			fourth := &overlayTarget{cfg: cfg(), extension: "y", previous: first.reported}
			check(fourth, 3)
		})
	}
}
