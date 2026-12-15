package otlp

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"

	"senhub-agent.go/internal/agent/services/common"
)

func TestBuildResource_AllFields(t *testing.T) {
	cfg := ResourceConfig{
		ServiceName:     "agent-paris",
		ServiceInstance: "abc12345",
		Environment:     "prod",
		Extra: map[string]string{
			"k8s.cluster.name": "edge-01",
		},
	}
	res := buildResource(cfg, "1.2.3", nil, nil)
	got := map[string]string{}
	for _, kv := range res.Attributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}

	want := map[string]string{
		resourceKeyServiceName:     "agent-paris",
		resourceKeyServiceInstance: "abc12345",
		resourceKeyServiceVersion:  "1.2.3",
		resourceKeyEnvironment:     "prod",
		"k8s.cluster.name":         "edge-01",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("attr[%q]=%q, want %q", k, got[k], v)
		}
	}
}

func TestBuildResource_OmitsEmpty(t *testing.T) {
	// Empty fields must NOT produce empty-string attributes (those would
	// be valid OTel resource keys and would mislead the consumer).
	cfg := ResourceConfig{
		ServiceName: "x",
	}
	res := buildResource(cfg, "", nil, nil)
	for _, kv := range res.Attributes() {
		if kv.Value.Type() == attribute.STRING && kv.Value.AsString() == "" {
			t.Errorf("empty-string attribute leaked: %s", kv.Key)
		}
	}
	// Only service.name should be set.
	if got := len(res.Attributes()); got != 1 {
		t.Errorf("attrs len=%d, want 1", got)
	}
}

func TestBuildResource_GlobalTagsOnResource(t *testing.T) {
	// global_tags must land on the Resource (issue #202).
	cfg := ResourceConfig{
		ServiceName: "agent-x",
		Extra:       map[string]string{"k8s.cluster.name": "edge-01"},
	}
	res := buildResource(cfg, "1.0.0", nil, map[string]string{
		"site":   "paris",
		"tenant": "acme",
	})
	got := map[string]string{}
	for _, kv := range res.Attributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	if got["site"] != "paris" || got["tenant"] != "acme" {
		t.Errorf("global_tags missing from Resource: %v", got)
	}
	if got["k8s.cluster.name"] != "edge-01" {
		t.Errorf("explicit resource Extra lost: %v", got)
	}
}

func TestBuildResource_ExtraWinsOverGlobalTag(t *testing.T) {
	// A same-named key declared in the explicit resource: block overrides
	// the global_tag value.
	cfg := ResourceConfig{Extra: map[string]string{"site": "explicit"}}
	res := buildResource(cfg, "", nil, map[string]string{"site": "from-global"})
	for _, kv := range res.Attributes() {
		if string(kv.Key) == "site" && kv.Value.AsString() != "explicit" {
			t.Errorf("site=%q, want explicit (resource Extra must win)", kv.Value.AsString())
		}
	}
}

func TestBuildResource_HostAttrsForCorrelation(t *testing.T) {
	// host.*/os.* land on the resource so telemetry carries the same host.id as
	// the host entity (entity↔telemetry join).
	cfg := ResourceConfig{ServiceName: "agent-x"}
	hostAttrs := map[string]string{
		"host.id":   "h-001",
		"host.name": "web-1",
		"os.type":   "linux",
	}
	res := buildResource(cfg, "1.0.0", hostAttrs, nil)
	got := map[string]string{}
	for _, kv := range res.Attributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	if got["host.id"] != "h-001" || got["host.name"] != "web-1" || got["os.type"] != "linux" {
		t.Errorf("host resource attrs missing: %v", got)
	}
}

func TestBuildResource_OperatorOverridesHostAttr(t *testing.T) {
	// The loader records a resource: or global_tags host.name as the host
	// name override; it wins over the detected host attribute.
	common.SetHostNameOverride("operator-name")
	t.Cleanup(func() { common.SetHostNameOverride("") })
	cfg := ResourceConfig{Extra: map[string]string{"host.name": "operator-name"}}
	if got := resourceHostName(buildResource(cfg, "", map[string]string{"host.name": "detected"}, nil)); got != "operator-name" {
		t.Errorf("host.name = %q, want operator-name", got)
	}
}

