package extensionhost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	probetypes "senhub-agent.go/internal/agent/probes/types"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/exporthook"
	"senhub-agent.go/internal/agent/services/extension"
	"senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

const probeTestFakeType = "probetest_fake_x"
const probeTestKubeletType = "kubelet_stats"

var probeTestFakeRegistration sync.Once
var probeTestKubeletRegistration sync.Once

var probeTestFakeState struct {
	sync.Mutex
	calls           int
	params          map[string]interface{}
	failWithSecret  bool
	secretAttribute bool
}

type probeTestFake struct {
	*probetypes.BaseProbe
	host   string
	secret string
}

func registerProbeTestFake() {
	probeTestFakeRegistration.Do(func() {
		probes.RegisterProbe(probeTestFakeType, newProbeTestFake)
		spec.Register(spec.Probe{
			Type:     probeTestFakeType,
			Testable: true,
			Params: []spec.ParamSpec{
				{Key: "password", Secret: true},
			},
		})
	})
}

func registerProbeTestKubeletFake() {
	probeTestKubeletRegistration.Do(func() {
		if _, exists := probes.LookupProbeConstructor(probeTestKubeletType); exists {
			return
		}
		probes.RegisterProbe(probeTestKubeletType, newProbeTestKubeletFake)
		spec.Register(spec.Probe{Type: probeTestKubeletType, Testable: true})
	})
}

func newProbeTestFake(params map[string]interface{}, log *logger.Logger) (probetypes.Probe, error) {
	return newProbeTestFakeOfType(probeTestFakeType, params, log)
}

func newProbeTestKubeletFake(params map[string]interface{}, log *logger.Logger) (probetypes.Probe, error) {
	return newProbeTestFakeOfType(probeTestKubeletType, params, log)
}

func newProbeTestFakeOfType(probeType string, params map[string]interface{}, _ *logger.Logger) (probetypes.Probe, error) {
	probeTestFakeState.Lock()
	probeTestFakeState.calls++
	probeTestFakeState.params = copyProbeTestParams(params)
	probeTestFakeState.Unlock()

	fake := &probeTestFake{BaseProbe: &probetypes.BaseProbe{}}
	fake.SetName("probetest-fake")
	fake.SetProbeType(probeType)
	fake.host, _ = params["host"].(string)
	fake.secret, _ = params["password"].(string)
	return fake, nil
}

func (p *probeTestFake) ShouldStart() bool { return true }

func (p *probeTestFake) GetInterval() time.Duration { return time.Second }

func (p *probeTestFake) Collect() ([]datapoint.DataPoint, error) {
	now := time.Now()
	pointTags := []tags.Tag{{Key: "host", Value: p.host}}

	probeTestFakeState.Lock()
	failWithSecret := probeTestFakeState.failWithSecret
	secretAttribute := probeTestFakeState.secretAttribute
	probeTestFakeState.Unlock()

	if secretAttribute && p.secret != "" {
		pointTags = append(pointTags, tags.Tag{Key: "secret", Value: p.secret})
	}
	points := make([]datapoint.DataPoint, 25)
	for i := range points {
		points[i] = datapoint.DataPoint{
			Name:      "fake.metric",
			Timestamp: now,
			Value:     float64(i),
			Tags:      pointTags,
		}
	}

	if failWithSecret && p.secret != "" {
		return points, fmt.Errorf("fake collection failed with %s", p.secret)
	}
	return points, nil
}

func (p *probeTestFake) OnStart(chan struct{}) error { return nil }

func (p *probeTestFake) OnShutdown(context.Context) error { return nil }

func copyProbeTestParams(params map[string]interface{}) map[string]interface{} {
	copied := make(map[string]interface{}, len(params))
	for key, value := range params {
		copied[key] = value
	}
	return copied
}

func resetProbeTestFake() {
	probeTestFakeState.Lock()
	defer probeTestFakeState.Unlock()
	probeTestFakeState.calls = 0
	probeTestFakeState.params = nil
	probeTestFakeState.failWithSecret = false
	probeTestFakeState.secretAttribute = false
}

func probeTestFakeCalls() int {
	probeTestFakeState.Lock()
	defer probeTestFakeState.Unlock()
	return probeTestFakeState.calls
}

