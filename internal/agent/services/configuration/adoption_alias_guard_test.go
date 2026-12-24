package configuration

import (
	"fmt"
	"reflect"
	"sync"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
	"senhub-agent.go/internal/agent/services/extension"
)

var aliasSpecOnce sync.Once

func registerAliasSpecs() {
	aliasSpecOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type: "aliasout", DisplayName: "Alias output", Mode: outputspec.ModePush,
			Params: []spec.ParamSpec{
				{Key: "endpoint", Kind: spec.KindString, Destination: true, AlsoAccepts: []string{"url"}},
				{Key: "token", Kind: spec.KindString, Secret: true},
				{Key: "batch", Kind: spec.KindInt, AdoptOverridable: true, AlsoAccepts: []string{"batch_size"}},
				{Key: "listen", Kind: spec.KindString, Inbound: true, AlsoAccepts: []string{"bind"}},
				{Key: "spool", Kind: spec.KindString, FileOnly: true, AlsoAccepts: []string{"queue"}},
				{Key: "signals", Kind: spec.KindBlock, AdoptOverridable: true, Fields: []spec.ParamSpec{
					{Key: "period", Kind: spec.KindString, AdoptOverridable: true, AlsoAccepts: []string{"every"}},
					{Key: "target", Kind: spec.KindString, Destination: true, AlsoAccepts: []string{"sink"}},
				}},
			},
		})
		spec.Register(spec.Probe{
			Type: "aliasprobe", DisplayName: "Alias probe",
			Params: []spec.ParamSpec{
				{Key: "server", Kind: spec.KindString, Destination: true, AlsoAccepts: []string{"station"}},
				{Key: "password", Kind: spec.KindString, Secret: true},
				{Key: "detail", Kind: spec.KindBool, AlsoAccepts: []string{"verbose"}},
			},
		})
	})
}

type aliasNames struct{ endpoint, batch, listen, spool, period, target, server, detail string }

var (
	aliasFirst      = aliasNames{"endpoint", "batch", "listen", "spool", "period", "target", "server", "detail"}
	aliasSecond     = aliasNames{"url", "batch_size", "bind", "queue", "every", "sink", "station", "verbose"}
	aliasDirections = []struct {
		name           string
		local, managed aliasNames
	}{
		{"local_first", aliasFirst, aliasSecond},
		{"local_second", aliasSecond, aliasFirst},
	}
)

func aliasOutputParams(n aliasNames) StorageConfigParams {
	return StorageConfigParams{
		n.endpoint: "https://local.example", "token": "kept", n.batch: 1,
		n.listen: "127.0.0.1:1", n.spool: "/tmp/local-spool",
		"signals": map[string]any{n.period: "1m", n.target: "https://signals.local"},
	}
}

