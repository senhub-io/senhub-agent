package extensionhost

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

var probeTestAliasOnce sync.Once

func TestProbeTestAdoptedParameterAlias(t *testing.T) {
	const typ = "probetest_alias_x"
	probeTestAliasOnce.Do(func() {
		probes.RegisterProbe(typ, newProbeTestFake)
		spec.Register(spec.Probe{
			Type:               typ,
			Testable:           true,
			AmbientCredentials: spec.Ambient(false),
			Params: []spec.ParamSpec{
				{Key: "host", Kind: spec.KindString, Destination: true},
				{Key: "password", Kind: spec.KindString, Secret: true},
				{Key: "port", Kind: spec.KindInt},
				{
					Key:             "detail",
					Kind:            spec.KindBool,
					TestOverridable: true,
					AlsoAccepts:     []string{"verbose"},
				},
			},
		})
	})

	tests := []struct {
		name      string
		localName string
		testName  string
	}{
		{name: "local_detail_test_verbose", localName: "detail", testName: "verbose"},
		{name: "local_verbose_test_detail", localName: "verbose", testName: "detail"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetProbeTestFake()
			setProbeTestAuthorizer(t, true)
			cfg, params := newProbeTestAdoptConfig(t)
			cfg.data.Probes[0].Type = typ
			params[tt.localName] = false

			wantLocal := make(map[string]any, len(params))
			for k, v := range params {
				wantLocal[k] = v
			}

			res := newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
				Name:     "adopted-alias",
				Type:     typ,
				Params:   map[string]any{tt.testName: true, "password": "supplied-value"},
				Secrets:  []string{"supplied-value"},
				Adopts:   "local1",
				Deadline: time.Second,
			})
			if res.Status != probes.RunOnceOK {
				t.Fatalf("TestProbe() status = %v, reason = %v, error = %v; want %v",
					res.Status, res.Reason, res.Error, probes.RunOnceOK)
			}

			probeTestFakeState.Lock()
			gotTest := probeTestFakeState.params[tt.testName]
			_, gotLocal := probeTestFakeState.params[tt.localName]
			gotHost := probeTestFakeState.params["host"]
			probeTestFakeState.Unlock()

			if gotTest != true {
				t.Errorf("received params[%q] = %v; want true", tt.testName, gotTest)
			}
			if gotLocal {
				t.Errorf("received params unexpectedly contain local name %q", tt.localName)
			}
			if gotHost != "a" {
				t.Errorf("received params[host] = %v; want %q", gotHost, "a")
			}
			if !reflect.DeepEqual(params, wantLocal) {
				t.Errorf("local params changed: got %v; want %v", params, wantLocal)
			}
		})
	}
}
