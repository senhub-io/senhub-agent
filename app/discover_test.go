package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/discover"
	"senhub-agent.go/internal/cliexit"
)

func TestRenderDiscoverJSON(t *testing.T) {
	rep := discover.Report{
		Verdicts: []discover.Verdict{
			{Program: "postgres", ListenAddress: "0.0.0.0", Port: 5432, Transport: "tcp", Status: discover.StatusUncovered, Reason: "no postgres probe configured", ProbeType: "postgresql"},
			{Program: "", ListenAddress: "127.0.0.1", Port: 9999, Transport: "tcp", Status: discover.StatusUnknown, Reason: "process not visible"},
		},
		UncoveredCount: 1,
	}

	var buf bytes.Buffer
	if code := renderDiscover(rep, true, &buf); code != cliexit.OK {
		t.Fatalf("renderDiscover json: code = %d, want OK", code)
	}

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if got["schema"] != "senhub.cli.discover/v1" {
		t.Errorf("schema = %v, want senhub.cli.discover/v1", got["schema"])
	}
	if n, ok := got["uncovered_count"].(float64); !ok || n != 1 {
		t.Errorf("uncovered_count = %v, want 1", got["uncovered_count"])
	}
	services, ok := got["services"].([]any)
	if !ok || len(services) != 2 {
		t.Errorf("services = %v, want 2 entries", got["services"])
	}
}

func TestRenderDiscoverText(t *testing.T) {
	rep := discover.Report{
		Verdicts: []discover.Verdict{
			{Program: "redis-server", ListenAddress: "0.0.0.0", Port: 6379, Transport: "tcp", Status: discover.StatusUncovered, Reason: "no redis probe configured", ProbeType: "redis"},
		},
		UncoveredCount: 1,
	}

	var buf bytes.Buffer
	if code := renderDiscover(rep, false, &buf); code != cliexit.OK {
		t.Fatalf("renderDiscover text: code = %d, want OK", code)
	}
	out := buf.String()
	for _, want := range []string{"6379", "uncovered", "no redis probe configured", `"covered" means a probe targets`} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestDiscoverMainHelp(t *testing.T) {
	var buf bytes.Buffer
	if code := discoverMain([]string{"-h"}, &buf); code != cliexit.OK {
		t.Fatalf("code = %d, want OK", code)
	}
	if !strings.Contains(buf.String(), "Usage: agent discover") {
		t.Errorf("output missing usage header:\n%s", buf.String())
	}
}

func TestDiscoverMainUnknownFlag(t *testing.T) {
	var buf bytes.Buffer
	if code := discoverMain([]string{"--bogus"}, &buf); code != cliexit.Failure {
		t.Fatalf("code = %d, want Failure", code)
	}
}
