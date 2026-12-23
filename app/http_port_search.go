package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"senhub-agent.go/internal/agent/cliArgs"
)

const lastDefaultHTTPPort = 8089

// chooseDefaultHTTPPort limits automatic port selection to the default range.
func chooseDefaultHTTPPort(bindAddress string, check func(string, int) error) (int, error) {
	var firstErr error
	for port := defaultHTTPPort; port <= lastDefaultHTTPPort; port++ {
		if err := check(bindAddress, port); err != nil {
			if port == defaultHTTPPort {
				firstErr = err
			}
			continue
		}
		return port, nil
	}

	cause := firstErr
	if unwrapped := errors.Unwrap(firstErr); unwrapped != nil {
		cause = unwrapped
	}
	return 0, fmt.Errorf("no free port from %d to %d on %s (%w); free one of them, or choose another with --http-port", defaultHTTPPort, lastDefaultHTTPPort, bindAddress, cause)
}

// searchesDefaultHTTPPort keeps Windows on its existing no-search behaviour.
func searchesDefaultHTTPPort() bool {
	return runtime.GOOS != "windows"
}

// chooseInstallHTTPPort selects a fallback only for an unconfigured first installation.
func chooseInstallHTTPPort(args *cliArgs.ParsedArgs, configPath string, check func(string, int) error) error {
	if args.HttpPort != 0 || args.EnableHttps {
		return nil
	}
	if _, err := os.Stat(configPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil
	}

	port, err := chooseDefaultHTTPPort(defaultHTTPBindAddress, check)
	if err != nil {
		return err
	}
	if port != defaultHTTPPort {
		args.HttpPort = port
		args.HttpPortInsteadOf = defaultHTTPPort
	}
	return nil
}

// replacedPortNotice explains where the automatically selected port was recorded.
func replacedPortNotice(insteadOf, port int, bindAddress, configPath string) string {
	path := filepath.Join(filepath.Dir(configPath), "strategies.d", "00-http.yaml")
	return fmt.Sprintf("Port %d was not available on %s: the agent uses port %d instead, set in %s.", insteadOf, bindAddress, port, path)
}
