package configuration

import (
	"bytes"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/logger"
)

const (
	firstTestKey  = "agent-key-first-0001"
	secondTestKey = "agent-key-second-0002"

	agentKeyChangedWarning = "The agent key in the configuration file changed; the new key is not in force, restart the agent to apply it"
	agentKeyPutBackMessage = "The agent key in the configuration file matches the key in force again; no restart needed"
	configurationReloaded  = "Configuration reloaded successfully"
	configurationLoaded    = "Configuration loaded successfully"
	keyTestWarnLevel       = `"level":"warn"`
)

type keyLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *keyLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *keyLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newKeyLogger() (*logger.Logger, *keyLogBuffer) {
	var buf keyLogBuffer
	zl := zerolog.New(&buf)
	base := (*logger.Logger)(&zl)
	return base, &buf
}

func writeKeyConfig(t *testing.T, root, key, site string) {
	t.Helper()
	content := "config_version: 3\nagent:\n  key: " + key + "\n  global_tags:\n    site: " + site + "\n"
	writeTestFile(t, root, "agent.yaml", content)
}

func newKeyConfiguration(t *testing.T, root string) (*LocalConfiguration, *keyLogBuffer) {
	t.Helper()

	writeKeyConfig(t, root, firstTestKey, "one")
	writeTestFile(t, root, "strategies.d/00-http.yaml", "http:\n  type: http\n  params:\n    port: 8080\n")
	writeTestFile(t, root, "probes.d/01-host.yaml", "- name: cpu\n  type: cpu\n  params:\n    interval: 60\n")

	base, buf := newKeyLogger()
	lc := NewLocalConfiguration(&cliArgs.ParsedArgs{
		ConfigPath: filepath.Join(root, "agent.yaml"),
	}, base)
	agentstate.ResetEventsForTest()
	return lc, buf
}

func assertKeyInForce(t *testing.T, lc *LocalConfiguration, want string) {
	t.Helper()

	checks := []struct {
		name string
		got  string
	}{
		{name: "GetAgentKey", got: lc.GetAgentKey()},
		{name: "GetAuthenticationKey", got: lc.GetAuthenticationKey()},
		{name: "GetConfiguration().Agent.AuthenticationKey", got: lc.GetConfiguration().Agent.AuthenticationKey},
		{name: "snapshot().Agent.Key", got: lc.snapshot().Agent.Key},
	}
	for _, check := range checks {
		if check.got != want {
			t.Errorf("%s = %q, want key in force %q", check.name, check.got, want)
		}
	}
}

func keyLogAfterMark(t *testing.T, buf *keyLogBuffer, mark int) string {
	t.Helper()
	log := buf.String()
	if mark < 0 || mark > len(log) {
		t.Fatalf("invalid log mark %d for buffer of length %d", mark, len(log))
		return ""
	}
	return log[mark:]
}

func assertOneKeyWarning(t *testing.T, log string) {
	t.Helper()

	messageCount := 0
	warnLevelCount := 0
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, keyTestWarnLevel) {
			warnLevelCount++
		}
		if strings.Contains(line, agentKeyChangedWarning) {
			messageCount++
			if !strings.Contains(line, keyTestWarnLevel) {
				t.Errorf("agent-key warning was not logged at warn level: %s", line)
			}
		}
	}
	if messageCount != 1 {
		t.Errorf("agent-key warning count = %d, want 1; log:\n%s", messageCount, log)
	}
	if warnLevelCount != 1 {
		t.Errorf("warn-level line count = %d, want 1; log:\n%s", warnLevelCount, log)
	}
}

func assertNoTestKeysInLog(t *testing.T, log string) {
	t.Helper()
	for _, key := range []string{firstTestKey, secondTestKey} {
		if strings.Contains(log, key) {
			t.Errorf("log contains agent key material %q:\n%s", key, log)
		}
	}
}

func keyTestReloadEventRecorded() bool {
	for _, event := range agentstate.GetEvents() {
		if event.Kind == agentstate.EventKindConfig && event.Subject == "reload" {
			return true
		}
	}
	return false
}

