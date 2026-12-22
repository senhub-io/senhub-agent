package logger

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func newDebugWindowTestLogger(buf *bytes.Buffer, module string) *ModuleLogger {
	zl := zerolog.New(buf).Level(zerolog.InfoLevel)
	return NewModuleLogger((*Logger)(&zl), module)
}

func writeDebugWindowTestLevels(m *ModuleLogger) {
	m.Debug().Msg("debug")
	m.Info().Msg("info")
	m.Warn().Msg("warn")
	m.Error().Msg("error")
}

func debugWindowTestHasLevel(buf *bytes.Buffer, level string) bool {
	return strings.Contains(buf.String(), `"level":"`+level+`"`)
}

func requireDebugWindowTestLevels(t *testing.T, buf *bytes.Buffer, want ...string) {
	t.Helper()
	for _, level := range []string{"debug", "info", "warn", "error"} {
		got := debugWindowTestHasLevel(buf, level)
		wantLevel := slices.Contains(want, level)
		if got != wantLevel {
			t.Fatalf("level %s present = %t, want %t; output: %s", level, got, wantLevel, buf.String())
		}
	}
}

func TestDebugWindowWholeAgent(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	var buf bytes.Buffer
	m := newDebugWindowTestLogger(&buf, "probe.mysql")

	SetDebugWindow(nil)
	writeDebugWindowTestLevels(m)
	requireDebugWindowTestLevels(t, &buf, "debug", "info", "warn", "error")

	buf.Reset()
	ClearDebugWindow()
	writeDebugWindowTestLevels(m)
	requireDebugWindowTestLevels(t, &buf, "info", "warn", "error")
}

func TestDebugWindowScopeUsesModulePrefixes(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	SetDebugWindow([]string{"probe.mysql"})
	checks := []struct {
		module    string
		wantDebug bool
	}{
		{module: "probe.mysql", wantDebug: true},
		{module: "probe.mysql.client", wantDebug: true},
		{module: "probe.mysqlx", wantDebug: false},
		{module: "probe.postgresql", wantDebug: false},
	}
	for _, check := range checks {
		var buf bytes.Buffer
		m := newDebugWindowTestLogger(&buf, check.module)
		m.Debug().Msg("debug")
		if got := debugWindowTestHasLevel(&buf, "debug"); got != check.wantDebug {
			t.Errorf("module %s debug present = %t, want %t; output: %s", check.module, got, check.wantDebug, buf.String())
		}
	}
}

func TestDebugWindowNeverRaisesExcludedModules(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	modules := []string{"configuration.local", "opamp", "server", "extension"}
	phases := [][]string{
		nil,
		{"configuration"},
	}
	for _, prefixes := range phases {
		SetDebugWindow(prefixes)
		for _, module := range modules {
			var buf bytes.Buffer
			m := newDebugWindowTestLogger(&buf, module)
			writeDebugWindowTestLevels(m)
			requireDebugWindowTestLevels(t, &buf, "info", "warn", "error")
		}
	}
}

func TestDebugWindowIsAboveOverallLevel(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	if err := SetOverallLevel("warn"); err != nil {
		t.Fatal(err)
	}
	SetDebugWindow([]string{"probe.mysql"})

	var mysqlBuf bytes.Buffer
	mysql := newDebugWindowTestLogger(&mysqlBuf, "probe.mysql")
	writeDebugWindowTestLevels(mysql)
	requireDebugWindowTestLevels(t, &mysqlBuf, "debug", "info", "warn", "error")

	var otherBuf bytes.Buffer
	other := newDebugWindowTestLogger(&otherBuf, "probe.postgresql")
	writeDebugWindowTestLevels(other)
	requireDebugWindowTestLevels(t, &otherBuf, "warn", "error")

	mysqlBuf.Reset()
	ClearDebugWindow()
	writeDebugWindowTestLevels(mysql)
	requireDebugWindowTestLevels(t, &mysqlBuf, "warn", "error")
}

func TestDebugWindowReplacement(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	SetDebugWindow([]string{"probe.mysql"})
	var mysqlBuf bytes.Buffer
	mysql := newDebugWindowTestLogger(&mysqlBuf, "probe.mysql")
	mysql.Debug().Msg("debug")
	if !debugWindowTestHasLevel(&mysqlBuf, "debug") {
		t.Fatalf("initial window did not raise probe.mysql: %s", mysqlBuf.String())
	}

	SetDebugWindow([]string{"probe.redis"})
	mysqlBuf.Reset()
	mysql.Debug().Msg("debug")
	if debugWindowTestHasLevel(&mysqlBuf, "debug") {
		t.Fatalf("replaced window still raises probe.mysql: %s", mysqlBuf.String())
	}

	var redisBuf bytes.Buffer
	redis := newDebugWindowTestLogger(&redisBuf, "probe.redis")
	redis.Debug().Msg("debug")
	if !debugWindowTestHasLevel(&redisBuf, "debug") {
		t.Fatalf("replacement window did not raise probe.redis: %s", redisBuf.String())
	}
}

func TestDebugWindowRestoresModuleOverride(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	const module = "probe.windowoverride-test"
	SetModuleLogLevel(module, zerolog.ErrorLevel)
	t.Cleanup(func() {
		SetModuleLogLevel(module, zerolog.InfoLevel)
	})

	var buf bytes.Buffer
	m := newDebugWindowTestLogger(&buf, module)
	writeDebugWindowTestLevels(m)
	requireDebugWindowTestLevels(t, &buf, "info", "warn", "error")

	buf.Reset()
	SetDebugWindow([]string{module})
	writeDebugWindowTestLevels(m)
	requireDebugWindowTestLevels(t, &buf, "debug", "info", "warn", "error")

	buf.Reset()
	ClearDebugWindow()
	writeDebugWindowTestLevels(m)
	requireDebugWindowTestLevels(t, &buf, "info", "warn", "error")
}

func TestSetDebugWindowCleansPrefixes(t *testing.T) {
	t.Cleanup(ClearDebugWindow)
	t.Cleanup(ClearOverallLevel)

	SetDebugWindow([]string{" probe.a ", "", "probe.a"})
	st := levelStatePo.Load()
	if st == nil || st.window == nil {
		t.Fatal("debug window was not stored")
	}
	if st.window.all {
		t.Fatal("scoped window was stored as whole-agent")
	}
	if len(st.window.prefixes) != 1 || st.window.prefixes[0] != "probe.a" {
		t.Fatalf("stored prefixes = %q, want exactly %q", st.window.prefixes, []string{"probe.a"})
	}
}
