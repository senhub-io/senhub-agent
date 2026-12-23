package app

import (
	"fmt"
	"io"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/cliexit"
)

func configuredHTTPPort(configPath string) (int, error) {
	absolutePath, err := cliArgs.GetAbsoluteConfigPath(configPath)
	if err != nil {
		return 0, fmt.Errorf("resolve configuration path: %w", err)
	}

	// Unlike resolveHTTPStrategyEndpoint, this never falls back to the default
	// when the configuration cannot be read, because the installer shows the result.
	cfg, err := configuration.LoadFromDisk(absolutePath, nil)
	if err != nil {
		return 0, fmt.Errorf("load configuration: %w", err)
	}

	for _, storage := range cfg.Storage {
		if storage.Name != "http" {
			continue
		}

		value, ok := storage.Params["port"]
		if !ok || value == nil {
			return defaultHTTPPort, nil
		}

		port, ok := value.(int)
		if !ok || port < 1 || port > 65535 {
			return 0, fmt.Errorf("http port must be an integer between 1 and 65535, got %T(%v)", value, value)
		}
		return port, nil
	}

	return 0, fmt.Errorf("configuration has no http storage")
}

func runConfigRecordHTTPPort(argv []string, out io.Writer, record func(port int) error) int {
	fail := func(err error) int {
		return reportFailure("config.record-http-port", false, out, fmt.Errorf("config record-http-port: %w", err))
	}

	configPath, err := parseConfigPathArgs(argv)
	if err != nil {
		return fail(err)
	}

	port, err := configuredHTTPPort(configPath)
	if err != nil {
		return fail(err)
	}

	if err := record(port); err != nil {
		return fail(fmt.Errorf("record HTTP port: %w", err))
	}

	fmt.Fprintf(out, "HTTP port in the configuration: %d\n", port)
	return cliexit.OK
}
