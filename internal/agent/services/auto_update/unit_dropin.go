package auto_update

import (
	"fmt"
	"strings"
)

const (
	UnitDropInName       = "10-senhub-agent.conf"
	DefaultUnitDropInDir = "/etc/systemd/system/senhub-agent.service.d"
)

// UnitDropIn returns the systemd drop-in this version of the agent needs.
func UnitDropIn() string {
	return `# Written by senhub-agent update-apply; do not edit.
# An administrator's file in this directory that sorts later overrides it.
[Service]
CapabilityBoundingSet=CAP_NET_RAW
AmbientCapabilities=CAP_NET_RAW
`
}

const maxUnitDropInSize = 4096

var allowedCapabilities = map[string]bool{
	"CAP_NET_RAW":          true,
	"CAP_NET_BIND_SERVICE": true,
}

var allowedDirectives = []string{"CapabilityBoundingSet=", "AmbientCapabilities="}

// ValidateUnitDropIn accepts only the capabilities the update path may
// grant, whatever the binary it just installed asks for.
func ValidateUnitDropIn(b []byte) error {
	if len(b) > maxUnitDropInSize {
		return fmt.Errorf("unit drop-in exceeds %d bytes: %d", maxUnitDropInSize, len(b))
	}
	serviceSeen := false
	for line := range strings.Lines(string(b)) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		// systemd joins a line ending in a backslash with the next one,
		// which this line-by-line check would not see.
		if strings.HasSuffix(line, "\\") {
			return fmt.Errorf("unit drop-in: line continuation in %q", line)
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if line == "[Service]" {
			if serviceSeen {
				return fmt.Errorf("unit drop-in: duplicate [Service] section")
			}
			serviceSeen = true
			continue
		}
		if !serviceSeen {
			return fmt.Errorf("unit drop-in: directive %q before [Service]", line)
		}
		matched := false
		for _, prefix := range allowedDirectives {
			if strings.HasPrefix(line, prefix) {
				matched = true
				value := strings.TrimPrefix(line, prefix)
				if value == "" {
					return fmt.Errorf("unit drop-in: empty value for %q", strings.TrimSuffix(prefix, "="))
				}
				for name := range strings.FieldsSeq(value) {
					if !allowedCapabilities[name] {
						return fmt.Errorf("unit drop-in: capability %q is not allowed", name)
					}
				}
				break
			}
		}
		if !matched {
			return fmt.Errorf("unit drop-in: line %q is not allowed", line)
		}
	}
	if !serviceSeen {
		return fmt.Errorf("unit drop-in: missing [Service] section")
	}
	return nil
}
