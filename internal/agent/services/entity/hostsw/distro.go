package hostsw

import (
	"bufio"
	"io"
	"strings"
)

// parseOSReleaseID returns the value of ID= in the /etc/os-release format,
// unquoted and lowercased; "" when absent.
func parseOSReleaseID(r io.Reader) string {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "ID=") {
			continue
		}
		value := strings.TrimSpace(line[len("ID="):])
		value = strings.Trim(value, `"'`)
		return strings.ToLower(value)
	}
	return ""
}