func aliasOutputConfigPath(t *testing.T, n aliasNames) string {
	t.Helper()
	return writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-x.yaml": fmt.Sprintf(`aliasout:
  %s: https://local.example
  token: kept
  %s: 1
  %s: 127.0.0.1:1
  %s: /tmp/local-spool
  signals:
    %s: 1m
    %s: https://signals.local
`, n.endpoint, n.batch, n.listen, n.spool, n.period, n.target),
	})
}

func aliasProbeConfigPath(t *testing.T, n aliasNames) string {
	t.Helper()
	return writeOutputsTestConfig(t, map[string]string{
		"probes.d/10-x.yaml": fmt.Sprintf(`- name: p1
  type: aliasprobe
  enabled: true
  params:
    %s: probe.local
    password: secret
    %s: false
`, n.server, n.detail),
	})
}

func TestAdoptionRefusalUnderAnotherName(t *testing.T) {
	registerAliasSpecs()
	tests := []struct {
		name string
		set  func(map[string]any, aliasNames)
		want string
	}{
		{"endpoint_url", func(p map[string]any, n aliasNames) { p[n.endpoint] = "https://changed.example" }, "adopt_retarget_with_local_secret:token"},
		{"signals_target_sink", func(p map[string]any, n aliasNames) {
			p["signals"] = map[string]any{n.target: "https://changed.example"}
		}, "adopt_retarget_with_local_secret:token"},
		{"listen_bind", func(p map[string]any, n aliasNames) { p[n.listen] = "127.0.0.1:2" }, "param_file_only"},
		{"spool_queue", func(p map[string]any, n aliasNames) { p[n.spool] = "/tmp/changed" }, "param_file_only"},
		{"batch_batch_size", func(p map[string]any, n aliasNames) { p[n.batch] = 2 }, ""},
		{"signals_period_every", func(p map[string]any, n aliasNames) { p["signals"] = map[string]any{n.period: "2m"} }, ""},
	}
	for _, direction := range aliasDirections {
		for _, test := range tests {
			t.Run(direction.name+"/"+test.name, func(t *testing.T) {
				path := aliasOutputConfigPath(t, direction.local)
				local := StorageConfig{Name: "aliasout", Params: aliasOutputParams(direction.local)}
				managed := extension.ManagedOutput{Name: "aliasout", Type: "aliasout", Enabled: true, Params: map[string]any{}}
				test.set(managed.Params, direction.managed)
				if got := OutputAdoptionRefusal(&local, managed, path); got != test.want {
					t.Fatalf("refusal = %q, want %q", got, test.want)
				}
			})
		}
	}
}

func TestProbeAdoptionRefusalUnderAnotherName(t *testing.T) {
	registerAliasSpecs()
	tests := []struct {
		name, want string
		key        func(aliasNames) string
		value      any
	}{
		{name: "server_changed", key: func(n aliasNames) string { return n.server }, value: "changed.example", want: "adopt_retarget_with_local_secret"},
		{name: "server_same", key: func(n aliasNames) string { return n.server }, value: "probe.local", want: "adopt_retarget_with_local_secret"},
		{name: "detail_verbose", key: func(n aliasNames) string { return n.detail }, value: true, want: ""},
	}
	for _, direction := range aliasDirections {
		for _, test := range tests {
			t.Run(direction.name+"/"+test.name, func(t *testing.T) {
				path := aliasProbeConfigPath(t, direction.local)
				enabled := true
				local := ProbeConfig{Name: "p1", Type: "aliasprobe", Enabled: &enabled, Params: ProbeConfigParams{
					direction.local.server: "probe.local", "password": "secret", direction.local.detail: false,
				}}
				managed := extension.ManagedProbe{Name: "p1", Type: "aliasprobe", Enabled: true, Params: map[string]any{
					test.key(direction.managed): test.value,
				}}
				if got := AdoptionRefusal(local, managed, path); got != test.want {
					t.Fatalf("refusal = %q, want %q", got, test.want)
				}
			})
		}
	}
}

func TestAdoptedOutputReplacesNestedNames(t *testing.T) {
	registerAliasSpecs()
	for _, direction := range aliasDirections {
		t.Run(direction.name, func(t *testing.T) {
			path := aliasOutputConfigPath(t, direction.local)
			cfg := LocalConfigurationData{Storage: []StorageConfig{{Name: "aliasout", Params: aliasOutputParams(direction.local)}}}
			target := overlayTarget{cfg: &cfg, configPath: path}
			managed := extension.ManagedOutput{Name: "aliasout", Type: "aliasout", Enabled: true, Params: map[string]any{
				direction.managed.batch: 9, "signals": map[string]any{direction.managed.period: "5m"},
			}}
			if !target.AdoptOutput(managed) {
				t.Fatal("AdoptOutput failed")
			}
			want := aliasOutputParams(direction.local)
			delete(want, direction.local.batch)
			want[direction.managed.batch] = 9
			want["signals"] = map[string]any{
				direction.managed.period: "5m", direction.local.target: "https://signals.local",
			}
			if !reflect.DeepEqual(cfg.Storage[0].Params, want) {
				t.Fatalf("merged params = %#v, want %#v", cfg.Storage[0].Params, want)
			}
			target.rollback()
			if original := aliasOutputParams(direction.local); !reflect.DeepEqual(cfg.Storage[0].Params, original) {
				t.Fatalf("rolled back params = %#v, want %#v", cfg.Storage[0].Params, original)
			}
		})
	}
}

func TestDisabledOutputKeepsProtectedNames(t *testing.T) {
	registerAliasSpecs()
	for _, direction := range aliasDirections {
		t.Run(direction.name, func(t *testing.T) {
			path := aliasOutputConfigPath(t, direction.local)
			cfg := LocalConfigurationData{Storage: []StorageConfig{{Name: "aliasout", Params: aliasOutputParams(direction.local)}}}
			target := overlayTarget{cfg: &cfg, configPath: path}
			managed := extension.ManagedOutput{Name: "aliasout", Type: "aliasout", Enabled: false, Params: map[string]any{
				direction.managed.listen: "127.0.0.1:2",
			}}
			if !target.AdoptOutput(managed) {
				t.Fatal("AdoptOutput failed")
			}
			if len(cfg.DisabledOutputs) != 1 {
				t.Fatalf("disabled outputs = %d, want 1", len(cfg.DisabledOutputs))
			}
			params := cfg.DisabledOutputs[0].Params
			if params[direction.local.listen] != "127.0.0.1:1" {
				t.Fatalf("listen = %#v", params[direction.local.listen])
			}
			if _, ok := params[direction.managed.listen]; ok {
				t.Fatal("managed listen name was retained")
			}
		})
	}
}

func TestOutputTargetsUnderAnotherName(t *testing.T) {
	registerAliasSpecs()
	path := writeOutputsTestConfig(t, map[string]string{
		"strategies.d/20-x.yaml": `aliasout:
  url: https://local.example
  bind: 127.0.0.1:1
`,
	})
	cfg := LocalConfigurationData{Storage: []StorageConfig{{Name: "aliasout", Params: StorageConfigParams{
		"url": "https://local.example", "bind": "127.0.0.1:1",
	}}}}
	target := overlayTarget{cfg: &cfg, configPath: path}
	outputs := target.Outputs()
	if len(outputs) != 1 {
		t.Fatalf("outputs = %d, want 1", len(outputs))
	}
	if want := []string{"bind", "url"}; !reflect.DeepEqual(outputs[0].TargetParams, want) {
		t.Fatalf("target params = %v, want %v", outputs[0].TargetParams, want)
	}
}
