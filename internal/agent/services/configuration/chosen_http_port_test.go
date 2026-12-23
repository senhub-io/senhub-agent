package configuration

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/logger"
)

func TestChosenHTTPPortNoteAndRead(t *testing.T) {
	note := chosenHTTPPortNote(8080, 8083)
	want := "  # Port 8080 was not available at installation: 8083 was chosen instead."
	if note != want {
		t.Fatalf("chosenHTTPPortNote() = %q, want %q", note, want)
	}

	fragment := []byte("http:\n  port: 8083\n" + note + "\n")
	insteadOf, port, ok := readChosenHTTPPort(fragment)
	if !ok {
		t.Fatal("readChosenHTTPPort() did not recognise the note")
	}
	if insteadOf != 8080 || port != 8083 {
		t.Fatalf("readChosenHTTPPort() = (%d, %d), want (8080, 8083)", insteadOf, port)
	}
}

func TestReadChosenHTTPPortWithoutComment(t *testing.T) {
	if _, _, ok := readChosenHTTPPort([]byte("http:\n  port: 8083\n")); ok {
		t.Fatal("readChosenHTTPPort() recognised a fragment without the comment")
	}
}

func TestCreateDefaultConfiguration_ChosenHTTPPort(t *testing.T) {
	args := &cliArgs.ParsedArgs{
		ConfigPath:        filepath.Join(t.TempDir(), "agent.yaml"),
		HttpPort:          8083,
		HttpPortInsteadOf: 8080,
	}
	lc := NewLocalConfiguration(args, createTestLocalLogger())
	out := lc.generateHTTPStrategyFragment("key")

	portAndNote := "  port: 8083\n" + chosenHTTPPortNote(8080, 8083) + "\n"
	if !strings.Contains(out, portAndNote) {
		t.Fatalf("generated fragment does not contain the port followed by the note:\n%s", out)
	}

	var parsed map[string]map[string]interface{}
	if err := yaml.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("generated fragment is not valid YAML: %v", err)
	}
	port, ok := parsed["http"]["port"].(int)
	if !ok || port != 8083 {
		t.Fatalf("parsed HTTP port = %#v, want 8083", parsed["http"]["port"])
	}

	if !installHTTPFragmentPattern().Match([]byte(out)) {
		t.Fatal("generated fragment is no longer recognised as written by the installer")
	}

	withoutNote := *args
	withoutNote.HttpPortInsteadOf = 0
	lc = NewLocalConfiguration(&withoutNote, createTestLocalLogger())
	out = lc.generateHTTPStrategyFragment("key")
	if strings.Contains(out, "was not available") {
		t.Fatalf("fragment contains an installation note without HttpPortInsteadOf:\n%s", out)
	}
}

func TestLogChosenHTTPPort(t *testing.T) {
	tempDir := t.TempDir()
	strategiesDir := filepath.Join(tempDir, "strategies.d")
	if err := os.MkdirAll(strategiesDir, 0750); err != nil {
		t.Fatal(err)
	}
	fragment := "http:\n  port: 8083\n" + chosenHTTPPortNote(8080, 8083) + "\n"
	if err := os.WriteFile(filepath.Join(strategiesDir, "00-http.yaml"), []byte(fragment), 0600); err != nil {
		t.Fatal(err)
	}

	args := &cliArgs.ParsedArgs{ConfigPath: filepath.Join(tempDir, "agent.yaml")}
	var buf bytes.Buffer
	zl := zerolog.New(&buf)
	baseLogger := (*logger.Logger)(&zl)
	lc := NewLocalConfiguration(args, baseLogger)
	lc.storeData(LocalConfigurationData{Storage: []StorageConfig{
		{Name: "http", Params: map[string]interface{}{"port": 8083}},
	}})

	lc.logChosenHTTPPort()
	const message = "The default HTTP port was not available at installation; the HTTP output uses another port"
	if !strings.Contains(buf.String(), message) {
		t.Fatalf("log does not contain %q: %s", message, buf.String())
	}
	if !strings.Contains(buf.String(), `"port":8083`) {
		t.Fatalf("log does not contain the chosen port: %s", buf.String())
	}

	buf.Reset()
	lc.storeData(LocalConfigurationData{Storage: []StorageConfig{
		{Name: "http", Params: map[string]interface{}{"port": 9000}},
	}})
	lc.logChosenHTTPPort()
	if buf.Len() != 0 {
		t.Fatalf("log was emitted after the operator changed the port: %s", buf.String())
	}
}

