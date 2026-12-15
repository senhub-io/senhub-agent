// Package capability reads and narrows the agent's Linux capability sets.
package capability

import (
	"os"

	"senhub-agent.go/internal/ebpfhelper"
)

// NetRaw is the number of CAP_NET_RAW, which raw ICMP sockets need.
const NetRaw = 13

var readStatus = func() (string, error) {
	b, err := os.ReadFile("/proc/self/status")
	return string(b), err
}

func hasBit(mask uint64, bit uint) bool {
	return mask&(1<<bit) != 0
}

// HasEffective reports whether capability bit is in the process's effective
// set. It is false wherever /proc/self/status cannot be read, which covers
// every platform other than Linux.
func HasEffective(bit uint) bool {
	status, err := readStatus()
	if err != nil {
		return false
	}
	mask, err := ebpfhelper.ParseCapEff(status)
	if err != nil {
		return false
	}
	return hasBit(mask, bit)
}
