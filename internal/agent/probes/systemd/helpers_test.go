//go:build !aix

// Cross-platform tests for the pure helpers in helpers.go.
// No build tag: these run on every OS (darwin, linux, windows).
// No live D-Bus connection is required — all inputs are constructed
// inline from dbus.UnitStatus literals.
package systemd

import (
	"testing"
	"time"

	dbus "github.com/coreos/go-systemd/v22/dbus"
)

// ---------------------------------------------------------------------------
// parseConfig
// ---------------------------------------------------------------------------

func TestParseConfig_Defaults(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{})
	if err != nil {
		t.Fatalf("parseConfig({}) returned error: %v", err)
	}
	if cfg.Interval != 30*time.Second {
		t.Errorf("default interval = %v; want 30s", cfg.Interval)
	}
	if cfg.Detail != systemdDetailState {
		t.Errorf("default detail = %q; want %q", cfg.Detail, systemdDetailState)
	}
	for _, typ := range defaultIncludeTypes {
		if !cfg.IncludeTypes[typ] {
			t.Errorf("default include_types missing %q", typ)
		}
	}
	if len(cfg.Units) != 0 {
		t.Errorf("default units should be empty, got %v", cfg.Units)
	}
}

func TestParseConfig_ExplicitUnits(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{
		"units":    []interface{}{"nginx.service", "*.timer"},
		"interval": 60,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Units) != 2 {
		t.Errorf("units count = %d; want 2", len(cfg.Units))
	}
	if cfg.Interval != 60*time.Second {
		t.Errorf("interval = %v; want 60s", cfg.Interval)
	}
	if cfg.Detail != systemdDetailState {
		t.Errorf("detail = %q; want default %q", cfg.Detail, systemdDetailState)
	}
}

func TestParseConfig_Detail(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{"detail": "full"})
	if err != nil {
		t.Fatalf("parseConfig with detail=full returned error: %v", err)
	}
	if cfg.Detail != systemdDetailFull {
		t.Errorf("detail = %q; want %q", cfg.Detail, systemdDetailFull)
	}

	if _, err := parseConfig(map[string]interface{}{"detail": "verbose"}); err == nil {
		t.Error("expected error for invalid detail")
	}
}

