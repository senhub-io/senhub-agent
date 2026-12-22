package errpt

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type bookmark struct {
	LastSequence uint64         `json:"last_sequence"`
	LastTime     time.Time      `json:"last_time"`
	Failed       map[uint64]int `json:"failed,omitempty"`
	NewerCursor  uint64         `json:"newer_cursor,omitempty"`
	LowerCursor  uint64         `json:"lower_cursor,omitempty"`
}

func loadBookmark(path string) (bookmark, bool, error) {
	data, err := os.ReadFile(path) // #nosec G304 - the bookmark path is the operator's configuration or the state directory
	if errors.Is(err, os.ErrNotExist) {
		return bookmark{}, false, nil
	}
	if err != nil {
		return bookmark{}, false, fmt.Errorf("read bookmark: %w", err)
	}

	var b bookmark
	if err := json.Unmarshal(data, &b); err != nil {
		return bookmark{}, false, fmt.Errorf("decode bookmark: %w", err)
	}
	return b, true, nil
}

func saveBookmark(path string, b bookmark) error {
	data, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("encode bookmark: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create bookmark directory: %w", err)
	}

	file, err := os.CreateTemp(dir, ".bookmark-*")
	if err != nil {
		return fmt.Errorf("create temporary bookmark: %w", err)
	}
	tmpPath := file.Name()
	defer os.Remove(tmpPath)

	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("set bookmark permissions: %w", err), file.Close())
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write bookmark: %w", err), file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync bookmark: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close bookmark: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace bookmark: %w", err)
	}
	return nil
}
