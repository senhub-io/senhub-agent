package configuration

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// chosenHTTPPortNote documents a port change for otherwise silent installations.
func chosenHTTPPortNote(insteadOf, port int) string {
	return fmt.Sprintf("  # Port %d was not available at installation: %d was chosen instead.", insteadOf, port)
}

var chosenHTTPPortCommentPattern = regexp.MustCompile(`(?m)^[ \t]*# Port ([0-9]+) was not available at installation: ([0-9]+) was chosen instead\.[ \t]*$`)

// readChosenHTTPPort recovers the installation-time port choice from the fragment.
func readChosenHTTPPort(fragment []byte) (insteadOf, port int, ok bool) {
	match := chosenHTTPPortCommentPattern.FindSubmatch(fragment)
	if match == nil {
		return 0, 0, false
	}

	insteadOf, err := strconv.Atoi(string(match[1]))
	if err != nil {
		return 0, 0, false
	}
	port, err = strconv.Atoi(string(match[2]))
	if err != nil {
		return 0, 0, false
	}
	return insteadOf, port, true
}

// logChosenHTTPPort repeats the installation-time explanation unless the port was later changed.
func (lc *LocalConfiguration) logChosenHTTPPort() {
	path := filepath.Join(filepath.Dir(lc.configPath), "strategies.d", "00-http.yaml")
	fragment, err := os.ReadFile(path) // #nosec G304 - a fragment of the agent's own configuration
	if err != nil {
		return
	}

	insteadOf, port, ok := readChosenHTTPPort(fragment)
	if !ok {
		return
	}

	snapshot := lc.snapshot()
	if snapshot == nil {
		return
	}
	for _, storage := range snapshot.Storage {
		if storage.Name != "http" {
			continue
		}
		configuredPort, ok := storage.Params["port"].(int)
		if !ok || configuredPort != port {
			return
		}
		lc.logger.Info().
			Int("default_port", insteadOf).
			Int("port", port).
			Str("file", path).
			Msg("The default HTTP port was not available at installation; the HTTP output uses another port")
		return
	}
}

// ReplaceDefaultHTTPPort edits one plain port line in the sole HTTP output file.
// It refuses every other layout rather than guessing.
func ReplaceDefaultHTTPPort(configPath string, insteadOf, port int) (string, error) {
	files, err := listYAMLFiles(filepath.Join(filepath.Dir(configPath), "strategies.d"))
	if err != nil {
		return "", fmt.Errorf("list strategy files: %w", err)
	}

	var httpFiles []string
	for _, path := range files {
		data, err := os.ReadFile(path) // #nosec G304 - path is under strategies.d/
		if err != nil {
			return "", fmt.Errorf("read strategy file %s: %w", path, err)
		}

		var topLevel map[string]interface{}
		if err := yaml.Unmarshal(data, &topLevel); err != nil {
			continue
		}
		if _, ok := topLevel["http"]; ok {
			httpFiles = append(httpFiles, path)
		}
	}

	if len(httpFiles) == 0 {
		return "", fmt.Errorf("no http output found under strategies.d/")
	}
	if len(httpFiles) > 1 {
		return "", fmt.Errorf("multiple http outputs found under strategies.d/: %s", strings.Join(httpFiles, ", "))
	}

	path := httpFiles[0]
	portLine := regexp.MustCompile(`(?m)^([ \t]+port:[ \t]*)` + strconv.Itoa(insteadOf) + `([ \t]*)$`)
	_, err = rewriteFile(path, func(data []byte) ([]byte, error) {
		matches := portLine.FindAllSubmatchIndex(data, -1)
		if len(matches) != 1 {
			return nil, fmt.Errorf("%s: the port is not written as a plain %q line", path, "port: "+strconv.Itoa(insteadOf))
		}

		note := chosenHTTPPortNote(insteadOf, port)
		return portLine.ReplaceAll(data, []byte("${1}"+strconv.Itoa(port)+"${2}\n"+note)), nil
	})
	if err != nil {
		return "", fmt.Errorf("replace default HTTP port in %s: %w", path, err)
	}

	return path, nil
}
