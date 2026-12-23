package app

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

func TestLocalNameMarkerIsDeliberate(t *testing.T) {
	catalog := extension.RegisteredCatalog()
	if len(catalog.Probes) < 60 || len(catalog.Outputs) < 6 {
		t.Fatalf("catalogue has only %d probes and %d outputs; nothing would be proven", len(catalog.Probes), len(catalog.Outputs))
	}

	const warning = "local_name opens something: the value is no longer compared with allowed_destinations, so a server can send any value there, and it is only right for a name of this host, never for an address the agent connects to"

	var marked []string
	var walk func(prefix, path string, params []spec.ParamSpec)
	walk = func(prefix, path string, params []spec.ParamSpec) {
		for _, param := range params {
			dotted := param.Key
			if path != "" {
				dotted = path + "." + param.Key
			}
			entry := prefix + "." + dotted
			if param.LocalName {
				marked = append(marked, entry)
				if !param.Destination || param.Secret || len(param.Fields) != 0 {
					t.Fatalf("invalid local_name marker on %s: it must have Destination and must not be Secret or have Fields\n%s", entry, warning)
				}
			}
			walk(prefix, dotted, param.Fields)
		}
	}

	for _, output := range catalog.Outputs {
		walk("output "+output.Type, "", output.Params)
	}
	for _, probe := range catalog.Probes {
		walk("probe "+probe.Type, "", probe.Params)
	}

	sort.Strings(marked)
	want := []string{"output zabbix.hostname"}
	if !reflect.DeepEqual(marked, want) {
		t.Fatalf("unexpected local_name markers:\n%s\nwant:\n%s\n%s", strings.Join(marked, "\n"), strings.Join(want, "\n"), warning)
	}
}
