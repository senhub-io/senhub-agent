package wxscheck

import (
	"encoding/xml"
	"strings"
	"testing"
)

// The automatic rollback installs the previous MSI over a newer one: the
// package being installed decides, so every MSI from now on must accept a
// downgrade instead of aborting it.
func TestMajorUpgradeAllowsDowngrades(t *testing.T) {
	wxs := readWxs(t)
	start := strings.Index(wxs, "<MajorUpgrade")
	if start < 0 {
		t.Fatal("no MajorUpgrade element")
	}
	elem := wxs[start : start+strings.Index(wxs[start:], "/>")]
	if !strings.Contains(elem, `AllowDowngrades="yes"`) {
		t.Errorf("MajorUpgrade does not allow downgrades: %s", elem)
	}
	if strings.Contains(elem, "DowngradeErrorMessage") {
		t.Errorf("MajorUpgrade still refuses downgrades: %s", elem)
	}
}

type failure struct {
	Action string `xml:"Action,attr"`
	Delay  string `xml:"Delay,attr"`
}

type failureActions struct {
	ResetPeriod string    `xml:"ResetPeriod,attr"`
	OnInstall   string    `xml:"OnInstall,attr"`
	OnReinstall string    `xml:"OnReinstall,attr"`
	Failures    []failure `xml:"Failure"`
}

// The restart policy goes through the Windows Installer table, which Windows
// Installer restores when it rolls an install back; the WiX util custom
// action it replaces has no undo step and left the service without it.
func TestServiceRestartPolicyIsNative(t *testing.T) {
	wxs := readWxs(t)
	if strings.Contains(wxs, "<util:ServiceConfig") {
		t.Error("the restart policy still uses util:ServiceConfig")
	}
	start := strings.Index(wxs, "<ServiceConfigFailureActions")
	if start < 0 {
		t.Fatal("no ServiceConfigFailureActions element")
	}
	end := strings.Index(wxs[start:], "</ServiceConfigFailureActions>")
	if end < 0 {
		t.Fatal("ServiceConfigFailureActions is not closed")
	}
	var fa failureActions
	if err := xml.Unmarshal([]byte(wxs[start:start+end+len("</ServiceConfigFailureActions>")]), &fa); err != nil {
		t.Fatal(err)
	}
	if fa.ResetPeriod != "86400" || fa.OnInstall != "yes" || fa.OnReinstall != "yes" {
		t.Errorf("reset period / scope = %+v", fa)
	}
	if len(fa.Failures) != 3 {
		t.Fatalf("%d failure actions, want 3", len(fa.Failures))
	}
	for i, f := range fa.Failures {
		if f.Action != "restart" || f.Delay != "10000" {
			t.Errorf("failure %d = %+v, want restart after 10000 ms", i+1, f)
		}
	}
}