func TestAgentKeyAloneWaitsForARestart(t *testing.T) {
	root := t.TempDir()
	lc, logs := newKeyConfiguration(t, root)

	observerCalled := make(chan struct{}, 1)
	lc.OnConfigChanged(func(string) {
		select {
		case observerCalled <- struct{}{}:
		default:
		}
	})

	agentstate.ResetEventsForTest()
	writeKeyConfig(t, root, secondTestKey, "one")
	mark := len(logs.String())
	lc.reloadAndReport()

	assertKeyInForce(t, lc, firstTestKey)
	log := keyLogAfterMark(t, logs, mark)
	assertOneKeyWarning(t, log)
	for _, forbidden := range []string{configurationReloaded, configurationLoaded, "content is identical"} {
		if strings.Contains(log, forbidden) {
			t.Errorf("key-only reload logged %q; log:\n%s", forbidden, log)
		}
	}
	assertNoTestKeysInLog(t, log)

	if keyTestReloadEventRecorded() {
		t.Error("key-only reload recorded a successful reload event")
	}

	select {
	case <-observerCalled:
		t.Error("observer was called for a key-only change")
	case <-time.After(100 * time.Millisecond):
	}

	lc.reloadAndReport()
	lc.reloadAndReport()
	assertKeyInForce(t, lc, firstTestKey)

	log = keyLogAfterMark(t, logs, mark)
	assertOneKeyWarning(t, log)
	for _, forbidden := range []string{configurationReloaded, configurationLoaded} {
		if strings.Contains(log, forbidden) {
			t.Errorf("unchanged reloads logged %q; log:\n%s", forbidden, log)
		}
	}
	assertNoTestKeysInLog(t, log)

	if err := lc.Reload(); err != nil {
		t.Fatalf("Reload() returned an error for a held key change: %v", err)
	}
}

func TestAgentKeyWithAnotherChangeAppliesTheOther(t *testing.T) {
	root := t.TempDir()
	lc, logs := newKeyConfiguration(t, root)

	observerCalled := make(chan struct{}, 8)
	lc.OnConfigChanged(func(string) {
		select {
		case observerCalled <- struct{}{}:
		default:
		}
	})

	agentstate.ResetEventsForTest()
	writeKeyConfig(t, root, secondTestKey, "two")
	mark := len(logs.String())
	lc.reloadAndReport()

	assertKeyInForce(t, lc, firstTestKey)
	if got := lc.GetConfiguration().Agent.GlobalTags["site"]; got != "two" {
		t.Errorf("site = %q, want %q", got, "two")
	}

	select {
	case <-observerCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("observer was not called within 2 seconds")
	}

	log := keyLogAfterMark(t, logs, mark)
	assertOneKeyWarning(t, log)
	if !strings.Contains(log, configurationReloaded) {
		t.Errorf("successful reload success line missing; log:\n%s", log)
	}
	assertNoTestKeysInLog(t, log)

	deadline := time.Now().Add(2 * time.Second)
	for !keyTestReloadEventRecorded() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !keyTestReloadEventRecorded() {
		t.Error("successful reload did not record a config/reload event")
	}

	writeKeyConfig(t, root, secondTestKey, "three")
	lc.reloadAndReport()

	assertKeyInForce(t, lc, firstTestKey)
	if got := lc.GetConfiguration().Agent.GlobalTags["site"]; got != "three" {
		t.Errorf("site after second change = %q, want %q", got, "three")
	}

	log = keyLogAfterMark(t, logs, mark)
	assertOneKeyWarning(t, log)
	assertNoTestKeysInLog(t, log)
}