func TestReplaceDefaultHTTPPort(t *testing.T) {
	writeFile := func(t *testing.T, path, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatalf("create parent directory: %v", err)
		}
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	newConfig := func(t *testing.T) string {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, configPath, "{}\n", 0600)
		return configPath
	}

	t.Run("packaged HTTP strategy", func(t *testing.T) {
		const packaged = "# Default HTTP strategy\n\nhttp:\n  port: 8080\n  bind_address: \"127.0.0.1\"\n"
		configPath := newConfig(t)
		strategyPath := filepath.Join(filepath.Dir(configPath), "strategies.d", "http.yaml")
		writeFile(t, strategyPath, packaged, 0600)

		gotPath, err := ReplaceDefaultHTTPPort(configPath, 8080, 8082)
		if err != nil {
			t.Fatalf("ReplaceDefaultHTTPPort: %v", err)
		}
		if gotPath != strategyPath {
			t.Fatalf("returned path %q, want %q", gotPath, strategyPath)
		}

		got, err := os.ReadFile(strategyPath) // #nosec G304 - path is under the test directory
		if err != nil {
			t.Fatalf("read rewritten strategy: %v", err)
		}
		want := strings.Replace(packaged, "  port: 8080", "  port: 8082\n"+chosenHTTPPortNote(8080, 8082), 1)
		if !bytes.Equal(got, []byte(want)) {
			t.Fatalf("rewritten contents:\n%s\nwant:\n%s", got, want)
		}

		info, err := os.Stat(strategyPath)
		if err != nil {
			t.Fatalf("stat rewritten strategy: %v", err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatalf("mode is %04o, want 0600", info.Mode().Perm())
		}

		insteadOf, chosen, ok := readChosenHTTPPort(got)
		if !ok || insteadOf != 8080 || chosen != 8082 {
			t.Fatalf("readChosenHTTPPort returned (%d, %d, %t), want (8080, 8082, true)", insteadOf, chosen, ok)
		}
	})

	t.Run("environment port is unchanged", func(t *testing.T) {
		const original = "http:\n  port: ${env:HTTP_PORT}\n"
		configPath := newConfig(t)
		strategyPath := filepath.Join(filepath.Dir(configPath), "strategies.d", "http.yaml")
		writeFile(t, strategyPath, original, 0600)

		if _, err := ReplaceDefaultHTTPPort(configPath, 8080, 8082); err == nil {
			t.Fatal("ReplaceDefaultHTTPPort succeeded, want an error")
		}
		got, err := os.ReadFile(strategyPath) // #nosec G304 - path is under the test directory
		if err != nil {
			t.Fatalf("read strategy: %v", err)
		}
		if !bytes.Equal(got, []byte(original)) {
			t.Fatalf("file changed to:\n%s\nwant original:\n%s", got, original)
		}
	})

	t.Run("multiple HTTP outputs are unchanged", func(t *testing.T) {
		const original = "http:\n  port: 8080\n"
		configPath := newConfig(t)
		dir := filepath.Join(filepath.Dir(configPath), "strategies.d")
		first := filepath.Join(dir, "first.yaml")
		second := filepath.Join(dir, "second.yaml")
		writeFile(t, first, original, 0600)
		writeFile(t, second, original, 0600)

		_, err := ReplaceDefaultHTTPPort(configPath, 8080, 8082)
		if err == nil {
			t.Fatal("ReplaceDefaultHTTPPort succeeded, want an error")
		}
		for _, path := range []string{first, second} {
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name %s", err, path)
			}
			got, readErr := os.ReadFile(path) // #nosec G304 - path is under the test directory
			if readErr != nil {
				t.Fatalf("read %s: %v", path, readErr)
			}
			if !bytes.Equal(got, []byte(original)) {
				t.Errorf("%s changed to:\n%s", path, got)
			}
		}
	})

	t.Run("no HTTP output", func(t *testing.T) {
		configPath := newConfig(t)
		strategyPath := filepath.Join(filepath.Dir(configPath), "strategies.d", "other.yaml")
		writeFile(t, strategyPath, "other:\n  port: 8080\n", 0600)

		_, err := ReplaceDefaultHTTPPort(configPath, 8080, 8082)
		if err == nil || !strings.Contains(err.Error(), "no http output found under strategies.d/") {
			t.Fatalf("error is %v, want no http output error", err)
		}
	})
}
