package discover

import (
	"senhub-agent.go/internal/agent/probes"
	"senhub-agent.go/internal/agent/probes/spec"
)

// BuildCatalog converts compiled probe specifications into a Catalog. A probe
// type is listed with the default port(s) declared on its "port" parameter, and
// is marked as needing credentials when any of its parameters is secret or
// belongs to the credential ("auth") group.
func BuildCatalog(specs []probes.ProbeSpec) Catalog {
	entries := make([]CatalogEntry, 0, len(specs))
	for _, spec := range specs {
		if spec.Type == "" {
			continue
		}
		entries = append(entries, CatalogEntry{
			Type:             spec.Type,
			DefaultPorts:     defaultPorts(spec.Params),
			NeedsCredentials: needsCredentials(spec.Params),
		})
	}
	return NewCatalog(entries)
}

// CatalogFromRegistry builds the Catalog from the probe specs compiled into this
// binary.
func CatalogFromRegistry() Catalog {
	return BuildCatalog(probes.RegisteredProbeSpecs())
}

// defaultPorts returns the default port(s) declared by a probe's parameters.
// Priority is given to a "port" parameter with a numeric Default. If none
// exists, the port is extracted from the Default value of a connection-address
// parameter (e.g. a "uri" like "mongodb://localhost:27017"), so probes whose
// default port is embedded in their default address still appear in the
// catalog with a port. Returns nil when neither yields a usable port.
func defaultPorts(params []probes.ParamSpec) []uint32 {
	if port, ok := findPortParam(params); ok {
		return []uint32{port}
	}
	if port, ok := findAddressDefaultPort(params); ok {
		return []uint32{port}
	}
	return nil
}

// findPortParam recursively looks for the first parameter keyed "port" whose
// Default converts to a valid port number.
func findPortParam(params []probes.ParamSpec) (uint32, bool) {
	for _, p := range params {
		if p.Key == "port" {
			if port, ok := toUint32(p.Default); ok {
				return port, true
			}
		}
		if port, ok := findPortParam(p.Fields); ok {
			return port, true
		}
	}
	return 0, false
}

// findAddressDefaultPort recursively looks for the first connection-address
// parameter (excluding listen/socket keys) whose string Default contains a
// parseable port.
func findAddressDefaultPort(params []probes.ParamSpec) (uint32, bool) {
	for _, p := range params {
		if spec.IsConnectTargetKey(p.Key) && !isListenOrSocketKey(p.Key) {
			if s, isStr := p.Default.(string); isStr {
				if _, port, ok := parseAddress(s); ok {
					return port, true
				}
			}
		}
		if port, ok := findAddressDefaultPort(p.Fields); ok {
			return port, true
		}
	}
	return 0, false
}

// maxPort is the highest valid TCP port. Every value this helper converts is a
// port, so bounding to this range is both correct and a guard against an
// int -> uint32 overflow.
const maxPort = 65535

// toUint32 accepts the numeric representations a port default may plausibly
// carry after decoding or reflection, since nothing constrains the declared
// type, and keeps only values within the valid port range.
func toUint32(v interface{}) (uint32, bool) {
	switch n := v.(type) {
	case int:
		if n > 0 && n <= maxPort {
			return uint32(n), true
		}
	case int64:
		if n > 0 && n <= maxPort {
			return uint32(n), true
		}
	case float64:
		if n > 0 && n <= maxPort && n == float64(uint32(n)) {
			return uint32(n), true
		}
	}
	return 0, false
}

func needsCredentials(params []probes.ParamSpec) bool {
	for _, p := range params {
		if p.Secret || p.Group == "auth" {
			return true
		}
		if hasSecretField(p.Fields) {
			return true
		}
	}
	return false
}

func hasSecretField(fields []probes.ParamSpec) bool {
	for _, f := range fields {
		if f.Secret || hasSecretField(f.Fields) {
			return true
		}
	}
	return false
}
