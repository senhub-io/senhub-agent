package app

import (
	"errors"
	"fmt"
	"io"
	"runtime"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/cliexit"
)

type chooseHTTPPortEnv struct {
	checkDefaultPort func(string, int) error
	checkPort        func(string, int) error
	agentAnswers     func(configPath string) bool
}

func defaultChooseHTTPPortEnv() chooseHTTPPortEnv {
	return chooseHTTPPortEnv{
		checkDefaultPort: checkDefaultHTTPPortFree,
		checkPort:        checkHTTPPortFree,
		agentAnswers: func(configPath string) bool {
			return daemonAnswered(collectDoctorStatus(configPath))
		},
	}
}

// runConfigChooseHTTPPort replaces only the default port;
// any other port is somebody's choice.
// With --check, it only reports whether the port is usable and writes nothing.
func runConfigChooseHTTPPort(argv []string, out io.Writer, env chooseHTTPPortEnv) int {
	fail := func(err error) int {
		return reportFailure("config.choose-http-port", false, out, fmt.Errorf("config choose-http-port: %w", err))
	}

	checkOnly := false
	args := make([]string, 0, len(argv))
	for _, arg := range argv {
		if arg == "--check" {
			checkOnly = true
			continue
		}
		args = append(args, arg)
	}

	configPath, err := parseConfigPathArgs(args)
	if err != nil {
		return fail(err)
	}

	configPath, err = cliArgs.GetAbsoluteConfigPath(configPath)
	if err != nil {
		return fail(fmt.Errorf("cannot resolve the configuration path: %w", err))
	}
	config, err := configuration.LoadFromDisk(configPath, nil)
	if err != nil {
		return fail(fmt.Errorf("cannot load the configuration: %w", err))
	}

	var httpParams map[string]interface{}
	foundHTTP := false
	for _, storage := range config.Storage {
		if storage.Name == "http" {
			httpParams = storage.Params
			foundHTTP = true
			break
		}
	}
	if !foundHTTP {
		return fail(errors.New("no http output is configured"))
	}

	port := defaultHTTPPort
	if raw, ok := httpParams["port"]; ok && raw != nil {
		value, ok := raw.(int)
		if !ok {
			return fail(errors.New("the http output port is not an integer"))
		}
		port = value
	}

	bind := defaultHTTPBindAddress
	if raw, ok := httpParams["bind_address"]; ok && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return fail(errors.New("the http output bind_address is not a string"))
		}
		if value != "" {
			bind = value
		}
	}

	if port != defaultHTTPPort {
		if err := env.checkPort(bind, port); err == nil || env.agentAnswers(configPath) {
			fmt.Fprintf(out, "The HTTP port is %d, not the default %d: left as it is.\n", port, defaultHTTPPort)
			return cliexit.Unchanged
		}
		return fail(fmt.Errorf("port %d is taken, and it is not the default %d, so it is left as it is; free it, or change it with 'senhub-agent config set http.port PORT', then restart the service", port, defaultHTTPPort))
	}

	if env.agentAnswers(configPath) {
		fmt.Fprintf(out, "Port %d is served by this agent: nothing to change.\n", defaultHTTPPort)
		return cliexit.Unchanged
	}

	if checkOnly {
		if err := env.checkDefaultPort(bind, port); err != nil {
			return fail(fmt.Errorf("port %d is taken on %s, and the agent does not start until it is free; free it, or change it with 'senhub-agent config set http.port PORT', then restart the service", port, bind))
		}
		fmt.Fprintf(out, "Port %d is free on %s: nothing to change.\n", port, bind)
		return cliexit.Unchanged
	}

	chosenPort, err := chooseDefaultHTTPPort(bind, env.checkDefaultPort)
	if err != nil {
		return fail(fmt.Errorf("no free port from %d to %d on %s; free one of them, or set another with 'senhub-agent config set http.port PORT', then restart the service", defaultHTTPPort, lastDefaultHTTPPort, bind))
	}
	if chosenPort == defaultHTTPPort {
		fmt.Fprintf(out, "Port %d is free on %s: nothing to change.\n", defaultHTTPPort, bind)
		return cliexit.Unchanged
	}

	replacedPath, err := configuration.ReplaceDefaultHTTPPort(configPath, defaultHTTPPort, chosenPort)
	if err != nil {
		return fail(fmt.Errorf("cannot update the configuration: %w", err))
	}
	fmt.Fprintf(out, "Port %d was not available on %s: the agent uses port %d instead.\n", defaultHTTPPort, bind, chosenPort)
	fmt.Fprintf(out, "It is set in %s; change it there or with 'senhub-agent config set http.port PORT'.\n", replacedPath)
	fmt.Fprintf(out, "Restart the service to apply it: %s\n", restartServiceCommand(runtime.GOOS))
	return cliexit.OK
}

func restartServiceCommand(goos string) string {
	if goos == "windows" {
		return "Restart-Service senhub-agent"
	}
	return "sudo systemctl restart senhub-agent"
}
