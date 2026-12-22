package configuration

import (
	"bytes"
	"os"
	"path/filepath"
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