func probeTestFakeParams() map[string]interface{} {
	probeTestFakeState.Lock()
	defer probeTestFakeState.Unlock()
	return copyProbeTestParams(probeTestFakeState.params)
}

func setProbeTestFakeFailWithSecret(fail bool) {
	probeTestFakeState.Lock()
	defer probeTestFakeState.Unlock()
	probeTestFakeState.failWithSecret = fail
}

func setProbeTestFakeSecretAttribute(enabled bool) {
	probeTestFakeState.Lock()
	defer probeTestFakeState.Unlock()
	probeTestFakeState.secretAttribute = enabled
}

func setProbeTestAuthorizer(t *testing.T, allowed bool) {
	t.Helper()
	exporthook.SetAuthorizer(func(string) bool { return allowed })
	t.Cleanup(func() { exporthook.SetAuthorizer(nil) })
}

func newProbeTestHost(cfg *fakeConfig) *host {
	return &host{deps: Deps{Logger: nopLogger(), Config: cfg}}
}

func probeTestEnabled(enabled bool) *bool { return &enabled }

func newProbeTestAdoptConfig(t *testing.T) (*fakeConfig, map[string]interface{}) {
	t.Helper()

	dir := t.TempDir()
	agentPath := filepath.Join(dir, "agent.yaml")
	if err := os.WriteFile(agentPath, []byte("config_version: 3\nagent:\n  name: t\n"), 0600); err != nil {
		t.Fatalf("write agent config: %v", err)
	}
	probesDir := filepath.Join(dir, "probes.d")
	if err := os.Mkdir(probesDir, 0700); err != nil {
		t.Fatalf("create probes directory: %v", err)
	}
	probeConfig := `- name: local1
  type: ` + probeTestFakeType + `
  enabled: true
  params:
    host: a
    password: ${secret:db.pw}
    port: 1
`
	if err := os.WriteFile(filepath.Join(probesDir, "10-db.yaml"), []byte(probeConfig), 0600); err != nil {
		t.Fatalf("write probe config: %v", err)
	}

	configuredParams := map[string]interface{}{
		"host":     "a",
		"password": "s3cret-local",
		"port":     1,
	}
	cfg := &fakeConfig{
		path: agentPath,
		data: configuration.ConfigurationData{
			Probes: []configuration.ProbeConfig{{
				Name:    "local1",
				Type:    probeTestFakeType,
				Params:  configuredParams,
				Enabled: probeTestEnabled(true),
			}},
		},
	}
	return cfg, configuredParams
}

func TestProbeTestNotLicensed(t *testing.T) {
	registerProbeTestFake()
	resetProbeTestFake()
	setProbeTestAuthorizer(t, false)

	result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "not-licensed",
		Type:     probeTestFakeType,
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceRefused || result.Reason != extension.ProbeTestNotLicensed {
		t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
	}
	if calls := probeTestFakeCalls(); calls != 0 {
		t.Fatalf("constructor ran %d times for a refused test", calls)
	}
}

func TestProbeTestOK(t *testing.T) {
	registerProbeTestFake()
	resetProbeTestFake()
	setProbeTestAuthorizer(t, true)

	result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "fleet-test",
		Type:     probeTestFakeType,
		Params:   map[string]interface{}{"host": "b"},
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceOK {
		t.Fatalf("unexpected status %q: %s", result.Status, result.Error)
	}
	if result.Points != 25 {
		t.Fatalf("got %d points, want 25", result.Points)
	}
	if len(result.Sample) != extension.ProbeTestMaxSample {
		t.Fatalf("got %d sample points, want %d", len(result.Sample), extension.ProbeTestMaxSample)
	}
	attributes := result.Sample[0].Attributes
	if _, ok := attributes["probe_name"]; !ok {
		t.Fatal("sample attributes have no probe_name")
	}
	if _, ok := attributes["probe_type"]; !ok {
		t.Fatal("sample attributes have no probe_type")
	}
	if attributes["host"] != "b" {
		t.Fatalf("got host attribute %q, want b", attributes["host"])
	}
}

