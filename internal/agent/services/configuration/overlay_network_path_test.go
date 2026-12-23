package configuration

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"senhub-agent.go/internal/agent/services/extension"
)

const testUNC = `\\marker-srv\share\a.log`

func testBool(v bool) *bool { return &v }

func testTarget() (*overlayTarget, *LocalConfigurationData) {
	cfg := &LocalConfigurationData{}
	return &overlayTarget{cfg: cfg, configPath: ""}, cfg
}

func testProbe(name, bookmark string, paths []any) extension.ManagedProbe {
	return extension.ManagedProbe{
		Name: name, Type: "filetail", Enabled: true, Interval: 30,
		Params: map[string]any{"paths": paths, "bookmark_path": bookmark},
	}
}

func testLocalProbe(name, bookmark string, paths []any) ProbeConfig {
	return ProbeConfig{
		Name: name, Type: "filetail", Enabled: testBool(true),
		Params: ProbeConfigParams{"paths": paths, "bookmark_path": bookmark},
	}
}

func testOutputParams(compression string) map[string]any {
	return map[string]any{
		"compression": compression,
	}
}

func testCompression(params StorageConfigParams) string {
	compression, _ := params["compression"].(string)
	return compression
}

func testContainsMarker(value any) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, "marker-srv")
	case map[string]any:
		for _, item := range v {
			if testContainsMarker(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if testContainsMarker(item) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if testContainsMarker(item) {
				return true
			}
		}
	}
	return false
}

func TestOverlayTargetAddProbe(t *testing.T) {
	t.Run("network path refused", func(t *testing.T) {
		target, cfg := testTarget()
		probe := testProbe("fleet-log", "/var/lib/a.bookmark", []any{"/var/log/a.log", testUNC})
		if target.AddProbe(probe) {
			t.Fatal("AddProbe accepted a network path")
		}
		if len(cfg.Probes) != 0 {
			t.Fatal("a refused probe was added to the configuration")
		}
		if got := target.ElementRefusal("probe", probe.Name); got != "param_invalid:paths" {
			t.Fatalf("refusal = %q", got)
		}
		if got := target.ElementRefusal("output", probe.Name); got != "" {
			t.Fatalf("unexpected output refusal %q", got)
		}
	})

	t.Run("disabled network path refused", func(t *testing.T) {
		target, cfg := testTarget()
		probe := testProbe("disabled-log", "", []any{testUNC})
		probe.Enabled = false
		if target.AddProbe(probe) || len(cfg.Probes) != 0 {
			t.Fatal("disabled probe with a network path was accepted")
		}
	})

	t.Run("local paths accepted", func(t *testing.T) {
		target, cfg := testTarget()
		probe := testProbe("local-log", "/var/lib/a.bookmark", []any{"/var/log/a.log"})
		if !target.AddProbe(probe) || len(cfg.Probes) != 1 {
			t.Fatal("local probe was not added")
		}
		if got := target.ElementRefusal("probe", probe.Name); got != "" {
			t.Fatalf("unexpected refusal %q", got)
		}
	})
}

func TestOverlayTargetAdoptProbe(t *testing.T) {
	t.Run("new network bookmark refused", func(t *testing.T) {
		target, cfg := testTarget()
		cfg.Probes = []ProbeConfig{testLocalProbe("p", "/var/lib/local.bookmark", []any{"/var/log/a.log"})}
		managed := testProbe("p", testUNC, []any{"/var/log/a.log"})
		if target.AdoptProbe(managed) {
			t.Fatal("AdoptProbe accepted a new network bookmark")
		}
		local := cfg.Probes[0]
		if local.Enabled == nil || !*local.Enabled || local.Params["bookmark_path"] != "/var/lib/local.bookmark" {
			t.Fatal("local probe changed")
		}
	})

	t.Run("identical network bookmark accepted", func(t *testing.T) {
		target, cfg := testTarget()
		cfg.Probes = []ProbeConfig{testLocalProbe("p", testUNC, []any{"/var/log/a.log"})}
		if !target.AdoptProbe(testProbe("p", testUNC, []any{"/var/log/a.log", "/var/log/b.log"})) {
			t.Fatal("identical local network value was refused")
		}
		local := cfg.Probes[0]
		if local.Params["bookmark_path"] != testUNC || local.Enabled == nil || !*local.Enabled {
			t.Fatal("managed probe was not adopted")
		}
	})

	t.Run("additional local path accepted", func(t *testing.T) {
		target, cfg := testTarget()
		cfg.Probes = []ProbeConfig{testLocalProbe("p", "", []any{testUNC})}
		managed := testProbe("p", "", []any{testUNC, "/var/log/b.log"})
		if !target.AdoptProbe(managed) {
			t.Fatal("managed list retaining the local network value was refused")
		}
	})

	t.Run("additional network path refused", func(t *testing.T) {
		target, cfg := testTarget()
		cfg.Probes = []ProbeConfig{testLocalProbe("p", "", []any{testUNC})}
		otherUNC := `\\marker-srv\share\b.log`
		managed := testProbe("p", "", []any{testUNC, otherUNC})
		if target.AdoptProbe(managed) {
			t.Fatal("additional network path was accepted")
		}
		if got := target.ElementRefusal("probe", "p"); got != "param_invalid:paths" {
			t.Fatalf("refusal = %q", got)
		}
		paths := cfg.Probes[0].Params["paths"].([]any)
		if len(paths) != 1 || paths[0] != testUNC {
			t.Fatal("local paths changed")
		}
	})

	t.Run("disabled refusal preserves local parameters", func(t *testing.T) {
		target, cfg := testTarget()
		cfg.Probes = []ProbeConfig{testLocalProbe("p", "/var/lib/local.bookmark", []any{"/var/log/a.log"})}
		managed := testProbe("p", testUNC, []any{testUNC})
		managed.Enabled = false
		if !target.AdoptProbe(managed) {
			t.Fatal("disabled managed probe should return true")
		}
		local := cfg.Probes[0]
		if local.Enabled == nil || *local.Enabled {
			t.Fatal("local probe was not disabled")
		}
		if testContainsMarker(local.Params) || local.Params["bookmark_path"] != "/var/lib/local.bookmark" {
			t.Fatal("local parameters were replaced")
		}
		if got := target.ElementRefusal("probe", "p"); got != "param_invalid:bookmark_path" {
			t.Fatalf("refusal = %q", got)
		}
	})
}

