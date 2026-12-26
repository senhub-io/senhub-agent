package discover

import (
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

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
		host, urlPort, urlPortOK := targetHostPort(p.Params)
		ports := explicitPorts(p.Params)
		if len(ports) == 0 && urlPortOK {
			ports = []uint32{urlPort}
		}
		if len(ports) == 0 {
			if entry, ok := cat.Entry(p.Type); ok {
				ports = append([]uint32(nil), entry.DefaultPorts...)
			}
		} else {
			sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
		}
		targets = append(targets, ProbeTarget{Type: p.Type, Host: host, Ports: ports})
	}
	return targets
}

// targetHostPort extracts the probe's target host and, when present, its
// port, from the configuration parameters. It reads the scalar host fields
// first (host, server, address, target, hostname), then a full-address
// field (endpoint, url, uri, dsn, base_url, connection_string). The raw
// address value is NEVER returned, logged or displayed: only the parsed
// host and port leave this function, because the value may embed a password.
func targetHostPort(params configuration.ProbeConfigParams) (host string, port uint32, portOK bool) {
	for _, key := range []string{"host", "server", "address", "target", "hostname"} {
		if raw, ok := params[key]; ok {
			if s, ok := raw.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					host = s
					break
				}
			}
		}
	}
	for _, key := range []string{"endpoint", "url", "uri", "dsn", "base_url", "connection_string"} {
		if raw, ok := params[key]; ok {
			s, ok := raw.(string)
			if !ok {
				continue
			}
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			h, p, pOK := parseAddress(s)
			if host == "" {
				host = h
			}
			if pOK {
				port = p
				portOK = true
			}
			break // only the first address field found is used
		}
	}
	return host, port, portOK
}

// parseAddress pulls a host and optional port out of a connection string
// without ever exposing the string itself. It handles scheme URLs
// (scheme://[user:pass@]host[:port]/...), libpq-style keyword strings
// (host=... port=...), and bare host:port. Credentials in the value are
// never read beyond discarding them.
func parseAddress(v string) (host string, port uint32, portOK bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", 0, false
	}

	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil {
			return "", 0, false
		}
		host = u.Hostname()
		if ps := u.Port(); ps != "" {
			if p, ok := scalarToUint32(ps); ok {
				port, portOK = p, true
			}
		}
		return host, port, portOK
	}

	if strings.Contains(v, "=") {
		tokens := strings.FieldsFunc(v, func(r rune) bool {
			return r == ' ' || r == ';'
		})
		for _, tok := range tokens {
			parts := strings.SplitN(tok, "=", 2)
			if len(parts) != 2 {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(parts[0]))
			val := strings.TrimSpace(parts[1])
			switch key {
			case "host", "hostaddr", "server":
				if host == "" {
					host = val
				}
			case "port":
				if p, ok := scalarToUint32(val); ok {
					port, portOK = p, true
				}
			}
		}
		return host, port, portOK
	}

	if h, portStr, err := net.SplitHostPort(v); err == nil {
		host = h
		if p, ok := scalarToUint32(portStr); ok {
			port, portOK = p, true
		}
		return host, port, portOK
	}

	return v, 0, false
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
