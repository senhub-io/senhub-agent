package wxscheck

import (
	"strings"
	"testing"
)

// An operator's explicit 8080 must be refused when the port is taken,
// never silently replaced; only an untouched default may move to 8081.
func TestTheDefaultPortIsNotPassedAsAChoice(t *testing.T) {
	wxs := readWxs(t)
	required := []string{
		`<Property Id="HTTP_PORT" Secure="yes" />`,
		`<SetProperty Id="HTTP_PORT_DEFAULTED" Action="MarkDefaultHttpPort" Value="1" After="AppSearch" Sequence="ui" Condition="NOT HTTP_PORT" />`,
		`<SetProperty Id="HTTP_PORT" Action="ShowDefaultHttpPort" Value="8080" After="MarkDefaultHttpPort" Sequence="ui" Condition="NOT HTTP_PORT" />`,
		`<SetProperty Id="SEED_HTTP_PORT" Action="SetSeedHttpPort" Value="[HTTP_PORT]" Before="SetSeedConfig" Sequence="execute" Condition="NOT Installed AND HTTP_PORT AND NOT (HTTP_PORT_DEFAULTED AND HTTP_PORT = &quot;8080&quot;)" />`,
		`--http-port &quot;[SEED_HTTP_PORT]&quot;`,
	}
	for _, want := range required {
		if !strings.Contains(wxs, want) {
			t.Errorf("WiX source does not contain %q", want)
		}
	}

	forbidden := []string{
		`--http-port &quot;[HTTP_PORT]&quot;`,
		`Id="HTTP_PORT" Value="8080" Secure`,
	}
	for _, unwanted := range forbidden {
		if strings.Contains(wxs, unwanted) {
			t.Errorf("WiX source contains %q", unwanted)
		}
	}
}