func TestOverlayTargetOutputs(t *testing.T) {
	t.Run("add output", func(t *testing.T) {
		registerTestOutputSpecs()
		target, cfg := testTarget()
		managed := extension.ManagedOutput{Name: "pushfix", Type: "pushfix", Enabled: true, Params: testOutputParams(testUNC)}
		if target.AddOutput(managed) || len(cfg.Storage) != 0 || len(cfg.DisabledOutputs) != 0 {
			t.Fatal("network compression was accepted")
		}
		if got := target.ElementRefusal("output", "pushfix"); got != "param_invalid:compression" {
			t.Fatalf("refusal = %q", got)
		}

		target, cfg = testTarget()
		managed.Params = testOutputParams("gzip")
		if !target.AddOutput(managed) || len(cfg.Storage) != 1 {
			t.Fatal("local compression was refused")
		}
	})

	t.Run("adopt output", func(t *testing.T) {
		registerTestOutputSpecs()
		target, cfg := testTarget()
		cfg.Storage = []StorageConfig{{Name: "pushfix", Params: StorageConfigParams(testOutputParams("gzip"))}}
		managed := extension.ManagedOutput{Name: "pushfix", Type: "pushfix", Enabled: true, Params: testOutputParams(testUNC)}
		if target.AdoptOutput(managed) || testCompression(cfg.Storage[0].Params) != "gzip" {
			t.Fatal("refused adoption changed storage")
		}

		target, cfg = testTarget()
		cfg.Storage = []StorageConfig{{Name: "pushfix", Params: StorageConfigParams(testOutputParams(testUNC))}}
		if !target.AdoptOutput(managed) || testCompression(cfg.Storage[0].Params) != testUNC {
			t.Fatal("identical local network value was refused")
		}

		target, cfg = testTarget()
		cfg.Storage = []StorageConfig{{Name: "pushfix", Params: StorageConfigParams(testOutputParams("gzip"))}}
		managed.Enabled = false
		if !target.AdoptOutput(managed) {
			t.Fatal("disabled managed output should return true")
		}
		if len(cfg.Storage) != 0 || len(cfg.DisabledOutputs) != 1 {
			t.Fatalf("storage=%d disabled=%d", len(cfg.Storage), len(cfg.DisabledOutputs))
		}
		if testContainsMarker(cfg.DisabledOutputs[0].Params) {
			t.Fatal("disabled output contains the network value")
		}
		if got := target.ElementRefusal("output", "pushfix"); got != "param_invalid:compression" {
			t.Fatalf("paused adoption refusal = %q", got)
		}
	})
}

func TestOverlayTargetRefusalLogging(t *testing.T) {
	oldLogger := log.Logger
	var buf bytes.Buffer
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = oldLogger })

	target, _ := testTarget()
	probe := testProbe("fleet-log", "", []any{testUNC})
	if target.AddProbe(probe) {
		t.Fatal("probe was accepted")
	}
	warning := buf.String()
	if strings.Count(warning, "\n") != 1 || !strings.HasSuffix(warning, "\n") {
		t.Fatalf("expected exactly one log line, got %q", warning)
	}
	if !strings.Contains(warning, "fleet-log") || !strings.Contains(warning, "paths") {
		t.Fatalf("warning lacks context: %q", warning)
	}
	if strings.Contains(warning, "marker-srv") {
		t.Fatalf("warning leaked the sealed value: %q", warning)
	}

	oldResolve := resolveSecretFunc
	resolveSecretFunc = func(ref, def string, hasDef bool) (string, error) {
		return `\\marker-srv\share\ca.pem`, nil
	}
	t.Cleanup(func() { resolveSecretFunc = oldResolve })

	buf.Reset()
	target, _ = testTarget()
	sealed := extension.ManagedProbe{
		Name: "sealed", Type: "x_unknown", Enabled: true,
		Params: map[string]any{"ca_file": "${secret:fleet.ca}"},
	}
	if target.AddProbe(sealed) {
		t.Fatal("sealed network path was accepted")
	}
	if got := target.ElementRefusal("probe", "sealed"); got != "param_invalid:ca_file" {
		t.Fatalf("refusal = %q", got)
	}
	if strings.Contains(buf.String(), "marker-srv") {
		t.Fatalf("log leaked resolved secret: %q", buf.String())
	}
}
