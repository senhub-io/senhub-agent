package app

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"senhub-agent.go/internal/cliexit"
)

const chooseHTTPPortTestAgentYAML = "config_version: 3\nagent:\n  key: \"11111111-2222-4333-8444-555555555555\"\n"

const chooseHTTPPortTestHTTPYAML = "http:\n  port: 8080\n  bind_address: \"127.0.0.1\"\n"

type chooseHTTPPortTestConfig struct {
	agentPath string
	httpPath  string
	agent     []byte
	http      []byte
}

func newChooseHTTPPortTestConfig(t *testing.T, httpYAML string) chooseHTTPPortTestConfig {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "strategies.d"), 0o750); err != nil {
		t.Fatal(err)
	}

	config := chooseHTTPPortTestConfig{
		agentPath: filepath.Join(dir, "agent.yaml"),
		httpPath:  filepath.Join(dir, "strategies.d", "00-http.yaml"),
	}
	if err := os.WriteFile(config.agentPath, []byte(chooseHTTPPortTestAgentYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.httpPath, []byte(httpYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	config.agent, config.http = config.read(t)
	return config
}

func (c chooseHTTPPortTestConfig) read(t *testing.T) ([]byte, []byte) {
	t.Helper()
	agent, err := os.ReadFile(c.agentPath)
	if err != nil {
		t.Fatal(err)
	}
	httpConfig, err := os.ReadFile(c.httpPath)
	if err != nil {
		t.Fatal(err)
	}
	return agent, httpConfig
}

func (c chooseHTTPPortTestConfig) assertUnchanged(t *testing.T) {
	t.Helper()
	agent, httpConfig := c.read(t)
	if !bytes.Equal(agent, c.agent) {
		t.Errorf("agent.yaml changed:\n%s", agent)
	}
	if !bytes.Equal(httpConfig, c.http) {
		t.Errorf("00-http.yaml changed:\n%s", httpConfig)
	}
}

func (c chooseHTTPPortTestConfig) assertOnlyPortReplaced(t *testing.T) {
	t.Helper()
	agent, httpConfig := c.read(t)
	if !bytes.Equal(agent, c.agent) {
		t.Errorf("agent.yaml changed:\n%s", agent)
	}
	wantHTTP := bytes.Replace(
		c.http,
		[]byte("  port: 8080\n"),
		[]byte("  port: 8081\n  # Port 8080 was not available at installation: 8081 was chosen instead.\n"),
		1,
	)
	if bytes.Equal(wantHTTP, c.http) {
		t.Fatal("test fragment does not contain the default port")
	}
	if !bytes.Equal(httpConfig, wantHTTP) {
		t.Errorf("unexpected replacement:\n got: %s\nwant: %s", httpConfig, wantHTTP)
	}
}

func fakeChooseHTTPPortEnv(taken map[int]bool, answers bool) chooseHTTPPortEnv {
	check := func(_ string, port int) error {
		if taken[port] {
			return fmt.Errorf("port %d is taken", port)
		}
		return nil
	}
	return chooseHTTPPortEnv{
		checkPort:        check,
		checkDefaultPort: check,
		agentAnswers: func(string) bool {
			return answers
		},
	}
}

func TestRestartServiceCommand(t *testing.T) {
	if got, want := restartServiceCommand("windows"), "Restart-Service senhub-agent"; got != want {
		t.Errorf("restartServiceCommand(windows) = %q, want %q", got, want)
	}
	if got, want := restartServiceCommand("linux"), "sudo systemctl restart senhub-agent"; got != want {
		t.Errorf("restartServiceCommand(linux) = %q, want %q", got, want)
	}
}

func invokeChooseHTTPPort(configPath string, env chooseHTTPPortEnv) (int, string) {
	var out strings.Builder
	code := runConfigChooseHTTPPort([]string{"--config-path", configPath}, &out, env)
	return code, out.String()
}

func TestRunConfigChooseHTTPPort(t *testing.T) {
	t.Run("parse error precedes availability check", func(t *testing.T) {
		config := newChooseHTTPPortTestConfig(t, chooseHTTPPortTestHTTPYAML)
		var out strings.Builder
		code := runConfigChooseHTTPPort([]string{"--unknown"}, &out, fakeChooseHTTPPortEnv(nil, false))
		if code != cliexit.Failure {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
		}
		config.assertUnchanged(t)
	})

	t.Run("load error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.yaml")
		code, _ := invokeChooseHTTPPort(missing, fakeChooseHTTPPortEnv(nil, false))
		if code != cliexit.Failure {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
		}
	})

	t.Run("no http output", func(t *testing.T) {
		config := newChooseHTTPPortTestConfig(t, "nagios:\n  config_file: x\n")
		code, _ := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(nil, false))
		if code != cliexit.Failure {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
		}
		config.assertUnchanged(t)
	})

	t.Run("non-default port is free", func(t *testing.T) {
		fragment := strings.Replace(chooseHTTPPortTestHTTPYAML, "port: 8080", "port: 9080", 1)
		config := newChooseHTTPPortTestConfig(t, fragment)
		code, out := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(nil, false))
		if code != cliexit.Unchanged {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Unchanged)
		}
		want := "The HTTP port is 9080, not the default 8080: left as it is.\n"
		if out != want {
			t.Fatalf("output = %q, want %q", out, want)
		}
		config.assertUnchanged(t)
	})

	t.Run("taken non-default port is answered by this agent", func(t *testing.T) {
		fragment := strings.Replace(chooseHTTPPortTestHTTPYAML, "port: 8080", "port: 9080", 1)
		config := newChooseHTTPPortTestConfig(t, fragment)
		code, out := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(map[int]bool{9080: true}, true))
		if code != cliexit.Unchanged {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Unchanged)
		}
		want := "The HTTP port is 9080, not the default 8080: left as it is.\n"
		if out != want {
			t.Fatalf("output = %q, want %q", out, want)
		}
		config.assertUnchanged(t)
	})

	t.Run("taken non-default port is not changed", func(t *testing.T) {
		fragment := strings.Replace(chooseHTTPPortTestHTTPYAML, "port: 8080", "port: 9080", 1)
		config := newChooseHTTPPortTestConfig(t, fragment)
		code, _ := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(map[int]bool{9080: true}, false))
		if code != cliexit.Failure {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
		}
		config.assertUnchanged(t)
	})

	t.Run("default port is served by this agent", func(t *testing.T) {
		config := newChooseHTTPPortTestConfig(t, chooseHTTPPortTestHTTPYAML)
		code, out := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(map[int]bool{8080: true}, true))
		if code != cliexit.Unchanged {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Unchanged)
		}
		want := "Port 8080 is served by this agent: nothing to change.\n"
		if out != want {
			t.Fatalf("output = %q, want %q", out, want)
		}
		config.assertUnchanged(t)
	})

	t.Run("no free port", func(t *testing.T) {
		config := newChooseHTTPPortTestConfig(t, chooseHTTPPortTestHTTPYAML)
		taken := make(map[int]bool)
		for port := 8080; port <= 8089; port++ {
			taken[port] = true
		}
		code, _ := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(taken, false))
		if code != cliexit.Failure {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
		}
		config.assertUnchanged(t)
	})

	t.Run("absent default port is free", func(t *testing.T) {
		fragment := "http:\n  bind_address: \"127.0.0.1\"\n"
		config := newChooseHTTPPortTestConfig(t, fragment)
		code, out := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(nil, false))
		if code != cliexit.Unchanged {
			t.Fatalf("exit code = %d, want %d", code, cliexit.Unchanged)
		}
		want := "Port 8080 is free on 127.0.0.1: nothing to change.\n"
		if out != want {
			t.Fatalf("output = %q, want %q", out, want)
		}
		config.assertUnchanged(t)
	})

	t.Run("replacement and second runs", func(t *testing.T) {
		config := newChooseHTTPPortTestConfig(t, chooseHTTPPortTestHTTPYAML)
		code, out := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(map[int]bool{8080: true}, false))
		if code != cliexit.OK {
			t.Fatalf("exit code = %d, want %d", code, cliexit.OK)
		}
		want := "Port 8080 was not available on 127.0.0.1: the agent uses port 8081 instead.\n" +
			"It is set in " + config.httpPath + "; change it there or with 'senhub-agent config set http.port PORT'.\n" +
			"Restart the service to apply it: " + restartServiceCommand(runtime.GOOS) + "\n"
		if out != want {
			t.Fatalf("output = %q, want %q", out, want)
		}
		config.assertOnlyPortReplaced(t)

		afterAgent, afterHTTP := config.read(t)
		afterReplacement := chooseHTTPPortTestConfig{
			agentPath: config.agentPath,
			httpPath:  config.httpPath,
			agent:     afterAgent,
			http:      afterHTTP,
		}

		t.Run("8081 free", func(t *testing.T) {
			code, _ := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(nil, false))
			if code != cliexit.Unchanged {
				t.Fatalf("exit code = %d, want %d", code, cliexit.Unchanged)
			}
			afterReplacement.assertUnchanged(t)
		})

		t.Run("8081 taken", func(t *testing.T) {
			code, _ := invokeChooseHTTPPort(config.agentPath, fakeChooseHTTPPortEnv(map[int]bool{8081: true}, false))
			if code != cliexit.Failure {
				t.Fatalf("exit code = %d, want %d", code, cliexit.Failure)
			}
			afterReplacement.assertUnchanged(t)
		})
	})
}

func TestRunConfigChooseHTTPPortCheckWritesNothing(t *testing.T) {
	tests := []struct {
		name    string
		taken   bool
		answers bool
		want    int
	}{
		{
			name:  "port taken",
			taken: true,
			want:  cliexit.Failure,
		},
		{
			name: "port free",
			want: cliexit.Unchanged,
		},
		{
			name:    "port served by this agent",
			taken:   true,
			answers: true,
			want:    cliexit.Unchanged,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := newChooseHTTPPortTestConfig(t, chooseHTTPPortTestHTTPYAML)
			env := fakeChooseHTTPPortEnv(map[int]bool{defaultHTTPPort: tt.taken}, tt.answers)
			var out strings.Builder

			got := runConfigChooseHTTPPort([]string{"--check", "--config-path", config.agentPath}, &out, env)
			if got != tt.want {
				t.Fatalf("runConfigChooseHTTPPort() = %d, want %d; output: %s", got, tt.want, out.String())
			}
			config.assertUnchanged(t)
		})
	}
}
