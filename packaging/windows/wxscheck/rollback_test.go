package wxscheck

import (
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
	for _, refused := range []string{"DowngradeErrorMessage", "AllowSameVersionUpgrades"} {
		if strings.Contains(elem, refused) {
			t.Errorf("MajorUpgrade carries %s, which WiX refuses with AllowDowngrades: %s", refused, elem)
		}
	}
}

// The restart policy stays on util:ServiceConfig: WiX warns that the
// Windows Installer failure-actions table does not work as expected
// (WIX1149). Windows Installer does not restore the policy when it rolls
// an install back; the agent puts it back at start.
func TestServiceRestartPolicy(t *testing.T) {
	wxs := readWxs(t)
	if strings.Contains(wxs, "<ServiceConfigFailureActions") {
		t.Error("ServiceConfigFailureActions is used; WiX documents it as unreliable")
	}
	start := strings.Index(wxs, "<util:ServiceConfig")
	if start < 0 {
		t.Fatal("no util:ServiceConfig element")
	}
	elem := wxs[start : start+strings.Index(wxs[start:], "/>")]
	for _, attr := range []string{
		`FirstFailureActionType="restart"`,
		`SecondFailureActionType="restart"`,
		`ThirdFailureActionType="restart"`,
		`RestartServiceDelayInSeconds="10"`,
		`ResetPeriodInDays="1"`,
	} {
		if !strings.Contains(elem, attr) {
			t.Errorf("util:ServiceConfig lacks %s", attr)
		}
	}
}
