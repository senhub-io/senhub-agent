package discover

import (
	"net"
	"os"

	"senhub-agent.go/internal/agent/services/common"
)

// CurrentLocalHost gathers this machine's identity without any DNS lookup:
// os.Hostname, the operator host.name override if one is set, and the IPs of
// the local interfaces (net.InterfaceAddrs). Errors are treated as "unknown",
// never fatal: a missing piece only makes Locate more conservative.
func CurrentLocalHost() LocalHost {
	hostname, _ := os.Hostname() // an error just yields ""; Locate stays conservative

	var ips []string
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, addr := range addrs {
			switch a := addr.(type) {
			case *net.IPNet:
				ips = append(ips, a.IP.String())
			case *net.IPAddr:
				ips = append(ips, a.IP.String())
			}
		}
	}

	return NewLocalHost(hostname, common.HostNameOverride(), ips)
}
