package app

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestServiceRestarter_ClearsTheFailedStateBeforeRestarting(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200"}, "/usr/bin/senhub-agent")
	var calls []string
	r.resetFailed = func() error {
		calls = append(calls, "reset-failed")
		return nil
	}
	r.restart = func() error {
		calls = append(calls, "restart")
		return nil
	}
	if _, err := r.run(); err != nil {
		t.Fatalf("run() failed: %v", err)
	}
	if want := []string{"reset-failed", "restart"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestServiceRestarter_StartLimitTrippedByACrashingBinary(t *testing.T) {
	build := func() *serviceRestarter {
		limitHit := true
		r, _ := fakeRestarter([]string{"100", "200"}, "/usr/bin/senhub-agent")
		r.resetFailed = func() error {
			limitHit = false
			return nil
		}
		r.restart = func() error {
			if limitHit {
				return errors.New("Start request repeated too quickly")
			}
			return nil
		}
		return r
	}
	r := build()
	restarts := 0
	origRestart := r.restart
	r.restart = func() error { restarts++; return origRestart() }
	if _, err := r.run(); err != nil || restarts != 1 {
		t.Fatalf("with the failed state cleared the restart must succeed, got %v, %d restarts", err, restarts)
	}
	r2 := build()
	r2.resetFailed = nil
	if _, err := r2.run(); err == nil {
		t.Fatal("without clearing the failed state the tripped start limit must refuse the restart")
	}
}

func TestServiceRestarter_RestartsEvenWhenTheFailedStateCannotBeCleared(t *testing.T) {
	r, restarts := fakeRestarter([]string{"100", "200"}, "/usr/bin/senhub-agent")
	sentinel := errors.New("Access denied")
	r.resetFailed = func() error { return sentinel }
	line, err := r.run()
	if err != nil || *restarts != 1 {
		t.Fatalf("the restart must still be attempted and succeed, got %v, %d restarts", err, *restarts)
	}
	if !strings.Contains(line, "Access denied") {
		t.Errorf("the line must report the failed clearing: %q", line)
	}
	r2, _ := fakeRestarter([]string{"100", "200"}, "/usr/bin/senhub-agent")
	r2.resetFailed = func() error { return sentinel }
	r2.restart = func() error { return errors.New("Start request repeated too quickly") }
	if _, err := r2.run(); !errors.Is(err, sentinel) {
		t.Fatalf("a failed restart must carry the clearing error too, got %v", err)
	}
}

func TestServiceRestarter_StoppedServiceIsNotTouched(t *testing.T) {
	r, restarts := fakeRestarter([]string{"100"}, "/usr/bin/senhub-agent")
	r.isActive = func() bool { return false }
	r.startIfStopped = false
	cleared := false
	r.resetFailed = func() error { cleared = true; return nil }
	if line, err := r.run(); line != "" || err != nil || *restarts != 0 || cleared {
		t.Fatalf("a stopped service must not be touched, got %q, %v, %d restarts, cleared=%v", line, err, *restarts, cleared)
	}
}

func TestServiceRestarter_TwoRestartsEachClearTheFailedState(t *testing.T) {
	limitHit := true
	calls := 0
	var recorded []string
	r, _ := fakeRestarter([]string{"100", "100", "200"}, "/usr/bin/senhub-agent")
	r.resetFailed = func() error {
		recorded = append(recorded, "reset-failed")
		limitHit = false
		return nil
	}
	r.restart = func() error {
		recorded = append(recorded, "restart")
		calls++
		if calls == 1 {
			// The crashing binary trips the start limit again.
			limitHit = true
			return errors.New("Start request repeated too quickly")
		}
		if limitHit {
			return errors.New("Start request repeated too quickly")
		}
		return nil
	}
	r.startIfStopped = true
	if _, err := r.run(); err == nil || !strings.Contains(err.Error(), "restarting the service") {
		t.Fatalf("the first restart with the crashing binary must fail, got %v", err)
	}
	if _, err := r.run(); err != nil {
		t.Fatalf("the restart after rollback must succeed, got %v", err)
	}
	if want := []string{"reset-failed", "restart", "reset-failed", "restart"}; !reflect.DeepEqual(recorded, want) {
		t.Fatalf("recorded = %v, want %v", recorded, want)
	}
}
