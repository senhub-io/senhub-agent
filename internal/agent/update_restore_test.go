package agent

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

func TestRestorePreviousOrder(t *testing.T) {
	log := zerolog.Nop()
	var calls []string
	options := updateOptions{
		restoreUnit: func() error {
			calls = append(calls, "unit")
			return nil
		},
		afterInstall: func(newBinary string, requested bool) (string, error) {
			calls = append(calls, "service copy")
			if newBinary != "/opt/senhub-agent" {
				t.Errorf("afterInstall binary = %q", newBinary)
			}
			if !requested {
				t.Error("afterInstall requested = false")
			}
			return "", nil
		},
		restart: func(startIfStopped bool) (string, error) {
			calls = append(calls, "restart")
			if !startIfStopped {
				t.Error("restart startIfStopped = false")
			}
			return "", nil
		},
	}
	restoreBinary := func() error {
		calls = append(calls, "binary")
		return nil
	}
	if !restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned false")
	}
	want := []string{"binary", "unit", "service copy", "restart"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestRestorePreviousUnitErrorContinues(t *testing.T) {
	log := zerolog.Nop()
	var calls []string
	options := updateOptions{
		restoreUnit: func() error {
			calls = append(calls, "unit")
			return errors.New("unit restore failed")
		},
		afterInstall: func(string, bool) (string, error) {
			calls = append(calls, "service copy")
			return "", nil
		},
		restart: func(startIfStopped bool) (string, error) {
			calls = append(calls, "restart")
			if !startIfStopped {
				t.Error("restart startIfStopped = false")
			}
			return "", nil
		},
	}
	restoreBinary := func() error {
		calls = append(calls, "binary")
		return nil
	}
	if !restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned false")
	}
	want := []string{"binary", "unit", "service copy", "restart"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestRestorePreviousBinaryErrorStops(t *testing.T) {
	log := zerolog.Nop()
	unitCalled := false
	options := updateOptions{
		restoreUnit: func() error {
			unitCalled = true
			return nil
		},
		afterInstall: func(string, bool) (string, error) {
			t.Fatal("afterInstall called")
			return "", nil
		},
		restart: func(bool) (string, error) {
			t.Fatal("restart called")
			return "", nil
		},
	}
	restoreBinary := func() error { return errors.New("binary restore failed") }
	if restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned true")
	}
	if unitCalled {
		t.Fatal("restoreUnit called after binary restore failed")
	}
}

func TestRestorePreviousRestartError(t *testing.T) {
	log := zerolog.Nop()
	options := updateOptions{
		restart: func(bool) (string, error) { return "", errors.New("restart failed") },
	}
	restoreBinary := func() error { return nil }
	if restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned true")
	}
}

func TestRestorePreviousLogsTheRestartLine(t *testing.T) {
	var buf bytes.Buffer
	log := zerolog.New(&buf)
	options := updateOptions{
		restart: func(startIfStopped bool) (string, error) {
			return "Service restarted (clearing the failed state of the service: denied).", nil
		},
	}
	restoreBinary := func() error { return nil }
	if !restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned false")
	}
	if !strings.Contains(buf.String(), "clearing the failed state") {
		t.Fatalf("restart line not logged: %q", buf.String())
	}
}

func TestRestorePreviousWithoutUnitHook(t *testing.T) {
	log := zerolog.Nop()
	restarted := false
	options := updateOptions{
		restart: func(startIfStopped bool) (string, error) {
			restarted = true
			if !startIfStopped {
				t.Error("restart startIfStopped = false")
			}
			return "", nil
		},
	}
	restoreBinary := func() error { return nil }
	if !restorePrevious(options, "/opt/senhub-agent", restoreBinary, &log) {
		t.Fatal("restorePrevious returned false")
	}
	if !restarted {
		t.Fatal("restart not called")
	}
}
