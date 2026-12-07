package linuxlogs

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/logger"
)

const (
	cursorMaxLen       = 4096
	cursorSaveInterval = 2 * time.Second
	cursorFileMode     = 0o600
	// cursorRefusalWindow bounds how soon after start a death with no
	// entry read counts as journalctl refusing the saved cursor.
	cursorRefusalWindow = 5 * time.Second
)

// cursorStore keeps the journal position of the last entry the probe
// handled, so a restart resumes right after it instead of at "now": the
// lines journald writes while the agent is stopped (at host shutdown it
// keeps writing until "Journal stopped") are collected at the next start.
type cursorStore struct {
	path string

	mu     sync.Mutex
	last   string
	saved  string
	warned bool
}

func sanitizeProbeName(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	// Two names that clean to the same string must not share a file.
	if b.String() != name {
		h := fnv.New32a()
		_, _ = h.Write([]byte(name))
		fmt.Fprintf(&b, "-%08x", h.Sum32())
	}
	return b.String()
}

func newCursorStore(dir, probeName string) *cursorStore {
	if dir == "" {
		return &cursorStore{}
	}
	return &cursorStore{
		path: filepath.Join(dir, "linux_logs-"+sanitizeProbeName(probeName)+".cursor"),
	}
}

func (s *cursorStore) load(log *logger.ModuleLogger) string {
	if s == nil || s.path == "" {
		return ""
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return ""
	}
	value := strings.TrimSpace(string(data))
	if value == "" || len(data) > cursorMaxLen || strings.ContainsAny(value, "\n\r") {
		if log != nil {
			log.Warn().Str("path", s.path).Msg("ignoring malformed journal cursor file; removing it")
		}
		_ = os.Remove(s.path)
		return ""
	}
	s.mu.Lock()
	s.last = value
	s.saved = value
	s.mu.Unlock()
	return value
}

func (s *cursorStore) note(c string) {
	if s == nil || c == "" {
		return
	}
	s.mu.Lock()
	s.last = c
	s.mu.Unlock()
}

func (s *cursorStore) current() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func (s *cursorStore) flush() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == s.saved {
		return nil
	}
	if err := writeFileAtomic(s.path, []byte(s.last), cursorFileMode); err != nil {
		return fmt.Errorf("persist journal cursor to %s: %w", s.path, err)
	}
	s.saved = s.last
	return nil
}

func (s *cursorStore) reset() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.last = ""
	s.saved = ""
	s.mu.Unlock()
	if s.path == "" {
		return nil
	}
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove journal cursor file %s: %w", s.path, err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".cursor-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (p *LinuxLogsProbe) saveCursorsLoop(quitChannel chan struct{}) {
	ticker := time.NewTicker(cursorSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-quitChannel:
			return
		case <-ticker.C:
			p.flushCursors()
		}
	}
}

// firstFailure reports true once, for the first save failure, so a
// read-only state directory warns once instead of every two seconds.
func (s *cursorStore) firstFailure() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warned {
		return false
	}
	s.warned = true
	return true
}

func (p *LinuxLogsProbe) flushCursors() {
	err := p.cursors.flush()
	if err == nil {
		return
	}
	if p.cursors.firstFailure() {
		p.moduleLogger.Warn().Err(err).Msg("cannot save the journal position; after a restart, entries written while the agent was stopped will be missing")
		return
	}
	p.moduleLogger.Debug().Err(err).Msg("cannot save the journal position")
}
