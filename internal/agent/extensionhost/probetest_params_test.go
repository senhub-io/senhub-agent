package extensionhost

import (
	"context"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

var probeTestNestedFakeOnce sync.Once

func registerProbeTestNestedFake() {
	probeTestNestedFakeOnce.Do(func() {
		probes.RegisterProbe("probetest_nested_x", newProbeTestFake)
		spec.Register(spec.Probe{
			Type:               "probetest_nested_x",
			Testable:           true,
			AmbientCredentials: spec.Ambient(false),
			Params: []spec.ParamSpec{
				{Key: "host", Kind: spec.KindString, Destination: true},
				{Key: "password", Kind: spec.KindString, Secret: true},
				{Key: "tls", Kind: spec.KindBlock, Fields: []spec.ParamSpec{
					{Key: "enabled", Kind: spec.KindBool},
					{Key: "skip_verify", Kind: spec.KindBool},
					{Key: "ca_file", Kind: spec.KindString, AlsoAccepts: []string{"ca_cert"}},
				}},
				{Key: "targets", Kind: spec.KindBlockList, Fields: []spec.ParamSpec{
					{Key: "name", Kind: spec.KindString},
					{Key: "tls", Kind: spec.KindBlock, Fields: []spec.ParamSpec{
						{Key: "key_file", Kind: spec.KindString},
						{Key: "server_name", Kind: spec.KindString},
					}},
				}},
				{Key: "select", Kind: spec.KindBlock, TestOverridable: true, Fields: []spec.ParamSpec{
					{Key: "include", Kind: spec.KindStringList},
					{Key: "key_file", Kind: spec.KindString},
				}},
				{Key: "labels", Kind: spec.KindMap},
			},
		})
	})
}

func TestProbeTestElementNestedParams(t *testing.T) {
	registerProbeTestNestedFake()

	runCase := func(t *testing.T, params map[string]interface{}, accepted bool) {
		t.Helper()
		resetProbeTestFake()
		setProbeTestAuthorizer(t, true)
		cfg := &fakeConfig{}
		result := newProbeTestHost(cfg).TestProbe(context.Background(), extension.ProbeTest{
			Name:     "element",
			Type:     "probetest_nested_x",
			Params:   params,
			Deadline: time.Second,
		})
		if accepted {
			if result.Status != probes.RunOnceOK {
				t.Fatalf("TestProbe status = %v, want %v; result = %+v", result.Status, probes.RunOnceOK, result)
			}
			return
		}
		requireProbeTestRefusal(t, result, probeTestParamNotOverridable)
		requireProbeTestNotRun(t)
	}

	refused := []struct {
		name   string
		params map[string]interface{}
	}{
		{name: "file in block", params: map[string]interface{}{"tls": map[string]interface{}{"ca_file": "ca.pem"}}},
		{name: "file in block alternate spelling", params: map[string]interface{}{"tls": map[string]interface{}{"ca_cert": "ca.pem"}}},
		{name: "file in block inside list", params: map[string]interface{}{"targets": []interface{}{map[string]interface{}{"tls": map[string]interface{}{"key_file": "key.pem"}}}}},
		{name: "file in interface keyed block", params: map[string]interface{}{"tls": map[interface{}]interface{}{"ca_file": "ca.pem"}}},
		{name: "non-string block key", params: map[string]interface{}{"tls": map[interface{}]interface{}{1: true}}},
		{name: "undeclared block key", params: map[string]interface{}{"tls": map[string]interface{}{"unknown": true}}},
		{name: "undeclared top-level key", params: map[string]interface{}{"unknown": true}},
		{name: "undeclared key in block inside list", params: map[string]interface{}{"targets": []interface{}{map[string]interface{}{"unknown": true}}}},
	}
	for _, tc := range refused {
		t.Run("refused/"+tc.name, func(t *testing.T) {
			params := map[string]interface{}{"host": "192.0.2.1"}
			for key, value := range tc.params {
				params[key] = value
			}
			runCase(t, params, false)
		})
	}

	accepted := []struct {
		name   string
		params map[string]interface{}
	}{
		{name: "host only"},
		{name: "tls block", params: map[string]interface{}{"tls": map[string]interface{}{"enabled": true, "skip_verify": true}}},
		{name: "tls shorthand", params: map[string]interface{}{"tls": true}},
		{name: "targets", params: map[string]interface{}{"targets": []interface{}{map[string]interface{}{"name": "a", "tls": map[string]interface{}{"server_name": "b"}}}}},
		{name: "labels", params: map[string]interface{}{"labels": map[string]interface{}{"site": "a"}}},
	}
	for _, tc := range accepted {
		t.Run("accepted/"+tc.name, func(t *testing.T) {
			params := map[string]interface{}{"host": "192.0.2.1"}
			for key, value := range tc.params {
				params[key] = value
			}
			runCase(t, params, true)
		})
	}

	paths := []string{`\/server/share`, `/\server\share`, `\??\UNC\server\share`, `//server/share`}
	places := []struct {
		name string
		put  func(map[string]interface{}, string)
	}{
		{name: "targets", put: func(params map[string]interface{}, path string) {
			params["targets"] = []interface{}{map[string]interface{}{"name": path}}
		}},
		{name: "labels", put: func(params map[string]interface{}, path string) {
			params["labels"] = map[string]interface{}{"a": path}
		}},
		{name: "select", put: func(params map[string]interface{}, path string) {
			params["select"] = map[string]interface{}{"include": []interface{}{path}}
		}},
		{name: "host", put: func(params map[string]interface{}, path string) {
			params["host"] = path
		}},
	}
	for _, path := range paths {
		for _, place := range places {
			t.Run("network/"+place.name+"/"+path, func(t *testing.T) {
				params := map[string]interface{}{"host": "192.0.2.1"}
				place.put(params, path)
				runCase(t, params, false)
			})
		}
	}
}