func TestParseConfig_IncludeTypes(t *testing.T) {
	cfg, err := parseConfig(map[string]interface{}{
		"include_types": []interface{}{"service"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.IncludeTypes["service"] {
		t.Error("include_types should contain service")
	}
	if cfg.IncludeTypes["timer"] {
		t.Error("include_types should not contain timer when explicitly set to service only")
	}
}

// ---------------------------------------------------------------------------
// unitTypeSuffix
// ---------------------------------------------------------------------------

func TestUnitTypeSuffix(t *testing.T) {
	cases := []struct {
		name     string
		expected string
	}{
		{"nginx.service", "service"},
		{"logrotate.timer", "timer"},
		{"sys-fs-fuse-connections.mount", "mount"},
		{"dbus.socket", "socket"},
		{"noextension", ""},
	}
	for _, c := range cases {
		got := unitTypeSuffix(c.name)
		if got != c.expected {
			t.Errorf("unitTypeSuffix(%q) = %q; want %q", c.name, got, c.expected)
		}
	}
}

// ---------------------------------------------------------------------------
// filterUnits
// ---------------------------------------------------------------------------

func makeUnit(name, active, sub, load string) dbus.UnitStatus {
	return dbus.UnitStatus{
		Name:        name,
		ActiveState: active,
		SubState:    sub,
		LoadState:   load,
	}
}

func TestFilterUnits_AllTypes_WhenUnitsEmpty(t *testing.T) {
	cfg := probeConfig{
		IncludeTypes: map[string]bool{"service": true, "timer": true},
	}
	all := []dbus.UnitStatus{
		makeUnit("nginx.service", "active", "running", "loaded"),
		makeUnit("logrotate.timer", "active", "waiting", "loaded"),
		makeUnit("dbus.socket", "active", "running", "loaded"),
	}
	unitFileStates := map[string]string{
		"nginx.service":   "enabled",
		"logrotate.timer": "enabled-runtime",
		"dbus.socket":     "static",
	}
	got := filterUnits(cfg, all, unitFileStates)
	if len(got) != 2 {
		t.Errorf("filterUnits: got %d units; want 2 (service+timer only)", len(got))
	}
}

func TestFilterUnits_GlobPattern(t *testing.T) {
	cfg := probeConfig{
		Units:        []string{"nginx.*", "ssh.service"},
		IncludeTypes: map[string]bool{"service": true, "socket": true},
	}
	all := []dbus.UnitStatus{
		makeUnit("nginx.service", "active", "running", "loaded"),
		makeUnit("nginx.socket", "active", "listening", "loaded"),
		makeUnit("ssh.service", "active", "running", "loaded"),
		makeUnit("cron.service", "active", "running", "loaded"),
	}
	got := filterUnits(cfg, all, nil)
	if len(got) != 3 {
		t.Errorf("filterUnits with globs: got %d; want 3", len(got))
	}
}

func TestFilterUnits_ExcludesUnknownType(t *testing.T) {
	cfg := probeConfig{
		IncludeTypes: map[string]bool{"service": true},
	}
	all := []dbus.UnitStatus{
		makeUnit("foo.service", "active", "running", "loaded"),
		makeUnit("bar.scope", "active", "running", "loaded"),
		makeUnit("baz.path", "active", "waiting", "loaded"),
	}
	unitFileStates := map[string]string{
		"foo.service": "enabled",
	}
	got := filterUnits(cfg, all, unitFileStates)
	if len(got) != 1 || got[0].Name != "foo.service" {
		t.Errorf("filterUnits: expected only foo.service, got %v", got)
	}
}

func TestFilterUnits_EmptyInput(t *testing.T) {
	cfg := probeConfig{
		IncludeTypes: map[string]bool{"service": true},
	}
	got := filterUnits(cfg, nil, nil)
	if len(got) != 0 {
		t.Errorf("filterUnits(nil): got %d; want 0", len(got))
	}
}

func TestFilterUnits_DefaultUsesUnitFileState(t *testing.T) {
	cfg := probeConfig{IncludeTypes: map[string]bool{"service": true}}
	all := []dbus.UnitStatus{
		makeUnit("enabled.service", "active", "running", "loaded"),
		makeUnit("enabled-runtime.service", "active", "running", "loaded"),
		makeUnit("disabled.service", "inactive", "dead", "loaded"),
		makeUnit("static.service", "inactive", "dead", "loaded"),
		makeUnit("unknown.service", "active", "running", "loaded"),
	}
	unitFileStates := map[string]string{
		"enabled.service":         "enabled",
		"enabled-runtime.service": "enabled-runtime",
		"disabled.service":        "disabled",
		"static.service":          "static",
		// unknown.service has no UnitFileState; it must not be selected.
	}

	got := filterUnits(cfg, all, unitFileStates)
	if len(got) != 2 {
		t.Fatalf("default selection: got %d units; want 2", len(got))
	}
	names := map[string]bool{}
	for _, u := range got {
		names[u.Name] = true
	}
	if !names["enabled.service"] || !names["enabled-runtime.service"] {
		t.Errorf("default selection: %v; want enabled and enabled-runtime", names)
	}
	if names["disabled.service"] || names["static.service"] || names["unknown.service"] {
		t.Errorf("default selection must not include disabled/static/unknown units: %v", names)
	}
}

func TestFilterUnits_ExplicitNamedUnitIgnoresUnitFileState(t *testing.T) {
	cfg := probeConfig{
		Units:        []string{"disabled.service"},
		IncludeTypes: map[string]bool{"service": true},
	}
	all := []dbus.UnitStatus{
		makeUnit("disabled.service", "inactive", "dead", "loaded"),
		makeUnit("enabled.service", "active", "running", "loaded"),
	}
	got := filterUnits(cfg, all, nil)
	if len(got) != 1 || got[0].Name != "disabled.service" {
		t.Errorf("explicit named disabled unit should be selected: got %v", got)
	}
}

// Each SSH login creates run-user-UID.mount and user-runtime-dir@UID.service,
// removed at logout; in the default view they became series (and PRTG
// channels) that stopped with the session.
func TestFilterUnits_DefaultViewLeavesSessionUnitsOut(t *testing.T) {
	cfg := probeConfig{IncludeTypes: map[string]bool{"service": true, "mount": true}}
	all := []dbus.UnitStatus{
		makeUnit("nginx.service", "active", "running", "loaded"),
		makeUnit("run-user-1000.mount", "active", "mounted", "loaded"),
		makeUnit("user-runtime-dir@1000.service", "active", "exited", "loaded"),
		makeUnit("user@1000.service", "active", "running", "loaded"),
		makeUnit("home.mount", "active", "mounted", "loaded"),
	}
	unitFileStates := map[string]string{
		"nginx.service": "enabled",
		"home.mount":    "enabled-runtime",
	}
	got := filterUnits(cfg, all, unitFileStates)
	if len(got) != 2 || got[0].Name != "nginx.service" || got[1].Name != "home.mount" {
		t.Errorf("default view = %v, want nginx.service and home.mount", got)
	}
	cfg.Units = []string{"user@*.service"}
	if got := filterUnits(cfg, all, nil); len(got) != 1 {
		t.Errorf("an explicit units list must still reach session units, got %v", got)
	}
}

// ---------------------------------------------------------------------------
// buildDatapoints
// ---------------------------------------------------------------------------

func TestBuildDatapoints_ActiveRunningLoaded(t *testing.T) {
	u := makeUnit("nginx.service", "active", "running", "loaded")
	ts := time.Unix(1000, 0)
	pts := buildDatapoints(u, ts, nil, "host-1", "host-1.example", systemdDetailFull)

	// Expect 4 datapoints: host.service.running and 3 systemd states (no NRestarts passed).
	if len(pts) != 4 {
		t.Fatalf("buildDatapoints: got %d points; want 4", len(pts))
	}

	byName := make(map[string]float64, len(pts))
	for _, p := range pts {
		byName[p.Name] = p.Value
	}

	if byName["systemd.unit.active_state"] != 1 {
		t.Errorf("active_state = %v; want 1", byName["systemd.unit.active_state"])
	}
	if byName["systemd.unit.sub_state"] != 1 {
		t.Errorf("sub_state = %v; want 1 (running)", byName["systemd.unit.sub_state"])
	}
	if byName["systemd.unit.load_state"] != 1 {
		t.Errorf("load_state = %v; want 1 (loaded)", byName["systemd.unit.load_state"])
	}
}

func TestBuildDatapoints_InactiveDeadNotFound(t *testing.T) {
	u := makeUnit("failed.service", "inactive", "dead", "not-found")
	pts := buildDatapoints(u, time.Now(), nil, "host-1", "host-1.example", systemdDetailFull)

	byName := make(map[string]float64, len(pts))
	for _, p := range pts {
		byName[p.Name] = p.Value
	}

	if byName["systemd.unit.active_state"] != 0 {
		t.Errorf("active_state = %v; want 0", byName["systemd.unit.active_state"])
	}
	if byName["systemd.unit.sub_state"] != 0 {
		t.Errorf("sub_state = %v; want 0 (dead)", byName["systemd.unit.sub_state"])
	}
	if byName["systemd.unit.load_state"] != 0 {
		t.Errorf("load_state = %v; want 0 (not-found)", byName["systemd.unit.load_state"])
	}
}

func TestBuildDatapoints_WithNRestarts(t *testing.T) {
	u := makeUnit("crashed.service", "active", "running", "loaded")
	restarts := float64(3)
	pts := buildDatapoints(u, time.Now(), &restarts, "host-1", "host-1.example", systemdDetailFull)

	// Expect 5 datapoints: host.service.running, 3 systemd states and restarts.
	if len(pts) != 5 {
		t.Fatalf("buildDatapoints with restarts: got %d points; want 5", len(pts))
	}
	byName := make(map[string]float64, len(pts))
	for _, p := range pts {
		byName[p.Name] = p.Value
	}
	if byName["systemd.unit.restarts"] != 3 {
		t.Errorf("restarts = %v; want 3", byName["systemd.unit.restarts"])
	}
}

func TestBuildDatapoints_TimerNoRestarts(t *testing.T) {
	// Timer units must never emit a restarts datapoint, even when a
	// non-nil nRestarts is supplied (the helper guards on unit type).
	u := makeUnit("logrotate.timer", "active", "waiting", "loaded")
	restarts := float64(0)
	pts := buildDatapoints(u, time.Now(), &restarts, "host-1", "host-1.example", systemdDetailFull)

	for _, p := range pts {
		if p.Name == "systemd.unit.restarts" {
			t.Errorf("timer unit emitted systemd.unit.restarts — unexpected")
		}
	}
}

func TestBuildDatapoints_SubStateTags(t *testing.T) {
	u := makeUnit("nginx.service", "active", "running", "loaded")
	pts := buildDatapoints(u, time.Now(), nil, "host-1", "host-1.example", systemdDetailFull)

	for _, p := range pts {
		if p.Name != "systemd.unit.sub_state" {
			continue
		}
		for _, tag := range p.Tags {
			if tag.Key == "sub_state" && tag.Value == "running" {
				return
			}
		}
		t.Error("sub_state datapoint missing sub_state=running tag")
	}
}

func TestBuildDatapoints_UnitTypeTags(t *testing.T) {
	cases := []struct {
		unitName string
		wantType string
	}{
		{"nginx.service", "service"},
		{"logrotate.timer", "timer"},
		{"dbus.socket", "socket"},
	}
	for _, c := range cases {
		u := makeUnit(c.unitName, "active", "running", "loaded")
		pts := buildDatapoints(u, time.Now(), nil, "host-1", "host-1.example", systemdDetailFull)
		for _, p := range pts {
			if p.Name == "systemd.unit.sub_state" {
				continue
			}
			for _, tag := range p.Tags {
				if tag.Key == "systemd.unit.type" {
					if tag.Value != c.wantType {
						t.Errorf("%s: systemd.unit.type = %q; want %q", c.unitName, tag.Value, c.wantType)
					}
					goto nextCase
				}
			}
		}
	nextCase:
	}
}

func TestBuildDatapoints_ListeningSubState(t *testing.T) {
	u := makeUnit("dbus.socket", "active", "listening", "loaded")
	pts := buildDatapoints(u, time.Now(), nil, "host-1", "host-1.example", systemdDetailFull)
	byName := make(map[string]float64, len(pts))
	for _, p := range pts {
		byName[p.Name] = p.Value
	}
	if byName["systemd.unit.sub_state"] != 1 {
		t.Errorf("sub_state for listening socket = %v; want 1", byName["systemd.unit.sub_state"])
	}
}

func TestBuildDatapoints_DetailState(t *testing.T) {
	u := makeUnit("nginx.service", "active", "running", "loaded")
	restarts := float64(3)
	pts := buildDatapoints(u, time.Now(), &restarts, "host-1", "host-1.example", systemdDetailState)

	if len(pts) != 1 {
		t.Fatalf("detail=state: got %d points; want 1", len(pts))
	}
	if pts[0].Name != "host.service.running" {
		t.Fatalf("detail=state point = %q; want host.service.running", pts[0].Name)
	}
	if pts[0].Value != 1 {
		t.Errorf("host.service.running = %v; want 1 (running)", pts[0].Value)
	}
	for _, tag := range pts[0].Tags {
		if tag.Key == "sub_state" {
			t.Error("detail=state must not emit sub_state tag")
		}
	}
	if len(pts) != 1 {
		t.Error("detail=state emitted more than active_state")
	}
}

func TestAddInstalledUnits(t *testing.T) {
	all := []dbus.UnitStatus{{Name: "a.service", ActiveState: "active"}}
	files := []dbus.UnitFile{
		{Path: "/etc/systemd/system/multi-user.target.wants/a.service", Type: "enabled"},
		{Path: "/usr/lib/systemd/system/b.service", Type: "enabled"},
	}
	states := map[string]string{}

	got := addInstalledUnits(all, files, states)

	if len(got) != 2 {
		t.Fatalf("got %d units, want 2", len(got))
	}
	if got[1].Name != "b.service" || got[1].ActiveState != "inactive" {
		t.Errorf("added unit = %+v, want b.service inactive", got[1])
	}
	if states["b.service"] != "enabled" {
		t.Errorf("states[b.service] = %q, want enabled", states["b.service"])
	}
}

// An enabled template is not a service of its own; an enabled instance
// of it is.
func TestAddInstalledUnitsSkipsTemplates(t *testing.T) {
	states := map[string]string{}
	got := addInstalledUnits(nil, []dbus.UnitFile{
		{Path: "/usr/lib/systemd/system/getty@.service", Type: "enabled"},
		{Path: "/etc/systemd/system/getty.target.wants/getty@tty1.service", Type: "enabled"},
	}, states)
	if len(got) != 1 || got[0].Name != "getty@tty1.service" || states["getty@tty1.service"] != "enabled" {
		t.Fatalf("units = %+v, states %v; want only the instance getty@tty1.service", got, states)
	}
}
