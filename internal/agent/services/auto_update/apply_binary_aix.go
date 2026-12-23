//go:build aix

package auto_update

import (
	"errors"
	"fmt"
	"io"
)

var errSelfUpdateUnsupported = errors.New("applying an update is not supported on AIX; replace the binary manually")

// applyBinary reports that the self-update library has no AIX support.
func applyBinary(binary io.Reader, target string, _ func(newPath string) error) error {
	return fmt.Errorf("replacing %s: %w", target, errSelfUpdateUnsupported)
}
