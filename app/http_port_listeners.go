package app

import (
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"

	gnet "github.com/shirou/gopsutil/v3/net"
)

// checkHTTPPortFree keeps the installer pre-flight check: a taken port would
// otherwise produce an install that exits 0, a service that runs, and an
// interface that never answers, with the only trace being one line in the log.
func checkHTTPPortFree(bindAddress string, port int) error {
	return portCheckFor(runtime.GOOS, openHTTPPort, listTCPConnections, os.Stderr)(bindAddress, port)
}

func portCheckFor(goos string, bind func(string, int) error, list func() ([]gnet.ConnectionStat, error), notes io.Writer) func(string, int) error {
	if goos != "windows" {
		return bind
	}

	// Windows lets a program bind 127.0.0.1 on a port another program of the
	// same user already holds on 0.0.0.0, even with SO_EXCLUSIVEADDRUSE, so
	// the bind alone does not see it.
	return func(bindAddress string, port int) error {
		return checkPortWithListeners(bindAddress, port, bind, list, notes)
	}
}

func listTCPConnections() ([]gnet.ConnectionStat, error) {
	return gnet.Connections("tcp")
}

func checkPortWithListeners(bindAddress string, port int, bind func(string, int) error, list func() ([]gnet.ConnectionStat, error), notes io.Writer) error {
	if err := bind(bindAddress, port); err != nil {
		return err
	}

	connections, err := list()
	// The library returns an empty list instead of an error when it cannot read the table.
	if err != nil || len(connections) == 0 {
		cause := "empty list"
		if err != nil {
			cause = err.Error()
		}
		fmt.Fprintf(notes, "Note: the TCP listeners could not be read (%s); port %d was only checked by opening it.\n", cause, port)
		return nil
	}

	for _, connection := range connections {
		if connection.Status != "LISTEN" || int(connection.Laddr.Port) != port || !listenerCovers(connection.Laddr.IP, bindAddress) {
			continue
		}
		return fmt.Errorf(
			"port %d is not available on %s (%w); choose another with --http-port",
			port,
			bindAddress,
			fmt.Errorf("another program listens on %s", net.JoinHostPort(connection.Laddr.IP, strconv.Itoa(port))),
		)
	}

	return nil
}

func listenerCovers(listener, bindAddress string) bool {
	bindIP := net.ParseIP(bindAddress)
	if bindIP == nil {
		return false
	}

	if listener == "" {
		return true
	}

	listenerIP := net.ParseIP(listener)
	if listenerIP == nil {
		return false
	}
	if listenerIP.IsUnspecified() {
		return true
	}
	if bindIP.IsUnspecified() {
		return true
	}

	return listenerIP.Equal(bindIP)
}
