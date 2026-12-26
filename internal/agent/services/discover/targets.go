package discover

import (
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/configuration"
)

// TargetsFromConfig builds the target list (hosts and ports) for every enabled
// probe, driven by each probe's declared schema so address parameters are
// picked up automatically. A probe with no configured target is local (empty
// Hosts, TargetConfigured=false); a probe with a configured but unparseable
// target keeps TargetConfigured=true with empty Hosts (undecidable, never
// assumed local). Ports come from explicit values, then the port embedded in
// an address, then the catalog defaults.
func TargetsFromConfig(probesCfg []configuration.ProbeConfig, cat Catalog) []ProbeTarget {
	targets := make([]ProbeTarget, 0, len(probesCfg))
	for _, p := range probesCfg {
		if !p.IsEnabled() || p.Type == "" {
			continue
		}
		hosts, urlPort, urlPortOK, configured := targetHostPort(p.Type, p.Params)
		ports := explicitPorts(p.Params)
		if len(ports) == 0 && urlPortOK {
			ports = []uint32{urlPort}
		}
		if len(ports) == 0 {
			if e, ok := cat.Entry(p.Type); ok {
				ports = append([]uint32(nil), e.DefaultPorts...)
			}
		} else {
			sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
		}
		targets = append(targets, ProbeTarget{
			Type:             p.Type,
			Hosts:            hosts,
			TargetConfigured: configured,
			Ports:            ports,
		})
	}
	return targets
}

// fallbackAddressKeys lists the parameter keys consulted when a probe has no
// declared schema. It mirrors the common naming used across probe types.
var fallbackAddressKeys = []string{
	"host", "hosts", "hostname", "server", "servers",
	"address", "addresses", "target", "targets",
	"endpoint", "endpoints", "url", "urls", "uri",
	"dsn", "brokers", "nodes", "connection_string",
}

// isListenOrSocketKey reports keys that are not remote connect targets: a
// listen/bind address of a receiver, or a local unix socket.
func isListenOrSocketKey(key string) bool {
	switch strings.ToLower(key) {
	case "bind_address", "listen_address", "socket", "socket_path":
		return true
	}
	// Matched by exact key, not substring: a connect-target key that merely
	// contains "bind" or "listen" (a peer_listen_host) must not be excluded.
	// A socket path not listed here is still safe: it parses to no host and is
	// judged undecidable, never local.
	return false
}

// targetHostPort collects every target host a probe is configured to reach,
// driven by the probe's schema so a new address parameter is picked up
// automatically. configured is true when a target parameter is present even
// if no host could be parsed from it (the target is then undecidable, never
// assumed local). Listener and socket parameters are not connect targets and
// are skipped. Raw values are never returned; only parsed hosts and a port.
func targetHostPort(probeType string, params configuration.ProbeConfigParams) (hosts []string, port uint32, portOK bool, configured bool) {
	paths := fallbackAddressKeys
	if s, ok := probes.ProbeSpecFor(probeType); ok {
		paths = addressParamPaths(s.Params)
	}
	for _, path := range paths {
		last := path
		if i := strings.LastIndex(path, "."); i >= 0 {
			last = path[i+1:]
		}
		if isListenOrSocketKey(last) {
			continue
		}
		val, present := lookupPath(params, path)
		if !present {
			continue
		}
		configured = true
		for _, s := range toStringList(val) {
			h, pp, pOK := parseAddress(s)
			if h != "" {
				hosts = append(hosts, h)
			}
			if pOK && !portOK {
				port, portOK = pp, true
			}
		}
	}
	return hosts, port, portOK, configured
}

// lookupPath walks a dotted path through nested parameter maps. It returns
// false as soon as a segment is missing or an intermediate value is not a map
// (a block list is not walked: its address fields, if any, are register or
// per-item values, not a single connect target).
func lookupPath(params configuration.ProbeConfigParams, path string) (interface{}, bool) {
	var current interface{} = params
	for _, seg := range strings.Split(path, ".") {
		m, ok := current.(map[string]interface{})
		if !ok {
			return nil, false
		}
		val, ok := m[seg]
		if !ok {
			return nil, false
		}
		current = val
	}
	return current, true
}

// toStringList turns a scalar string or a list into the strings it holds,
// ignoring non-string items.
func toStringList(v interface{}) []string {
	switch t := v.(type) {
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	case []string:
		return t
	case []interface{}:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

var hostLabelRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)

// validHost reports whether s has the shape of a host: an IP address, or a
// DNS-style name (letters, digits, dots and hyphens, each label non-empty,
// no spaces or other characters). It does NOT resolve anything.
func validHost(s string) bool {
	if s == "" {
		return false
	}
	if net.ParseIP(s) != nil {
		return true
	}
	if len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) == 0 {
		return false
	}
	for _, label := range labels {
		if !hostLabelRe.MatchString(label) {
			return false
		}
	}
	return true
}

// parseAddress pulls a host and optional port out of a connection string
// without ever exposing the string itself. It handles scheme URLs
// (scheme://[user[:pass]@]host[:port]/...), libpq-style keyword strings
// (host=... port=...), and bare host or host:port. Only a value shaped like
// a host or an IP is returned as the host; anything else yields an empty
// host, so a present-but-unparsable target is later judged undecidable,
// never local. Credentials embedded in the value are discarded, never read.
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
		h := u.Hostname()
		if !validHost(h) {
			h = ""
		}
		if ps := u.Port(); ps != "" {
			if p, ok := scalarToUint32(ps); ok {
				port, portOK = p, true
			}
		}
		return h, port, portOK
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
				if host == "" && validHost(val) {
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
		if validHost(h) {
			host = h
		}
		if p, ok := scalarToUint32(portStr); ok {
			port, portOK = p, true
		}
		return host, port, portOK
	}

	if validHost(v) {
		return v, 0, false
	}
	return "", 0, false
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

// addressParamPaths walks a probe's parameter schema recursively and returns
// the dotted paths of leaf parameters that name a connection address: either
// the key is recognised by spec.IsConnectTargetKey, or the schema marks the
// parameter Destination (an address under an unusual name). Unlike
// spec.DestinationPaths, it does not exclude Secret parameters: a secret URI
// (e.g. MongoDB's) is still a connect target and must count towards target
// coverage. Only key names and the Destination flag are inspected here; the
// raw values are never read (parsing happens later via parseAddress). The
// listen/socket exclusion is left to the caller.
func addressParamPaths(params []spec.ParamSpec) []string {
	var paths []string
	var walk func(prefix string, params []spec.ParamSpec)
	walk = func(prefix string, params []spec.ParamSpec) {
		for _, p := range params {
			leaf := p.Kind != spec.KindBlock && p.Kind != spec.KindBlockList
			if leaf && (spec.IsConnectTargetKey(p.Key) || p.Destination) {
				paths = append(paths, prefix+p.Key)
			}
			walk(prefix+p.Key+".", p.Fields)
		}
	}
	walk("", params)
	return paths
}
