package app

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
)

// consoleArgs holds what `agent console` accepts.
type consoleArgs struct {
	configPath string
	print      bool
	// handoff is the file an elevated relaunch writes the address to,
	// so the process that asked for it can open the browser with the
	// user's own rights instead of from an elevated context.
	handoff string
}

func parseConsoleArgs(argv []string) (consoleArgs, error) {
	var out consoleArgs
	for i := 0; i < len(argv); i++ {
		switch argv[i] {
		case "--print":
			out.print = true
		case "--config-path", "--handoff":
			if i+1 >= len(argv) {
				return out, fmt.Errorf("flag %q needs a value", argv[i])
			}
			if argv[i] == "--config-path" {
				out.configPath = argv[i+1]
			} else {
				out.handoff = argv[i+1]
			}
			i++
		default:
			return out, fmt.Errorf("unknown flag %q", argv[i])
		}
	}
	return out, nil
}

// consoleURL resolves the address of the built-in web console from the
// configuration on disk. The agent key is part of the address and is
// sealed on a modern install, so this needs the rights of the service
// account or an administrator.
func consoleURL(configPath string) (string, error) {
	// The console answers the ADMINISTRATION key, not the agent key: the
	// second is what a monitoring tool is given to read this agent, and
	// it opens the metrics and nothing else. An installation from before
	// the two were told apart is given a key on its first start
	// (EnsureAdminKey), so this is empty only when the agent has not
	// started since the upgrade, or when an operator removed it.
	key, err := extractAdminKeyFromConfig(configPath)
	if err != nil {
		return "", fmt.Errorf("reading the administration key from %s: %w", configPath, err)
	}
	if key == "" {
		return "", fmt.Errorf("no administration key in %s: restart the agent service once so it generates one, or set admin_key on the http output", configPath)
	}
	url := buildDashboardURL(configPath, key)
	if url == "" {
		return "", fmt.Errorf("no administration key in %s", configPath)
	}
	return url, nil
}

// waitForEndpoint gives a freshly started service the time to bind
// before a browser is pointed at it. The MSI opens the console right
// after the service start; without this the first page is an error.
func waitForEndpoint(configPath string, timeout time.Duration) bool {
	_, port := resolveHTTPStrategyEndpoint(configPath)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			_ = conn.Close()
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// runConsole implements `agent console`: print the console address, or
// open it in the default browser.
func runConsole(argv []string) {
	opts, err := parseConsoleArgs(argv)
	if err != nil {
		fatalf("console: %v", err)
	}
	configPath := opts.configPath
	if resolved, err := cliArgs.GetAbsoluteConfigPath(configPath); err == nil {
		configPath = resolved
	}

	url, err := consoleURL(configPath)
	if err != nil {
		if opts.handoff != "" || !canRelaunchElevated() {
			fatalf("console: %v", err)
		}
		// The key is readable by administrators only; ask once, then
		// come back with the address and open it as the user.
		url, err = elevatedConsoleURL(configPath)
		if err != nil {
			fatalf("console: %v", err)
		}
	}

	if opts.handoff != "" {
		if err := os.WriteFile(opts.handoff, []byte(url), 0o600); err != nil {
			fatalf("console: writing the address for the caller: %v", err)
		}
		return
	}

	fmt.Println(url)
	if opts.print {
		warnIfConsoleNotServed(url)
		return
	}
	if !waitForEndpoint(configPath, 15*time.Second) {
		fmt.Fprintln(os.Stderr, "Warning: the agent does not answer on this address yet; check the service with: senhub-agent status")
	} else {
		warnIfConsoleNotServed(url)
	}
	if err := openBrowser(url); err != nil {
		fatalf("console: opening the browser: %v", err)
	}
}

var errNoElevation = errors.New("the administration key is readable by administrators only; run this command as root or administrator")

// consoleNotServed reports whether a running agent answers 404 on the
// console address: it is up, but started before the administration key
// existed and never registered the console routes. An agent that does not
// answer at all is not this case.
func consoleNotServed(url string) bool {
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			// The probe talks to the local agent, whose certificate is
			// commonly self-signed; only the status code is read.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- local agent, self-signed certificate, only the status code is read and the request carries a placeholder key, never the administration key
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	// The certificate is not verified, so the administration key never
	// goes out: an unregistered route answers 404 whatever the key, and a
	// registered one refuses a placeholder without a 404.
	resp, err := client.Get(withPlaceholderKey(url))
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusNotFound
}

func warnIfConsoleNotServed(url string) {
	if consoleNotServed(url) {
		fmt.Fprintln(os.Stderr, "Warning: the running agent does not serve the console yet. It started before its administration key existed: restart the agent service once.")
	}
}

// withPlaceholderKey replaces the administration key in a console address
// (/web/<key>/...) with a placeholder.
func withPlaceholderKey(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil {
		return raw
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 3)
	if len(parts) >= 2 && parts[0] == "web" {
		parts[1] = "probe"
		u.Path = "/" + strings.Join(parts, "/")
	}
	return u.String()
}
