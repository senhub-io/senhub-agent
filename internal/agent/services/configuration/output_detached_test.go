package configuration

import (
	"reflect"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/extension"
)

func useDetachedOutputTestSecretResolver(t *testing.T) {
	t.Helper()
	previous := resolveSecretFunc
	resolveSecretFunc = func(name, _ string, _ bool) (string, error) {
		return "resolved-" + name, nil
	}
	t.Cleanup(func() {
		resolveSecretFunc = previous
	})
}

func detachedOutputTestParams() map[string]any {
	return map[string]any{
		"port":           8080,
		"bind_address":   "127.0.0.1",
		"max_cache_size": 10,
	}
}

func detachedOutputTestPullfix() extension.ManagedOutput {
	return extension.ManagedOutput{
		Name:     "pullfix",
		Type:     "pullfix",
		Enabled:  true,
		Detached: true,
		Params:   detachedOutputTestParams(),
	}
}

func findDetachedOutputTestStorage(entries []StorageConfig, name string) (StorageConfigParams, bool) {
	for _, entry := range entries {
		if entry.Name == name {
			return entry.Params, true
		}
	}
	return nil, false
}

func TestDetachedOutputRefusal(t *testing.T) {
	registerTestOutputSpecs()
	useDetachedOutputTestSecretResolver(t)

	const (
		detachedFile    = "strategies.d/00-pullfix.yaml.detached"
		baseContents    = "pullfix:\n  port: 8080\n  bind_address: 127.0.0.1\n  max_cache_size: 10\n"
		adminContents   = "pullfix:\n  port: 8080\n  bind_address: 127.0.0.1\n  admin_key: local-key\n  max_cache_size: 10\n"
		consoleContents = "pullfix:\n  port: 8080\n  bind_address: 127.0.0.1\n  console:\n    read_only: true\n  max_cache_size: 10\n"
		editedContents  = "pullfix:\n  port: 9999\n  bind_address: 127.0.0.1\n  max_cache_size: 10\n"
		missingFile     = "strategies.d/90-missing.yaml.detached"
	)

	previousSame := detachedOutputTestPullfix()
	previousSame.Enabled = false
	previousOtherPort := detachedOutputTestPullfix()
	previousOtherPort.Enabled = false
	previousOtherPort.Params["port"] = 9090
	previousDisabled := detachedOutputTestPullfix()
	previousDisabled.Enabled = false
	previousActive := detachedOutputTestPullfix()
	previousOtherType := extension.ManagedOutput{
		Name:     "pushfix",
		Type:     "pushfix",
		Enabled:  true,
		Detached: true,
		Params:   map[string]any{"endpoint": "https://a.example"},
	}

	onlyMaxCache := func(o *extension.ManagedOutput) {
		o.Params = map[string]any{"max_cache_size": 5}
	}

	tests := []struct {
		name     string
		files    map[string]string
		file     string
		noFile   bool
		mutate   func(*extension.ManagedOutput)
		previous *extension.ManagedOutput
		want     string
	}{
		{
			name: "new enabled identical params",
			want: "",
		},
		{
			name: "new enabled port changed",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["port"] = 9090
			},
			want: "port",
		},
		{
			name: "new enabled bind address omitted",
			mutate: func(o *extension.ManagedOutput) {
				delete(o.Params, "bind_address")
			},
			want: "bind_address",
		},
		{
			name: "new enabled overridable changed",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["max_cache_size"] = 11
			},
			want: "",
		},
		{
			name: "new enabled inbound console added",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["console"] = map[string]any{"read_only": true}
			},
			want: "console.read_only",
		},
		{
			name: "new enabled sealed admin key",
			files: map[string]string{
				detachedFile: adminContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Params["admin_key"] = "${secret:fleet.key}"
			},
			want: "admin_key",
		},
		{
			name: "new enabled local admin key omitted",
			files: map[string]string{
				detachedFile: adminContents,
			},
			want: "admin_key",
		},
		{
			name: "new enabled local console omitted",
			files: map[string]string{
				detachedFile: consoleContents,
			},
			want: "console.read_only",
		},
		{
			name: "new enabled sealed admin key equal to the file remains secret",
			files: map[string]string{
				detachedFile: "pullfix:\n  port: 8080\n  bind_address: 127.0.0.1\n  admin_key: ${secret:fleet.key}\n  max_cache_size: 10\n",
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Params["admin_key"] = "${secret:fleet.key}"
			},
			want: "admin_key",
		},
		{
			name: "new enabled matching console remains file only",
			files: map[string]string{
				detachedFile: consoleContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Params["console"] = map[string]any{"read_only": true}
			},
			want: "console.read_only",
		},
		{
			name: "new enabled live file name",
			files: map[string]string{
				"strategies.d/00-pullfix.yaml": baseContents,
			},
			file: "strategies.d/00-pullfix.yaml",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["port"] = 9090
			},
			want: "port",
		},
		{
			name: "new enabled environment expression compared as written",
			files: map[string]string{
				detachedFile: "pullfix:\n  port: ${env:PULLFIX_PORT:-8080}\n  bind_address: 127.0.0.1\n  max_cache_size: 10\n",
			},
			want: "port",
		},
		{
			name: "new enabled attached output with protected params",
			mutate: func(o *extension.ManagedOutput) {
				o.Detached = false
			},
			want: "bind_address",
		},
		{
			name: "new enabled attached output with only overridable param",
			files: map[string]string{
				detachedFile: "pullfix:\n  max_cache_size: 10\n",
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Detached = false
				onlyMaxCache(o)
			},
			want: "",
		},
		{
			name:   "new enabled unreadable contents",
			mutate: onlyMaxCache,
			files: map[string]string{
				detachedFile: "::: not yaml [",
			},
			want: "file",
		},
		{
			name:   "new enabled two outputs in file",
			mutate: onlyMaxCache,
			files: map[string]string{
				detachedFile: baseContents + "pushfix:\n  endpoint: https://a.example\n",
			},
			want: "file",
		},
		{
			name:   "new enabled another output in file",
			mutate: onlyMaxCache,
			files: map[string]string{
				detachedFile: "pushfix:\n  endpoint: https://a.example\n",
			},
			want: "file",
		},
		{
			name:   "new enabled path traversal rejected",
			file:   "strategies.d/../agent.yaml",
			mutate: onlyMaxCache,
			want:   "file",
		},
		{
			name:   "new enabled wrong directory rejected",
			mutate: onlyMaxCache,
			files: map[string]string{
				"probes.d/x.yaml.detached": baseContents,
			},
			file: "probes.d/x.yaml.detached",
			want: "file",
		},
		{
			name:   "new enabled empty file argument",
			noFile: true,
			mutate: onlyMaxCache,
			want:   "file",
		},
		{
			name: "new disabled identical params",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
			},
			want: "",
		},
		{
			name: "new disabled port changed",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["port"] = 9090
			},
			want: "port",
		},
		{
			name: "new disabled bind address omitted",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				delete(o.Params, "bind_address")
			},
			want: "",
		},
		{
			name: "new disabled sealed admin key allowed",
			files: map[string]string{
				detachedFile: adminContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["admin_key"] = "${secret:fleet.key}"
			},
			want: "",
		},
		{
			name: "new disabled matching console allowed",
			files: map[string]string{
				detachedFile: consoleContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["console"] = map[string]any{"read_only": true}
			},
			want: "",
		},
		{
			name: "new disabled attached output port changed",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Detached = false
				o.Params["port"] = 9090
			},
			want: "port",
		},
		{
			name:  "new disabled missing file with base params",
			files: map[string]string{},
			file:  missingFile,
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
			},
			want: "bind_address",
		},
		{
			name:  "new disabled missing file with only overridable param",
			files: map[string]string{},
			file:  missingFile,
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				onlyMaxCache(o)
			},
			want: "",
		},
		{
			name:  "new disabled missing file with sealed admin key",
			files: map[string]string{},
			file:  missingFile,
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params = map[string]any{"admin_key": "${secret:fleet.key}"}
			},
			want: "admin_key",
		},
		{
			name:     "previous disabled identical output enabled with equal file",
			previous: &previousSame,
			want:     "",
		},
		{
			name:     "previous disabled identical output enabled with missing file",
			files:    map[string]string{},
			file:     missingFile,
			previous: &previousSame,
			want:     "file",
		},
		{
			name: "previous disabled port matches output but not file",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["port"] = 9090
			},
			previous: &previousOtherPort,
			want:     "port",
		},
		{
			name: "previous base output disabled port changed",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["port"] = 9090
			},
			previous: &previousDisabled,
			want:     "port",
		},
		{
			name: "previous base output disabled bind address removed",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				delete(o.Params, "bind_address")
			},
			previous: &previousDisabled,
			want:     "bind_address",
		},
		{
			name: "previous base output disabled admin key added",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["admin_key"] = "${secret:fleet.key}"
			},
			previous: &previousDisabled,
			want:     "admin_key",
		},
		{
			name: "previous active only overridable changed with equal file",
			mutate: func(o *extension.ManagedOutput) {
				o.Params["max_cache_size"] = 11
			},
			previous: &previousActive,
			want:     "",
		},
		{
			name:  "previous active only overridable changed with missing file",
			files: map[string]string{},
			file:  missingFile,
			mutate: func(o *extension.ManagedOutput) {
				o.Params["max_cache_size"] = 11
			},
			previous: &previousActive,
			want:     "file",
		},
		{
			name: "previous active only overridable changed with edited file",
			files: map[string]string{
				detachedFile: editedContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Params["max_cache_size"] = 11
			},
			previous: &previousActive,
			want:     "port",
		},
		{
			name: "previous disabled output disabled overridable changed ignores edited file",
			files: map[string]string{
				detachedFile: editedContents,
			},
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["max_cache_size"] = 11
			},
			previous: &previousDisabled,
			want:     "",
		},
		{
			name: "previous output of another type treated as new",
			mutate: func(o *extension.ManagedOutput) {
				o.Enabled = false
				o.Params["port"] = 9090
			},
			previous: &previousOtherType,
			want:     "port",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			if files == nil {
				files = map[string]string{detachedFile: baseContents}
			}
			configPath := writeOutputsTestConfig(t, files)
			file := tc.file
			if file == "" && !tc.noFile {
				file = detachedFile
			}
			o := detachedOutputTestPullfix()
			if tc.mutate != nil {
				tc.mutate(&o)
			}

			got := DetachedOutputRefusal(configPath, file, o, tc.previous)
			if got != tc.want {
				t.Fatalf("DetachedOutputRefusal() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAddOutputKeepsAnAcceptedDetachedOutput(t *testing.T) {
	registerTestOutputSpecs()

	tests := []struct {
		name     string
		detached bool
		want     bool
	}{
		{name: "detached accepted", detached: true, want: true},
		{name: "not detached rejected", detached: false, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			configPath := writeOutputsTestConfig(t, map[string]string{})
			cfg := &LocalConfigurationData{
				Storage: []StorageConfig{
					{Name: "existing", Params: StorageConfigParams{"keep": true}},
				},
			}
			before := append([]StorageConfig(nil), cfg.Storage...)
			target := &overlayTarget{cfg: cfg, configPath: configPath}
			o := detachedOutputTestPullfix()
			o.Detached = tc.detached
			o.Params = map[string]any{"port": 8080}

			if got := target.AddOutput(o); got != tc.want {
				t.Fatalf("AddOutput() = %v, want %v", got, tc.want)
			}
			if !tc.want {
				if !reflect.DeepEqual(cfg.Storage, before) {
					t.Fatalf("Storage changed: got %#v, want %#v", cfg.Storage, before)
				}
				return
			}
			if _, ok := findDetachedOutputTestStorage(cfg.Storage, "pullfix"); !ok {
				t.Fatalf("pullfix was not added to Storage: %#v", cfg.Storage)
			}
		})
	}
}

func TestDetachedOutputSecretMustStaySealed(t *testing.T) {
	registerTestOutputSpecs()
	useDetachedOutputTestSecretResolver(t)

	configPath := writeOutputsTestConfig(t, map[string]string{})
	cfg := &LocalConfigurationData{}
	target := &overlayTarget{cfg: cfg, configPath: configPath}
	o := detachedOutputTestPullfix()
	o.Params = map[string]any{
		"port":      8080,
		"admin_key": "plain",
	}

	if target.AddOutput(o) {
		t.Fatal("AddOutput() accepted a detached output with an unsealed secret")
	}
	if len(cfg.Storage) != 0 {
		t.Fatalf("Storage changed: %#v", cfg.Storage)
	}
}

func TestDisabledOutputIgnoresProtectedSettings(t *testing.T) {
	registerTestOutputSpecs()
	useDetachedOutputTestSecretResolver(t)

	adoptTests := []struct {
		name    string
		enabled bool
		want    bool
	}{
		{name: "disabled local output adopts local protected values", enabled: false, want: true},
		{name: "enabled local output keeps protected checks", enabled: true, want: false},
	}

	for _, tc := range adoptTests {
		t.Run(tc.name, func(t *testing.T) {
			configPath := writeOutputsTestConfig(t, map[string]string{
				"strategies.d/00-pullfix.yaml": "pullfix:\n  port: 8080\n  admin_key: local-key\n",
			})
			cfg := &LocalConfigurationData{
				Storage: []StorageConfig{
					{
						Name: "pullfix",
						Params: StorageConfigParams{
							"port":      8080,
							"admin_key": "local-key",
						},
					},
					{Name: "pushfix", Params: StorageConfigParams{"endpoint": "https://a.example"}},
				},
			}
			before := append([]StorageConfig(nil), cfg.Storage...)
			target := &overlayTarget{cfg: cfg, configPath: configPath}
			o := detachedOutputTestPullfix()
			o.Enabled = tc.enabled
			o.Detached = false
			o.Params = map[string]any{"port": 9090}

			if got := target.AdoptOutput(o); got != tc.want {
				t.Fatalf("AdoptOutput() = %v, want %v", got, tc.want)
			}
			if !tc.want {
				if !reflect.DeepEqual(cfg.Storage, before) {
					t.Fatalf("Storage changed: got %#v, want %#v", cfg.Storage, before)
				}
				return
			}

			disabled, ok := findDetachedOutputTestStorage(cfg.DisabledOutputs, "pullfix")
			if !ok {
				t.Fatalf("pullfix was not recorded in DisabledOutputs: %#v", cfg.DisabledOutputs)
			}
			if got := disabled["port"]; got != 8080 {
				t.Fatalf("disabled pullfix port = %#v, want 8080", got)
			}
			if _, ok := findDetachedOutputTestStorage(cfg.Storage, "pullfix"); ok {
				t.Fatalf("pullfix remains in Storage: %#v", cfg.Storage)
			}
			if _, ok := findDetachedOutputTestStorage(cfg.Storage, "pushfix"); !ok {
				t.Fatalf("unrelated pushfix output was removed: %#v", cfg.Storage)
			}
		})
	}

	addTests := []struct {
		name            string
		detached        bool
		files           map[string]string
		wantPersistence bool
		wantPath        string
	}{
		{
			name:     "managed persistence is omitted",
			files:    map[string]string{},
			wantPath: "",
		},
		{
			name:     "detached file persistence is retained",
			detached: true,
			files: map[string]string{
				"strategies.d/20-pushfix.yaml.detached": "pushfix:\n  persistence:\n    enabled: true\n    path: /srv/queue\n",
			},
			wantPersistence: true,
			wantPath:        "/srv/queue",
		},
	}

	for _, tc := range addTests {
		t.Run(tc.name, func(t *testing.T) {
			configPath := writeOutputsTestConfig(t, tc.files)
			cfg := &LocalConfigurationData{}
			target := &overlayTarget{cfg: cfg, configPath: configPath}
			o := extension.ManagedOutput{
				Name:     "pushfix",
				Type:     "pushfix",
				Enabled:  false,
				Detached: tc.detached,
				Params: map[string]any{
					"persistence": map[string]any{
						"enabled": true,
						"path":    "/srv/elsewhere",
					},
					"compression": "none",
				},
			}

			if !target.AddOutput(o) {
				t.Fatal("AddOutput() = false, want true")
			}
			disabled, ok := findDetachedOutputTestStorage(cfg.DisabledOutputs, "pushfix")
			if !ok {
				t.Fatalf("pushfix was not recorded in DisabledOutputs: %#v", cfg.DisabledOutputs)
			}
			if got := disabled["compression"]; got != "none" {
				t.Fatalf("compression = %#v, want none", got)
			}
			value, exists := disabled["persistence"]
			if !tc.wantPersistence {
				if exists {
					t.Fatalf("persistence was recorded: %#v", value)
				}
				return
			}
			if !exists {
				t.Fatal("persistence was not recorded")
			}
			persistence, ok := value.(map[string]interface{})
			if !ok {
				t.Fatalf("persistence has type %T, want map[string]interface{}", value)
			}
			if got := persistence["path"]; got != tc.wantPath {
				t.Fatalf("persistence path = %#v, want %q", got, tc.wantPath)
			}
			if got := persistence["enabled"]; got != true {
				t.Fatalf("persistence enabled = %#v, want true", got)
			}
		})
	}

	t.Run("disabled adopt still rejects other protected changes", func(t *testing.T) {
		configPath := writeOutputsTestConfig(t, map[string]string{
			"strategies.d/00-pushfix.yaml": "pushfix:\n  endpoint: https://a.example\n  token: local\n",
		})
		cfg := &LocalConfigurationData{
			Storage: []StorageConfig{
				{
					Name: "pushfix",
					Params: StorageConfigParams{
						"endpoint": "https://a.example",
						"token":    "local",
					},
				},
			},
		}
		before := append([]StorageConfig(nil), cfg.Storage...)
		target := &overlayTarget{cfg: cfg, configPath: configPath}
		o := extension.ManagedOutput{
			Name:    "pushfix",
			Type:    "pushfix",
			Enabled: false,
			Params:  map[string]any{"endpoint": "https://b.example"},
		}

		if target.AdoptOutput(o) {
			t.Fatal("AdoptOutput() = true, want false")
		}
		if !reflect.DeepEqual(cfg.Storage, before) {
			t.Fatalf("Storage changed: got %#v, want %#v", cfg.Storage, before)
		}
	})
}

func TestDetachedOutputSecretParams(t *testing.T) {
	const secret = "local-value-7431" // #nosec G101 - test value

	liveContents := "otlp:\n" +
		"  endpoint: http://127.0.0.1:4318\n" +
		"  headers: {Authorization: " + secret + "}\n"
	detachedContents := "otlp:\n" +
		"  admin_key: " + secret + "\n" +
		"  compression: none\n" +
		"  endpoint: \"${env:OTLP_ENDPOINT}\"\n"

	tests := []struct {
		name      string
		writePath string
		contents  string
		file      string
		want      []string
		wantErr   bool
	}{
		{
			name:      "live file with secret in headers block",
			writePath: "strategies.d/20-otlp.yaml",
			contents:  liveContents,
			file:      "strategies.d/20-otlp.yaml",
			want:      []string{"headers"},
		},
		{
			name:      "detached file with secret in headers block",
			writePath: "strategies.d/20-otlp.yaml.detached",
			contents:  liveContents,
			file:      "strategies.d/20-otlp.yaml.detached",
			want:      []string{"headers"},
		},
		{
			name:      "secret-like key and reference value",
			writePath: "strategies.d/20-otlp.yaml.detached",
			contents:  detachedContents,
			file:      "strategies.d/20-otlp.yaml.detached",
			want:      []string{"admin_key", "endpoint"},
		},
		{
			name:      "no secret parameters",
			writePath: "strategies.d/20-otlp.yaml",
			contents:  "otlp:\n  endpoint: http://127.0.0.1:4318\n",
			file:      "strategies.d/20-otlp.yaml",
			want:      []string{},
		},
		{
			name:    "missing file",
			file:    "strategies.d/missing.yaml",
			wantErr: true,
		},
		{
			name:      "unparsable YAML",
			writePath: "strategies.d/20-otlp.yaml.detached",
			contents:  "otlp: [" + secret + "\n",
			file:      "strategies.d/20-otlp.yaml.detached",
			wantErr:   true,
		},
		{
			name:      "value where a block is expected",
			writePath: "strategies.d/20-otlp.yaml.detached",
			contents:  "otlp: " + secret + "\n",
			file:      "strategies.d/20-otlp.yaml.detached",
			wantErr:   true,
		},
		{
			name:      "file holds another output type",
			writePath: "strategies.d/20-http.yaml",
			contents:  "http:\n  admin_key: " + secret + "\n",
			file:      "strategies.d/20-http.yaml",
			wantErr:   true,
		},
		{
			name:      "file outside strategies.d",
			writePath: "probes.d/20-otlp.yaml",
			contents:  liveContents,
			file:      "probes.d/20-otlp.yaml",
			wantErr:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var files map[string]string
			if tc.writePath != "" {
				files = map[string]string{tc.writePath: tc.contents}
			}
			configPath := writeOutputsTestConfig(t, files)

			got, err := DetachedOutputSecretParams(configPath, tc.file, "otlp")

			for _, name := range got {
				if strings.Contains(name, secret) {
					t.Fatal("returned parameter name disclosed the secret value")
				}
			}
			if err != nil && strings.Contains(err.Error(), secret[:7]) {
				t.Fatal("returned error disclosed the secret value")
			}
			if err != nil && got != nil {
				t.Fatal("returned non-nil names together with an error")
			}

			if tc.wantErr {
				if err == nil {
					t.Fatal("returned nil error, want an error")
				}
				return
			}
			if err != nil {
				t.Fatal("returned an unexpected error")
			}

			// Both nil and empty slices represent no names.
			if len(tc.want) == 0 && len(got) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DetachedOutputSecretParams() names = %v, want %v", got, tc.want)
			}
		})
	}
}
