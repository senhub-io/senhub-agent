package discover

import (
	"sort"
	"strconv"

	"senhub-agent.go/internal/agent/services/configuration"
)

// TargetsFromConfig reduces the applied probe configuration to the enabled
// probes the classifier needs, each with the ports it monitors. A probe's ports
// come from its explicit "port"/"ports" parameters when present, otherwise from
// the catalog default for its type. Disabled probes and probes with an empty
// type are skipped.
func TargetsFromConfig(probesCfg []configuration.ProbeConfig, cat Catalog) []ProbeTarget {
	targets := make([]ProbeTarget, 0, len(probesCfg))
	for _, p := range probesCfg {
		if !p.IsEnabled() || p.Type == "" {
			continue
		}
		ports := explicitPorts(p.Params)
		if len(ports) == 0 {
			if entry, ok := cat.Entry(p.Type); ok {
				ports = append([]uint32(nil), entry.DefaultPorts...)
			}
		} else {
			sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
		}
		targets = append(targets, ProbeTarget{Type: p.Type, Ports: ports})
	}
	return targets
}

func explicitPorts(params configuration.ProbeConfigParams) []uint32 {
	var ports []uint32
	seen := map[uint32]bool{}
	add := func(v interface{}) {
		if port, ok := scalarToUint32(v); ok && !seen[port] {
			seen[port] = true
			ports = append(ports, port)
		}
	}
	if raw, ok := params["port"]; ok {
		add(raw)
	}
	if raw, ok := params["ports"]; ok {
		if list, ok := raw.([]interface{}); ok {
			for _, item := range list {
				add(item)
			}
		} else {
			add(raw)
		}
	}
	return ports
}

func scalarToUint32(v interface{}) (uint32, bool) {
	if port, ok := toUint32(v); ok {
		return port, true
	}
	// Ports may arrive as strings from YAML/JSON configuration.
	if s, ok := v.(string); ok {
		if n, err := strconv.ParseUint(s, 10, 32); err == nil && n > 0 {
			return uint32(n), true
		}
	}
	return 0, false
}