func TestAgentKeyPutBackClearsTheState(t *testing.T) {
	root := t.TempDir()
	lc, logs := newKeyConfiguration(t, root)
	initialMark := len(logs.String())

	writeKeyConfig(t, root, secondTestKey, "one")
	lc.reloadAndReport()
	assertKeyInForce(t, lc, firstTestKey)
	if got := strings.Count(keyLogAfterMark(t, logs, initialMark), agentKeyChangedWarning); got != 1 {
		t.Fatalf("warning count after key change = %d, want 1", got)
	}

	writeKeyConfig(t, root, firstTestKey, "one")
	putBackMark := len(logs.String())
	lc.reloadAndReport()

	assertKeyInForce(t, lc, firstTestKey)
	putBackLog := keyLogAfterMark(t, logs, putBackMark)
	if got := strings.Count(putBackLog, agentKeyPutBackMessage); got != 1 {
		t.Errorf("put-back message count = %d, want 1; log:\n%s", got, putBackLog)
	}
	if strings.Contains(putBackLog, agentKeyChangedWarning) {
		t.Errorf("putting the key back emitted another warning; log:\n%s", putBackLog)
	}
	if !strings.Contains(putBackLog, configurationReloaded) {
		t.Errorf("put-back reload did not log the success line; log:\n%s", putBackLog)
	}
	if got := strings.Count(keyLogAfterMark(t, logs, initialMark), agentKeyChangedWarning); got != 1 {
		t.Errorf("total warning count after put-back = %d, want 1", got)
	}

	unchangedMark := len(logs.String())
	lc.reloadAndReport()
	unchangedLog := keyLogAfterMark(t, logs, unchangedMark)
	for _, forbidden := range []string{agentKeyPutBackMessage, agentKeyChangedWarning} {
		if strings.Contains(unchangedLog, forbidden) {
			t.Errorf("unchanged reload repeated %q; log:\n%s", forbidden, unchangedLog)
		}
	}

	writeKeyConfig(t, root, secondTestKey, "one")
	changedAgainMark := len(logs.String())
	lc.reloadAndReport()
	assertKeyInForce(t, lc, firstTestKey)
	assertOneKeyWarning(t, keyLogAfterMark(t, logs, changedAgainMark))

	allLog := keyLogAfterMark(t, logs, initialMark)
	if got := strings.Count(allLog, agentKeyChangedWarning); got != 2 {
		t.Errorf("total warning count after changing again = %d, want 2; log:\n%s", got, allLog)
	}
}

func TestAgentKeyChangeTakenAtRestart(t *testing.T) {
	root := t.TempDir()
	lc, _ := newKeyConfiguration(t, root)

	writeKeyConfig(t, root, secondTestKey, "one")
	lc.reloadAndReport()
	assertKeyInForce(t, lc, firstTestKey)

	base, restartedLogs := newKeyLogger()
	restarted := NewLocalConfiguration(&cliArgs.ParsedArgs{
		ConfigPath: filepath.Join(root, "agent.yaml"),
	}, base)

	assertKeyInForce(t, restarted, secondTestKey)
	log := restartedLogs.String()
	if strings.Contains(log, agentKeyChangedWarning) || strings.Contains(log, keyTestWarnLevel) {
		t.Errorf("restart logged a key warning; log:\n%s", log)
	}
}

func TestAgentKeyRefusedFileKeepsTheState(t *testing.T) {
	root := t.TempDir()
	lc, logs := newKeyConfiguration(t, root)

	writeTestFile(t, root, "agent.yaml", "config_version: 99\nagent:\n  key: "+secondTestKey+"\n  global_tags:\n    site: one\n")
	mark := len(logs.String())
	if err := lc.Reload(); err == nil {
		t.Error("Reload() with config_version 99 returned nil, want an error")
	}
	assertKeyInForce(t, lc, firstTestKey)
	log := keyLogAfterMark(t, logs, mark)
	if strings.Contains(log, agentKeyChangedWarning) || strings.Contains(log, keyTestWarnLevel) {
		t.Errorf("refused config_version logged a warning; log:\n%s", log)
	}

	writeTestFile(t, root, "agent.yaml", "config_version: 3\nagent:\n  key: \"\"\n  global_tags:\n    site: one\n")
	mark = len(logs.String())
	if err := lc.Reload(); err == nil {
		t.Error("Reload() with an empty agent key returned nil, want an error")
	}
	assertKeyInForce(t, lc, firstTestKey)
	log = keyLogAfterMark(t, logs, mark)
	if strings.Contains(log, agentKeyChangedWarning) || strings.Contains(log, keyTestWarnLevel) {
		t.Errorf("refused empty key logged a warning; log:\n%s", log)
	}

	writeKeyConfig(t, root, secondTestKey, "one")
	lc.reloadAndReport()
	assertOneKeyWarning(t, keyLogAfterMark(t, logs, mark))
}