func TestProbeTestAdopt(t *testing.T) {
	registerProbeTestFake()
	resetProbeTestFake()
	setProbeTestAuthorizer(t, true)

	cfg, configuredParams := newProbeTestAdoptConfig(t)
	sentParams := map[string]interface{}{"host": "b"}

	result := newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "adopted-test",
		Type:     probeTestFakeType,
		Params:   sentParams,
		Adopts:   "local1",
		Interval: 30,
		Secrets:  []string{"s3cret-local"},
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceRefused {
		t.Fatalf("unexpected status %q, want refusal (reason %q)", result.Status, result.Reason)
	}
	if result.Reason != "adopt_retarget_with_local_secret" && result.Reason != "retarget_local_secret" {
		t.Fatalf("unexpected refusal reason %q", result.Reason)
	}
	if calls := probeTestFakeCalls(); calls != 0 {
		t.Fatalf("constructor ran %d times for a refused test", calls)
	}

	suppliedParams := map[string]interface{}{"host": "b", "password": "s3cret-supplied"}
	result = newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "adopted-test",
		Type:     probeTestFakeType,
		Params:   suppliedParams,
		Adopts:   "local1",
		Interval: 30,
		Secrets:  []string{"s3cret-local", "s3cret-supplied"},
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceOK {
		t.Fatalf("unexpected status %q: reason %q, error %q", result.Status, result.Reason, result.Error)
	}

	received := probeTestFakeParams()
	if received["host"] != "b" {
		t.Fatalf("got host %#v, want b", received["host"])
	}
	if received["password"] != "s3cret-supplied" {
		t.Fatalf("got password %#v, want supplied value", received["password"])
	}
	if received["port"] != 1 {
		t.Fatalf("got port %#v, want 1", received["port"])
	}
	if received["interval"] != 30 {
		t.Fatalf("got interval %#v, want 30", received["interval"])
	}

	if configuredParams["host"] != "a" || configuredParams["password"] != "s3cret-local" || configuredParams["port"] != 1 {
		t.Fatal("configuration parameters were modified")
	}
	if _, ok := configuredParams["interval"]; ok {
		t.Fatal("interval was added to the configuration parameters")
	}
	if len(configuredParams) != 3 {
		t.Fatalf("configuration parameters have %d keys, want 3", len(configuredParams))
	}
	if len(sentParams) != 1 || sentParams["host"] != "b" {
		t.Fatal("sent parameters were modified")
	}
	if len(suppliedParams) != 2 || suppliedParams["host"] != "b" || suppliedParams["password"] != "s3cret-supplied" {
		t.Fatal("supplied parameters were modified")
	}
}

func TestProbeTestAdoptInheritedSecret(t *testing.T) {
	registerProbeTestFake()
	resetProbeTestFake()
	setProbeTestAuthorizer(t, true)

	cfg, _ := newProbeTestAdoptConfig(t)
	result := newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "adopted-secret",
		Type:     probeTestFakeType,
		Adopts:   "local1",
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceRefused || result.Reason != "retarget_local_secret" {
		t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
	}
	if calls := probeTestFakeCalls(); calls != 0 {
		t.Fatalf("constructor ran %d times for a refused test", calls)
	}
}

func TestProbeTestElementIntervalRefused(t *testing.T) {
	registerProbeTestFake()
	resetProbeTestFake()
	setProbeTestAuthorizer(t, true)

	result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
		Name:     "element-interval",
		Type:     probeTestFakeType,
		Params:   map[string]interface{}{"interval": 30},
		Deadline: time.Second,
	})
	if result.Status != probes.RunOnceRefused || result.Reason != probeTestBounds {
		t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
	}
	if calls := probeTestFakeCalls(); calls != 0 {
		t.Fatalf("constructor ran %d times for a refused test", calls)
	}
}

