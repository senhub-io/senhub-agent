package app

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	"senhub-agent.go/internal/agent/cliArgs"
)

// Defaults of the generated HTTP strategy fragment, mirrored from the
// configuration generator so the pre-flight probe tests the address the
// agent will actually bind.
const (
	defaultHTTPPort        = 8080
	defaultHTTPBindAddress = "127.0.0.1"
)

// openHTTPPort opens the address the HTTP output listens on, with the same
// call, and releases it. The bind is not enough on Windows; see
// checkHTTPPortFree.
func openHTTPPort(bindAddress string, port int) error {
	addr := net.JoinHostPort(bindAddress, strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("port %d is not available on %s (%w); choose another with --http-port", port, bindAddress, err)
	}
	return ln.Close()
}

func installPortWarning(args *cliArgs.ParsedArgs, configPath string, check func(string, int) error) string {
	bindAddress, port := defaultHTTPBindAddress, args.HttpPort
	if port == 0 {
		port = defaultHTTPPort
	}
	if args.EnableHttps {
		bindAddress, port = "0.0.0.0", args.HttpsPort
	}
	if portErr := check(bindAddress, port); portErr != nil {
		return takenPortWarning(portErr, bindAddress, port, configPath)
	}
	return ""
}

// takenPortWarning describes how to recover from an occupied HTTP port.
// The --http-port advice is dropped because the install writes the configuration
// and a later install never rewrites an installed configuration.
func takenPortWarning(portErr error, bindAddress string, port int, configPath string) string {
	cause := errors.Unwrap(portErr)
	if cause == nil {
		cause = portErr
	}
	fragmentPath := filepath.Join(filepath.Dir(configPath), "strategies.d", "00-http.yaml")
	return fmt.Sprintf("Warning: port %d is not available on %s (%v). The agent will not start while it is taken: free the port, or change it in %s once this install has finished, then start the service.", port, bindAddress, cause, fragmentPath)
}
