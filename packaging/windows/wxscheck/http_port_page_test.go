package wxscheck

import (
	"os"
	"strings"
	"testing"
)

func TestHttpPortPage(t *testing.T) {
	wxs := readWxs(t)

	tag := func(marker string) string {
		t.Helper()
		pos := strings.Index(wxs, marker)
		if pos < 0 {
			t.Fatalf("wxs does not contain %q", marker)
		}
		start := strings.LastIndex(wxs[:pos], "<")
		end := strings.Index(wxs[pos:], ">")
		if start < 0 || end < 0 {
			t.Fatalf("cannot read element containing %q", marker)
		}
		return wxs[start : pos+end+1]
	}

	const registryKey = `SOFTWARE\Sensor Factory\SenHub Agent`

	portValue := tag(`Name="HttpPort"`)
	if !strings.Contains(portValue, `Value="unknown"`) {
		t.Error("HttpPort registry value does not have the unknown fallback")
	}
	if !strings.Contains(portValue, `Key="`+registryKey+`"`) {
		t.Error("HttpPort registry value uses an unexpected key")
	}

	record := tag(`CustomAction Id="RecordHttpPort"`)
	if !strings.Contains(record, `Return="ignore"`) {
		t.Error("RecordHttpPort must ignore failure")
	}
	if !strings.Contains(wxs, `<Custom Action="RecordHttpPort" After="WriteRegistryValues"`) {
		t.Error("RecordHttpPort is not sequenced after WriteRegistryValues")
	}

	portLocation := tag(`Action="SetPortLocationText"`)
	if !strings.Contains(portLocation, `After="ExecuteAction"`) {
		t.Error("SetPortLocationText is not sequenced after ExecuteAction")
	}

	show := tag(`Custom Action="ShowHttpPort"`)
	if !strings.Contains(show, `After="SetPortLocationText"`) {
		t.Error("ShowHttpPort is not sequenced after SetPortLocationText")
	}
	showAction := tag(`CustomAction Id="ShowHttpPort"`)
	if !strings.Contains(showAction, `Bitness="always64"`) {
		t.Error("ShowHttpPort must always use the 64-bit script host")
	}

	script, err := os.ReadFile("../http-port.vbs")
	if err != nil {
		t.Fatal(err)
	}
	scriptText := string(script)
	if !strings.Contains(scriptText, `HKLM\`+registryKey+`\HttpPort`) {
		t.Error("script does not read the registry path used by the wxs")
	}
	if !strings.Contains(scriptText, "8080") {
		t.Error("script does not handle the default port")
	}
}
