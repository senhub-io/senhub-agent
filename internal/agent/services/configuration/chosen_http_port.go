package configuration

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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
