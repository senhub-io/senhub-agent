//go:build !aix

package auto_update

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/minio/selfupdate"
)

// applyBinary streams the new executable into a sibling file of the
// target, then swaps it in with the rename dance of selfupdate (old
// aside, new in place, old removed or, on Windows, hidden). Streaming
// keeps the peak memory at one copy buffer whatever the binary weighs;
// selfupdate.Apply would read the whole binary first (#891).
// ready receives the path of the new file and is asked last, once the new
// file is complete and just before the swap; its error leaves the target
// untouched and removes the new
// file.
func applyBinary(binary io.Reader, target string, ready func(newPath string) error) error {
	mode := os.FileMode(0755)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	dir, name := filepath.Split(target)
	newPath := filepath.Join(dir, "."+name+".new")

	fp, err := os.OpenFile(newPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode) // #nosec G304 - path derived from the executable being replaced
	if err != nil {
		return fmt.Errorf("creating %s: %w", newPath, err)
	}
	if _, err := io.Copy(fp, binary); err != nil {
		return errors.Join(fmt.Errorf("writing %s: %w", newPath, err), fp.Close(), os.Remove(newPath))
	}
	if err := fp.Sync(); err != nil {
		return errors.Join(fmt.Errorf("flushing %s: %w", newPath, err), fp.Close(), os.Remove(newPath))
	}
	// Windows will not rename a file that is still open.
	if err := fp.Close(); err != nil {
		return errors.Join(fmt.Errorf("closing %s: %w", newPath, err), os.Remove(newPath))
	}

	if err := ready(newPath); err != nil {
		return errors.Join(err, os.Remove(newPath))
	}
	if err := selfupdate.CommitBinary(selfupdate.Options{TargetPath: target, TargetMode: mode}); err != nil {
		return errors.Join(err, os.Remove(newPath))
	}
	return nil
}
