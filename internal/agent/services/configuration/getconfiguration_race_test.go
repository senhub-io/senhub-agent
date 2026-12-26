package configuration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
)

// and "senhub-agent.go/internal/agent/cliArgs".
func TestGetConfigurationRaceWithReload(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "agent-config.yaml")

	// Two distinct valid snapshots so each reload actually swaps the stored configuration.
	base := monolithicHTTPConfig
	alt := strings.Replace(base, `key: "agent-key"`, `key: "agent-key-2"`, 1)

	if err := os.WriteFile(cfg, []byte(base), 0o600); err != nil {
		t.Fatalf("failed to write initial config: %v", err)
	}

	lc := NewLocalConfiguration(&cliArgs.ParsedArgs{ConfigPath: cfg}, createTestLocalLogger())
	if err := lc.Start(context.Background()); err != nil {
		t.Fatalf("failed to start configuration: %v", err)
	}
	t.Cleanup(func() {
		_ = lc.Shutdown(context.Background())
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Concurrent readers: exercise GetConfiguration while reloads happen.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := lc.GetConfiguration()
				_ = c.Probes
				_ = len(c.Probes)
			}
		}()
	}

	// Single reloader: alternate between the two snapshots.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(stop)
		for i := 0; i < 50; i++ {
			content := alt
			if i%2 == 1 {
				content = base
			}
			if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
				return
			}
			// A reload may legitimately be refused if it races with another; not the point of this test.
			_ = lc.Reload()
			time.Sleep(time.Millisecond)
		}
	}()

	wg.Wait()

	// Soft assertion: the final configuration is still readable and coherent.
	// The fixture declares no probes, so assert on the storage it does declare.
	final := lc.GetConfiguration()
	if len(final.StorageConfig) == 0 {
		t.Errorf("expected a readable configuration with storage after concurrent reloads")
	}
}