func TestBuildResource_ConflictingHostNamesGiveOneName(t *testing.T) {
	// A file that skipped `config check` names the host twice: global_tags
	// wins as the canonical name, and the resource: value is not emitted.
	common.SetHostNameOverride("from-global-tags")
	t.Cleanup(func() { common.SetHostNameOverride("") })
	cfg := ResourceConfig{Extra: map[string]string{"host.name": "from-resource"}}
	res := buildResource(cfg, "", map[string]string{"host.name": "detected"}, map[string]string{"host.name": "from-global-tags"})

	var names []string
	for _, kv := range res.Attributes() {
		if string(kv.Key) == "host.name" {
			names = append(names, kv.Value.AsString())
		}
	}
	if len(names) != 1 || names[0] != "from-global-tags" {
		t.Errorf("host.name values = %v, want only from-global-tags", names)
	}
}

func resourceHostName(res interface{ Attributes() []attribute.KeyValue }) string {
	for _, kv := range res.Attributes() {
		if string(kv.Key) == "host.name" {
			return kv.Value.AsString()
		}
	}
	return ""
}

func TestWithoutVolatileOSAttrs_KeepsHostIdentity(t *testing.T) {
	in := map[string]string{
		"host.id":        "8f14e45f",
		"host.name":      "edge-01",
		"os.type":        "linux",
		"os.name":        "Ubuntu",
		"os.version":     "22.04",
		"os.build_id":    "6.8.0-45",
		"os.description": "Ubuntu 22.04.3 LTS",
	}
	want := map[string]string{
		"host.id":   "8f14e45f",
		"host.name": "edge-01",
		"os.type":   "linux",
		"os.name":   "Ubuntu",
	}
	got := withoutVolatileOSAttrs(in)
	if len(got) != len(want) {
		t.Fatalf("got %d attrs, want %d: %v", len(got), len(want), got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s=%q, want %q", k, got[k], v)
		}
	}
	for _, k := range volatileOSKeys {
		if _, ok := got[k]; ok {
			t.Errorf("volatile key %q must be absent", k)
		}
	}
	orig := map[string]string{
		"host.id":        "8f14e45f",
		"host.name":      "edge-01",
		"os.type":        "linux",
		"os.name":        "Ubuntu",
		"os.version":     "22.04",
		"os.build_id":    "6.8.0-45",
		"os.description": "Ubuntu 22.04.3 LTS",
	}
	if len(in) != len(orig) {
		t.Fatalf("input mutated: %v", in)
	}
	for k, v := range orig {
		if in[k] != v {
			t.Errorf("input mutated at %s: got %q, want %q", k, in[k], v)
		}
	}
	vol := volatileOSAttrs(in)
	wantVol := map[string]string{
		"os.version":     "22.04",
		"os.build_id":    "6.8.0-45",
		"os.description": "Ubuntu 22.04.3 LTS",
	}
	if len(vol) != len(wantVol) {
		t.Fatalf("volatileOSAttrs got %d attrs, want %d: %v", len(vol), len(wantVol), vol)
	}
	for k, v := range wantVol {
		if vol[k] != v {
			t.Errorf("volatileOSAttrs %s=%q, want %q", k, vol[k], v)
		}
	}
}

func TestBuildResource_StripsVolatileOSAttrs(t *testing.T) {
	in := map[string]string{
		"host.id":        "8f14e45f",
		"host.name":      "edge-01",
		"os.type":        "linux",
		"os.name":        "Ubuntu",
		"os.version":     "22.04",
		"os.build_id":    "6.8.0-45",
		"os.description": "Ubuntu 22.04.3 LTS",
	}
	res := buildResource(ResourceConfig{}, "", withoutVolatileOSAttrs(in), nil)
	for _, kv := range res.Attributes() {
		switch string(kv.Key) {
		case "os.version", "os.build_id", "os.description":
			t.Errorf("volatile key %q leaked into metrics resource", kv.Key)
		}
	}
}
