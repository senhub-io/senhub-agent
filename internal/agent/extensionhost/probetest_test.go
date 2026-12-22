package extensionhost

import (
	"context"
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

var probeTestFakeRegistration sync.Once

var probeTestFakeState struct {
	sync.Mutex
	calls  int
	params map[string]interface{}
}

type probeTestFake struct {
	*probetypes.BaseProbe
	host string
}

func registerProbeTestFake() {
	probeTestFakeRegistration.Do(func() {
		probes.RegisterProbe(probeTestFakeType, newProbeTestFake)
		spec.Register(spec.Probe{Type: probeTestFakeType, Testable: true})
	})
}

func newProbeTestFake(params map[string]interface{}, _ *logger.Logger) (probetypes.Probe, error) {
	probeTestFakeState.Lock()
	probeTestFakeState.calls++
	probeTestFakeState.params = copyProbeTestParams(params)
	probeTestFakeState.Unlock()

	fake := &probeTestFake{BaseProbe: &probetypes.BaseProbe{}}
	fake.SetName("probetest-fake")
	fake.SetProbeType(probeTestFakeType)
	fake.host, _ = params["host"].(string)
	return fake, nil
}

func (p *probeTestFake) ShouldStart() bool { return true }

func (p *probeTestFake) GetInterval() time.Duration { return time.Second }

func (p *probeTestFake) Collect() ([]datapoint.DataPoint, error) {
	now := time.Now()
	points := make([]datapoint.DataPoint, 25)
	for i := range points {
		points[i] = datapoint.DataPoint{
			Name:      "fake.metric",
			Timestamp: now,
			Value:     float64(i),
			Tags:      []tags.Tag{{Key: "host", Value: p.host}},
		}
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

func setProbeTestAuthorizer(t *testing.T, allowed bool) {
	t.Helper()
	exporthook.SetAuthorizer(func(string) bool { return allowed })
	t.Cleanup(func() { exporthook.SetAuthorizer(nil) })
}

func newProbeTestHost(cfg *fakeConfig) *host {
	return &host{deps: Deps{Logger: nopLogger(), Config: cfg}}
}

func probeTestEnabled(enabled bool) *bool { return &enabled }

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

	configuredParams := map[string]interface{}{
		"host":     "a",
		"password": "s3cret-local",
		"port":     1,
	}
	cfg := &fakeConfig{data: configuration.ConfigurationData{
		Probes: []configuration.ProbeConfig{{
			Name:    "local1",
			Type:    probeTestFakeType,
			Params:  configuredParams,
			Enabled: probeTestEnabled(true),
		}},
	}}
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
	if result.Status != probes.RunOnceOK {
		t.Fatalf("unexpected status %q: %s", result.Status, result.Error)
	}

	received := probeTestFakeParams()
	if received["host"] != "b" {
		t.Fatalf("got host %#v, want b", received["host"])
	}
	if received["password"] != "s3cret-local" {
		t.Fatal("adopted password was not kept")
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
