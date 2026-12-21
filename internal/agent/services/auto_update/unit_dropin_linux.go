//go:build linux

package auto_update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func syncUnitDropIn(dir string, produce func() ([]byte, error)) (previous []byte, hadPrevious bool, changed bool, err error) {
	content, err := produce()
	if err != nil {
		return nil, false, false, fmt.Errorf("producing unit drop-in: %w", err)
	}
	if err := ValidateUnitDropIn(content); err != nil {
		return nil, false, false, err
	}
	path := filepath.Join(dir, UnitDropInName)
	previous, readErr := os.ReadFile(path)
	switch {
	case readErr == nil:
		hadPrevious = true
	case errors.Is(readErr, os.ErrNotExist):
		hadPrevious = false
	default:
		return nil, false, false, fmt.Errorf("reading %s: %w", path, readErr)
	}
	if hadPrevious && bytes.Equal(previous, content) {
		return previous, true, false, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return previous, hadPrevious, false, fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := writeFileAtomic(path, content, 0o644); err != nil {
		return previous, hadPrevious, false, err
	}
	return previous, hadPrevious, true, nil
}

func restoreUnitDropIn(dir string, previous []byte, hadPrevious bool) error {
	path := filepath.Join(dir, UnitDropInName)
	if !hadPrevious {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", path, err)
		}
		return syncDir(dir)
	}
	return writeFileAtomic(path, previous, 0o644)
}

func writeFileAtomic(path string, content []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	if err != nil {
		return fmt.Errorf("creating temporary file: %w", err)
	}
	tmp := f.Name()
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}()
	if err := f.Chmod(mode); err != nil {
		return fmt.Errorf("chmod %s: %w", tmp, err)
	}
	if _, err := f.Write(content); err != nil {
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("renaming to %s: %w", path, err)
	}
	return syncDir(filepath.Dir(path))
}

// syncDir makes a rename in dir durable: without it a power loss can undo
// the rename while the caller already acted on it.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", dir, err)
	}
	return nil
}

const maxDropInOutput = 4096

func produceFromBinary(binary string) func() ([]byte, error) {
	return func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "unit-dropin")
		cmd.Stdin = nil
		var stdout bytes.Buffer
		cmd.Stdout = &limitedWriter{w: &stdout, remaining: maxDropInOutput}
		cmd.Stderr = nil
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("running %s unit-dropin: %w", binary, err)
		}
		return stdout.Bytes(), nil
	}
}

type limitedWriter struct {
	w         *bytes.Buffer
	remaining int
}

func (lw *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > lw.remaining {
		n, _ := lw.w.Write(p[:lw.remaining])
		lw.remaining = 0
		return n, fmt.Errorf("unit-dropin output exceeds %d bytes", maxDropInOutput)
	}
	n, err := lw.w.Write(p)
	lw.remaining -= n
	return n, err
}

func daemonReload() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "daemon-reload").CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w: %s", err, truncateForLog(out, 200))
	}
	return nil
}

func truncateForLog(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
