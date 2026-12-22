package extensionhost

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/logger"
)

func newDebugWindowHostTestLogger(buf *bytes.Buffer, module string) *logger.ModuleLogger {
	zl := zerolog.New(buf).Level(zerolog.InfoLevel)
	return logger.NewModuleLogger((*logger.Logger)(&zl), module)
}

func debugWindowHostTestHasLevel(buf *bytes.Buffer, level string) bool {
	return strings.Contains(buf.String(), `"level":"`+level+`"`)
}

func TestOpenDebugWindowRejectsInvalidTypesWithoutChanges(t *testing.T) {
	t.Cleanup(logger.ClearDebugWindow)
	h := &host{}
	excludedBefore := logger.DebugWindowExcludedModules()

	for _, probeType := range []string{"MySQL", "a b", ""} {
		if err := h.OpenDebugWindow([]string{probeType}); err == nil {
			t.Errorf("OpenDebugWindow(%q) returned nil error", probeType)
		}
		if excludedAfter := logger.DebugWindowExcludedModules(); !slices.Equal(excludedAfter, excludedBefore) {
			t.Errorf("excluded modules changed from %q to %q", excludedBefore, excludedAfter)
		}

		var buf bytes.Buffer
		m := newDebugWindowHostTestLogger(&buf, "probe.mysql")
		m.Debug().Msg("debug")
		if debugWindowHostTestHasLevel(&buf, "debug") {
			t.Errorf("OpenDebugWindow(%q) left a window in force: %s", probeType, buf.String())
		}
	}
}

func TestOpenDebugWindowRaisesOnlyNamedProbeType(t *testing.T) {
	t.Cleanup(logger.ClearDebugWindow)
	h := &host{}

	if err := h.OpenDebugWindow([]string{"mysql"}); err != nil {
		t.Fatalf("OpenDebugWindow returned error: %v", err)
	}

	var mysqlBuf bytes.Buffer
	mysql := newDebugWindowHostTestLogger(&mysqlBuf, "probe.mysql")
	mysql.Debug().Msg("debug")
	if !debugWindowHostTestHasLevel(&mysqlBuf, "debug") {
		t.Fatalf("probe.mysql was not raised: %s", mysqlBuf.String())
	}

	var postgresqlBuf bytes.Buffer
	postgresql := newDebugWindowHostTestLogger(&postgresqlBuf, "probe.postgresql")
	postgresql.Debug().Msg("debug")
	if debugWindowHostTestHasLevel(&postgresqlBuf, "debug") {
		t.Fatalf("probe.postgresql was unexpectedly raised: %s", postgresqlBuf.String())
	}
}

func TestOpenDebugWindowEmptyListRaisesEveryNonExcludedModule(t *testing.T) {
	t.Cleanup(logger.ClearDebugWindow)
	h := &host{}

	if err := h.OpenDebugWindow(nil); err != nil {
		t.Fatalf("OpenDebugWindow returned error: %v", err)
	}

	for _, module := range []string{"probe.mysql", "scheduler"} {
		var buf bytes.Buffer
		m := newDebugWindowHostTestLogger(&buf, module)
		m.Debug().Msg("debug")
		if !debugWindowHostTestHasLevel(&buf, "debug") {
			t.Errorf("module %s was not raised: %s", module, buf.String())
		}
	}

	var excludedBuf bytes.Buffer
	excluded := newDebugWindowHostTestLogger(&excludedBuf, "configuration.local")
	excluded.Debug().Msg("debug")
	if debugWindowHostTestHasLevel(&excludedBuf, "debug") {
		t.Fatalf("excluded module was raised: %s", excludedBuf.String())
	}
}

func TestCloseDebugWindowRestoresLevels(t *testing.T) {
	t.Cleanup(logger.ClearDebugWindow)
	h := &host{}

	if err := h.OpenDebugWindow([]string{"mysql"}); err != nil {
		t.Fatalf("OpenDebugWindow returned error: %v", err)
	}

	var buf bytes.Buffer
	m := newDebugWindowHostTestLogger(&buf, "probe.mysql")
	m.Debug().Msg("debug")
	if !debugWindowHostTestHasLevel(&buf, "debug") {
		t.Fatalf("probe.mysql was not raised: %s", buf.String())
	}

	h.CloseDebugWindow()
	buf.Reset()
	m.Debug().Msg("debug")
	m.Info().Msg("info")
	if debugWindowHostTestHasLevel(&buf, "debug") {
		t.Fatalf("debug remained enabled after close: %s", buf.String())
	}
	if !debugWindowHostTestHasLevel(&buf, "info") {
		t.Fatalf("info level was not restored: %s", buf.String())
	}
}