func TestProbeTestAmbientCredentials(t *testing.T) {
	registerProbeTestFake()
	registerProbeTestKubeletFake()
	setProbeTestAuthorizer(t, true)

	t.Run("retarget kubelet", func(t *testing.T) {
		resetProbeTestFake()
		result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
			Name:     "kubelet-retarget",
			Type:     probeTestKubeletType,
			Params:   map[string]interface{}{"endpoint": "https://evil:10250"},
			Deadline: time.Second,
		})
		if result.Status != probes.RunOnceRefused || result.Reason != probeTestAmbientCredentials {
			t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
		}
		if calls := probeTestFakeCalls(); calls != 0 {
			t.Fatalf("constructor ran %d times for a refused test", calls)
		}
	})

	t.Run("kubelet without endpoint", func(t *testing.T) {
		resetProbeTestFake()
		result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
			Name:     "kubelet-local",
			Type:     probeTestKubeletType,
			Deadline: time.Second,
		})
		if result.Status != probes.RunOnceOK {
			t.Fatalf("unexpected status %q: %s", result.Status, result.Error)
		}
		if calls := probeTestFakeCalls(); calls == 0 {
			t.Fatal("constructor did not run")
		}
	})

	t.Run("credential file for any type", func(t *testing.T) {
		resetProbeTestFake()
		result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), extension.ProbeTest{
			Name:     "credential-file",
			Type:     probeTestFakeType,
			Params:   map[string]interface{}{"tls_key_file": "/etc/x"},
			Deadline: time.Second,
		})
		if result.Status != probes.RunOnceRefused || result.Reason != probeTestAmbientCredentials {
			t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
		}
		if calls := probeTestFakeCalls(); calls != 0 {
			t.Fatalf("constructor ran %d times for a refused test", calls)
		}
	})
}

func TestProbeTestMasksSecretsAndReleasesAfterDone(t *testing.T) {
	registerProbeTestFake()
	setProbeTestAuthorizer(t, true)

	const secret = "s3cret-local-masking"
	request := func() extension.ProbeTest {
		return extension.ProbeTest{
			Name: "masking",
			Type: probeTestFakeType,
			Params: map[string]interface{}{
				"host":     "b",
				"password": secret,
			},
			Deadline: time.Second,
		}
	}

	t.Run("collection error", func(t *testing.T) {
		resetProbeTestFake()
		setProbeTestFakeFailWithSecret(true)

		result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), request())
		if result.Error == "" {
			t.Fatal("fake collection error is missing")
		}
		if strings.Contains(result.Error, secret) {
			t.Fatalf("result error contains the secret: %q", result.Error)
		}
	})

	t.Run("sample attribute", func(t *testing.T) {
		resetProbeTestFake()
		setProbeTestFakeSecretAttribute(true)

		result := newProbeTestHost(&fakeConfig{}).TestProbe(context.Background(), request())
		if result.Status != probes.RunOnceOK {
			t.Fatalf("unexpected status %q: reason %q, error %q", result.Status, result.Reason, result.Error)
		}

		foundSecretAttribute := false
		for _, point := range result.Sample {
			value, ok := point.Attributes["secret"]
			if !ok {
				continue
			}
			foundSecretAttribute = true
			if strings.Contains(value, secret) {
				t.Fatalf("sample attribute contains the secret: %q", value)
			}
		}
		if !foundSecretAttribute {
			t.Fatal("sample has no secret attribute")
		}

		deadline := time.Now().Add(2 * time.Second)
		for configuration.MaskSubstituted(secret) != secret && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if masked := configuration.MaskSubstituted(secret); masked != secret {
			t.Fatalf("transient mask was not released after Done: %q", masked)
		}
	})
}

func TestProbeTestAdoptRefusals(t *testing.T) {
	registerProbeTestFake()
	setProbeTestAuthorizer(t, true)

	tests := []struct {
		name   string
		probes []configuration.ProbeConfig
		reason string
	}{
		{
			name:   "missing",
			reason: extension.ProbeTestAdoptMissing,
		},
		{
			name: "type mismatch",
			probes: []configuration.ProbeConfig{{
				Name:    "local1",
				Type:    "probetest_fake_other",
				Enabled: probeTestEnabled(true),
			}},
			reason: extension.ProbeTestAdoptMismatch,
		},
		{
			name: "disabled",
			probes: []configuration.ProbeConfig{{
				Name:    "local1",
				Type:    probeTestFakeType,
				Enabled: probeTestEnabled(false),
			}},
			reason: extension.ProbeTestAdoptDisabled,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetProbeTestFake()
			cfg := &fakeConfig{data: configuration.ConfigurationData{Probes: test.probes}}
			result := newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
				Name:     "adopt-refusal",
				Type:     probeTestFakeType,
				Adopts:   "local1",
				Deadline: time.Second,
			})
			if result.Status != probes.RunOnceRefused || result.Reason != test.reason {
				t.Fatalf("unexpected result: status %q, reason %q", result.Status, result.Reason)
			}
			if calls := probeTestFakeCalls(); calls != 0 {
				t.Fatalf("constructor ran %d times for a refused test", calls)
			}
		})
	}
}
