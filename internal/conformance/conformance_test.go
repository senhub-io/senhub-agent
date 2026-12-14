package conformance

import (
	"testing"
)

const casesDir = "testdata/cases"

func loadAll(t *testing.T) []Case {
	t.Helper()
	cases, err := LoadCases(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no conformance case found")
	}
	return cases
}

func TestCases_AreWellFormed(t *testing.T) {
	seen := map[string]string{}
	for _, c := range loadAll(t) {
		if c.ID == "" {
			t.Errorf("%s: a case has no id", c.File)
			continue
		}
		if prev, dup := seen[c.ID]; dup {
			t.Errorf("%s: id %s already used in %s", c.File, c.ID, prev)
		}
		seen[c.ID] = c.File
		if !Rules[c.Rule] {
			t.Errorf("%s: unknown rule %q", c.ID, c.Rule)
		}
		switch c.Verdict {
		case "conforming":
		case "rejected":
			if c.InjectedOutput == nil || !Rules[c.Violates] {
				t.Errorf("%s: a rejected case needs injected_output and a known violates rule", c.ID)
			}
		default:
			t.Errorf("%s: verdict %q", c.ID, c.Verdict)
		}
	}
}

// Every negative case must be refused, and for the rule it names: a suite
// that cannot fail proves nothing.
func TestNegativeCases_AreRejectedForTheirRule(t *testing.T) {
	for _, c := range loadAll(t) {
		if c.Verdict != "rejected" {
			continue
		}
		t.Run(c.ID, func(t *testing.T) {
			vs := Check(*c.InjectedOutput, c.InputLog)
			for _, v := range vs {
				if v.Rule == c.Violates {
					return
				}
			}
			t.Errorf("%s (%s) not rejected for %q; violations: %v", c.ID, c.Title, c.Violates, vs)
		})
	}
}

// The checker accepts the contract's own example of a conforming host
// metric, so a rejection above is the rule and not a checker that refuses
// everything.
func TestCheck_AcceptsAConformingOutput(t *testing.T) {
	out := Output{
		Resource: map[string]any{
			"host.id":             "4c4c4544-0042-3510-8051-b4c04f4e3732",
			"host.name":           "web-01.example.net",
			"service.name":        "senhub-agent",
			"service.instance.id": "6a0d9c2e-3b1f-4e8a-9c7d-1f2e3a4b5c6d",
		},
		Scope: &Scope{Name: "senhub.probe.system", Version: "1.4.2"},
		Points: []Point{
			{Metric: "system.cpu.utilization", Attributes: map[string]any{"cpu.logical_number": 0, "cpu.mode": "user", "senhub.probe.name": "system"}},
			{Metric: "http.client.request.duration", Attributes: map[string]any{"otel.metric.overflow": true}},
			{Metric: "senhub.modbus.register.value", Attributes: map[string]any{"server.address": "192.0.2.50", "senhub.modbus.register": "40001", "senhub.probe.name": "plc-1"}},
		},
	}
	if vs := Check(out, ""); len(vs) != 0 {
		t.Errorf("conforming output rejected: %v", vs)
	}
	syslog := Output{
		Resource: map[string]any{"host.name": "db-02.example.net", "service.name": "senhub-agent", "service.instance.id": "6a0d9c2e-3b1f-4e8a-9c7d-1f2e3a4b5c6d"},
		Scope:    &Scope{Name: "senhub.probe.syslog", Version: "1.4.2"},
		Log:      map[string]any{"severity_number": 17, "severity_text": "err"},
	}
	if vs := Check(syslog, "<11>1 2026-12-14T08:00:00Z db-02 app - - - could not write block"); len(vs) != 0 {
		t.Errorf("conforming remote syslog record rejected: %v", vs)
	}
}

// The positive cases need each producer fed with the case's input; they
// are wired one producer at a time (ent#1100). Listing them keeps the
// count visible in the test output.
func TestPositiveCases_AwaitTheirProducer(t *testing.T) {
	for _, c := range loadAll(t) {
		if c.Verdict != "conforming" {
			continue
		}
		t.Run(c.ID, func(t *testing.T) {
			t.Skipf("%s: producer not wired to the suite yet (ent#1100)", c.Rule)
		})
	}
}
