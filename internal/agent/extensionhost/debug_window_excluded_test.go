package extensionhost

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/logger"
)

func TestOpenDebugWindowRefusesAnExcludedProbeType(t *testing.T) {
	t.Cleanup(logger.ClearDebugWindow)
	h := &host{}
	for _, typ := range []string{"exec", "syslog", "linux_logs", "windows_eventlog"} {
		err := h.OpenDebugWindow([]string{"mysql", typ})
		if err == nil {
			t.Fatalf("OpenDebugWindow accepted excluded probe type %q", typ)
		}
		if !strings.Contains(err.Error(), typ) {
			t.Fatalf("OpenDebugWindow error %q does not contain probe type %q", err, typ)
		}
	}

	var buf bytes.Buffer
	zl := zerolog.New(&buf).Level(zerolog.InfoLevel)
	m := logger.NewModuleLogger((*logger.Logger)(&zl), "probe.mysql")
	m.Debug().Msg("debug")
	if strings.Contains(buf.String(), `"level":"debug"`) {
		t.Fatalf("debug line was written although no debug window was opened: %s", buf.String())
	}
}
