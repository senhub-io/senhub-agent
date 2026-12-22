package probes_test

import (
	"regexp"
	"testing"

	"senhub-agent.go/internal/agent/probes/spec"
)

// reviewedNonHostFileParams records parameters that resemble host files but are
// only compared with host names or otherwise never opened.
var reviewedNonHostFileParams = map[string]string{
	"smart.exclude_devices":         "compared with the scanned names, never opened",
	"kubernetes_logs.scan_interval": "a cadence, not a path",
	"linux_logs.identifiers":        "names compared with the journal's, never opened",
	"snmp_poll.mibs":                "names of built-in tables, never opened",
	"solr.endpoint":                 "a URL; only its scheme, host and port are used",
	"solr.jolokia_url":              "a URL; only its scheme, host and port are used",
}

// TestHostFileParamsAreClassified checks that every parameter that looks like a
// file, a directory or a socket of the host is recognised by NamesHostFile
// (declaring HostFile when the key does not say so) or is reviewed here. The
// list fails closed, so a new parameter cannot ship unclassified.
func TestHostFileParamsAreClassified(t *testing.T) {
	hostFileKey := regexp.MustCompile(`(?i)(^|_)(file|files|path|paths|dir|dirs|directory|folder|folders|root|home|base|dest|socket|sock|pem|key|keys|cert|ca|keytab|wallet|store|bin|binary|runner|command|device|devices|log|logs|mib|mibs|workdir)(_|$)`)
	hostFileText := regexp.MustCompile(`(?i)(\bfiles?\b|\bfolders?\b|\bdirector(y|ies)\b|\bpaths?\b|\bsockets?\b|\bPEM\b|\bbinary\b|\bprogram\b|unix:|(^|[\s,])/(etc|var|usr|opt|run|dev|home|proc|tmp)/)`)

	probes := spec.Registered()
	registeredProbes := make(map[string]bool, len(probes))
	declared := make(map[string]bool)
	recognised := make(map[string]bool)

	var walk func(string, []spec.ParamSpec)
	walk = func(prefix string, params []spec.ParamSpec) {
		for _, param := range params {
			path := prefix + "." + param.Key
			switch param.Kind {
			case spec.KindString, spec.KindStringList, spec.KindMap:
				declared[path] = true
				namesHostFile := param.NamesHostFile()
				if namesHostFile {
					recognised[path] = true
				}
				looksLikeHostFile := hostFileKey.MatchString(param.Key) ||
					hostFileText.MatchString(param.Description) ||
					hostFileText.MatchString(param.Example)
				if looksLikeHostFile && !namesHostFile {
					if _, ok := reviewedNonHostFileParams[path]; !ok {
						t.Errorf("host file parameter %q must be recognised by NamesHostFile or reviewed", path)
					}
				}
			}
			walk(path, param.Fields)
		}
	}

	for _, probe := range probes {
		registeredProbes[probe.Type] = true
	}
	for _, probe := range probes {
		walk(probe.Type, probe.Params)
	}

	for path, reason := range reviewedNonHostFileParams {
		probeType := path
		for i := 0; i < len(path); i++ {
			if path[i] == '.' {
				probeType = path[:i]
				break
			}
		}
		if !registeredProbes[probeType] {
			continue
		}
		if !declared[path] {
			t.Errorf("reviewed non-host-file parameter %q is no longer declared: %s", path, reason)
			continue
		}
		if recognised[path] {
			t.Errorf("reviewed non-host-file parameter %q is already recognised by NamesHostFile", path)
		}
	}
}
