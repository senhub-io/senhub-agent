package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/discover"
	"senhub-agent.go/internal/cliexit"
)

func discoverTestReport() discover.Report {
	return discover.Report{
		Verdicts: []discover.Verdict{
			{
				Program:   "uncovered-prog",
				Port:      5432,
				Transport: "tcp",
				Status:    discover.StatusUncovered,
				Reason:    "no probe configured",
				ProbeType: "postgres",
			},
			{
				Program:   "unknown-prog",
				Port:      8080,
				Transport: "tcp",
				Status:    discover.StatusUnknown,
				Reason:    "owning process not visible",
			},
			{
				Program:   "catalogless-prog",
				Port:      9999,
				Transport: "tcp",
				Status:    discover.StatusNotInCatalog,
				Reason:    "no probe type",
			},
		},
		UncoveredCount: 1,
	}
}

func TestRenderDiscoverJSON(t *testing.T) {
	rep := discoverTestReport()
	var buf bytes.Buffer
	code := renderDiscover(rep, discoverRenderOptions{jsonMode: true, configPresent: true}, &buf)
	if code != cliexit.OK {
		t.Fatalf("code = %d, want %d", code, cliexit.OK)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if m["schema"] != "senhub.cli.discover/v1" {
		t.Errorf("schema = %v", m["schema"])
	}
	if m["config_present"] != true {
		t.Errorf("config_present = %v", m["config_present"])
	}
	if m["uncovered_count"] != float64(1) {
		t.Errorf("uncovered_count = %v", m["uncovered_count"])
	}
	services, ok := m["services"].([]interface{})
	if !ok || len(services) != 3 {
		t.Errorf("services = %v (len %d)", m["services"], len(services))
	}
}

func TestRenderDiscoverTextDefault(t *testing.T) {
	rep := discoverTestReport()
	var buf bytes.Buffer
	code := renderDiscover(rep, discoverRenderOptions{configPresent: true}, &buf)
	if code != cliexit.OK {
		t.Fatalf("code = %d", code)
	}
	out := buf.String()
	if !strings.Contains(out, "5432") {
		t.Errorf("missing uncovered port")
	}
	if !strings.Contains(out, "1 uncovered service(s)") {
		t.Errorf("missing uncovered summary")
	}
	folded := strings.ToLower(out)
	if strings.Contains(folded, "catalogless-prog") {
		t.Errorf("not_in_catalog program should be folded away")
	}
	if !strings.Contains(folded, "have no probe known for their port") {
		t.Errorf("missing folded summary line")
	}
}

func TestRenderDiscoverTextShowAll(t *testing.T) {
	rep := discoverTestReport()
	var buf bytes.Buffer
	code := renderDiscover(rep, discoverRenderOptions{showAll: true, configPresent: true}, &buf)
	if code != cliexit.OK {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(buf.String(), "catalogless-prog") {
		t.Errorf("not_in_catalog program should be listed with --all")
	}
}

func TestRenderDiscoverTextNoConfig(t *testing.T) {
	rep := discoverTestReport()
	var buf bytes.Buffer
	code := renderDiscover(rep, discoverRenderOptions{}, &buf)
	if code != cliexit.OK {
		t.Fatalf("code = %d", code)
	}
	if !strings.HasPrefix(buf.String(), "No configuration file found, nothing is monitored yet.") {
		t.Errorf("missing no-config preamble: %q", buf.String())
	}
}

func TestRenderDiscoverTextLocalScope(t *testing.T) {
	rep := discover.Report{
		Verdicts: []discover.Verdict{{
			Program:   "local-prog",
			Port:      1234,
			Transport: "tcp",
			Status:    discover.StatusCovered,
			LocalOnly: true,
		}},
	}
	var buf bytes.Buffer
	if code := renderDiscover(rep, discoverRenderOptions{configPresent: true}, &buf); code != cliexit.OK {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(buf.String(), "local") {
		t.Errorf("missing local scope")
	}
}

func TestDiscoverMainHelp(t *testing.T) {
	var buf bytes.Buffer
	if code := discoverMain([]string{"-h"}, &buf); code != cliexit.OK {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(buf.String(), "Usage: agent discover") {
		t.Errorf("missing usage text")
	}
}

func TestDiscoverMainUnknownFlag(t *testing.T) {
	var buf bytes.Buffer
	if code := discoverMain([]string{"--bogus"}, &buf); code != cliexit.Failure {
		t.Fatalf("code = %d, want %d", code, cliexit.Failure)
	}
}
