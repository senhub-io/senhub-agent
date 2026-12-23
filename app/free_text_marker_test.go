package app

import (
	"reflect"
	"sort"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/extension"
)

const freeTextMarkerWarning = "free_text means the value is no longer checked for a network path, so it is only right for a pattern or a query, never for a value the agent opens"

func TestFreeTextAndCommaListAreDeliberate(t *testing.T) {
	catalog := extension.RegisteredCatalog()
	if len(catalog.Probes) < 60 {
		t.Fatalf("registered catalog has %d probes, want at least 60", len(catalog.Probes))
	}

	var freeText []string
	var commaList []string
	for _, probe := range catalog.Probes {
		walkDeliberateMarkers(t, "probe", probe.Type, "", probe.Params, &freeText, &commaList)
	}
	for _, output := range catalog.Outputs {
		walkDeliberateMarkers(t, "output", output.Type, "", output.Params, &freeText, &commaList)
	}

	sort.Strings(freeText)
	sort.Strings(commaList)

	wantFreeText := []string{
		"probe filetail.multiline.pattern",
		"probe filetail.parser.pattern",
		"probe http_check.content_match",
		"probe ipmi.sensors.exclude_names",
		"probe kubernetes_logs.multiline.pattern",
		"probe kubernetes_logs.parser.pattern",
		"probe process.filter.by_name",
		"probe prometheus_scrape.metric_match",
		"probe snmp_poll.discovery.governance_rules.match.sysname",
		"probe snmp_poll.interfaces.exclude",
		"probe snmp_poll.interfaces.include",
	}
	wantCommaList := []string{
		"output zabbix.server",
	}

	if !reflect.DeepEqual(freeText, wantFreeText) {
		t.Errorf("free_text parameters = %v, want %v; %s", freeText, wantFreeText, freeTextMarkerWarning)
	}
	if !reflect.DeepEqual(commaList, wantCommaList) {
		t.Errorf("comma_list parameters = %v, want %v", commaList, wantCommaList)
	}
}

func walkDeliberateMarkers(
	t *testing.T,
	kind string,
	typ string,
	prefix string,
	params []spec.ParamSpec,
	freeText *[]string,
	commaList *[]string,
) {
	t.Helper()
	for _, param := range params {
		path := param.Key
		if prefix != "" {
			path = prefix + "." + param.Key
		}
		name := kind + " " + typ + "." + path

		if param.FreeText {
			*freeText = append(*freeText, name)
			if param.NamesHostFile() || param.Secret {
				t.Errorf("free_text on %q is invalid because it names a host file or is secret; %s", name, freeTextMarkerWarning)
			}
		}
		if param.CommaList {
			*commaList = append(*commaList, name)
		}

		walkDeliberateMarkers(t, kind, typ, path, param.Fields, freeText, commaList)
	}
}
