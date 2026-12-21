package app

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func fakeRestarter(pids []string, exe string) (*serviceRestarter, *int) {
	restarts := 0
	i := 0
	r := &serviceRestarter{
		installed: func() bool { return true },
		isActive:  func() bool { return true },
		mainPID: func() string {
			p := pids[min(i, len(pids)-1)]
			i++
			return p
		},
		restart: func() error { restarts++; return nil },
		exePath: func(string) (string, error) { return exe, nil },
		version: func(string) string { return "Version: 0.6.1 (commit: abc)\n" },
		wait:    time.Second,
		poll:    time.Millisecond,
	}
	return r, &restarts
}

func TestServiceRestarter_RunsTheNewBinary(t *testing.T) {
	r, restarts := fakeRestarter([]string{"100", "100", "200"}, "/usr/local/bin/senhub-agent")
	line, err := r.run()
	if err != nil || *restarts != 1 {
		t.Fatalf("got %q, %v, %d restarts", line, err, *restarts)
	}
	if !strings.Contains(line, "0.6.1") {
		t.Errorf("the line must say which version now runs: %q", line)
	}
}

func TestServiceRestarter_RefusesADeletedBinary(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200"}, "/usr/local/bin/.senhub-agent.old (deleted)")
	if _, err := r.run(); err == nil {
		t.Fatal("a service still running the deleted binary must fail the update")
	}
}

func TestServiceRestarter_NothingToRestart(t *testing.T) {
	r, restarts := fakeRestarter([]string{"100"}, "x")
	r.isActive = func() bool { return false }
	if line, err := r.run(); line != "" || err != nil || *restarts != 0 {
		t.Errorf("a stopped service is left alone, got %q, %v, %d", line, err, *restarts)
	}
	r.installed = func() bool { return false }
	if line, err := r.run(); line != "" || err != nil {
		t.Errorf("no installed unit, nothing to do, got %q, %v", line, err)
	}
}

func TestServiceRestarter_TimesOut(t *testing.T) {
	r, _ := fakeRestarter([]string{"100"}, "x")
	r.wait = 20 * time.Millisecond
	if _, err := r.run(); err == nil {
		t.Fatal("a service that keeps its old process must be reported")
	}
	r2, _ := fakeRestarter([]string{"100", "200"}, "x")
	r2.restart = func() error { return errors.New("unit failed") }
	if _, err := r2.run(); err == nil {
		t.Fatal("a failed restart must be reported")
	}
}

func TestServiceRestarter_StableDuringSettle(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200"}, "/usr/local/bin/senhub-agent")
	r.settle = 30 * time.Millisecond
	if _, err := r.run(); err != nil {
		t.Fatalf("a service that stays up with the same PID must pass the settle window: %v", err)
	}
}

func TestServiceRestarter_AdoptsANewPIDOnTheSameBinary(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200", "300"}, "/usr/local/bin/senhub-agent")
	r.settle = 20 * time.Millisecond
	if _, err := r.run(); err != nil {
		t.Fatalf("a restart by another actor on the same binary must be adopted: %v", err)
	}
}

func TestServiceRestarter_PIDChangesToAnotherBinaryDuringSettle(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200", "300"}, "/usr/local/bin/senhub-agent")
	r.settle = time.Second
	r.exePath = func(pid string) (string, error) {
		if pid == "300" {
			return "/usr/bin/something-else", nil
		}
		return "/usr/local/bin/senhub-agent", nil
	}
	_, err := r.run()
	if err == nil || !strings.Contains(err.Error(), "instead of") {
		t.Fatalf("a PID change to another binary must fail, got %v", err)
	}
}

func TestServiceRestarter_SurvivesABriefStopDuringSettle(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200"}, "/usr/local/bin/senhub-agent")
	r.settle = 30 * time.Millisecond
	calls := 0
	r.isActive = func() bool {
		calls++
		return calls != 3
	}
	if _, err := r.run(); err != nil {
		t.Fatalf("a brief stop followed by an active service on the same binary must pass settle: %v", err)
	}
}

func TestServiceRestarter_StaysStoppedDuringSettle(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200"}, "/usr/local/bin/senhub-agent")
	r.settle = 20 * time.Millisecond
	calls := 0
	r.isActive = func() bool {
		calls++
		return calls <= 2
	}
	_, err := r.run()
	if err == nil || !strings.Contains(err.Error(), "stopped within") {
		t.Fatalf("a service that stays inactive must fail with 'stopped within', got %v", err)
	}
}

func TestServiceRestarter_TooManyPIDChangesDuringSettle(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200", "300", "400", "500", "600"}, "/usr/local/bin/senhub-agent")
	r.settle = time.Second
	_, err := r.run()
	if err == nil || !strings.Contains(err.Error(), "restarted") {
		t.Fatalf("more than %d PID changes must fail, got %v", maxPIDAdoptions, err)
	}
}

// The restore after a failed start must start a service the crash left
// stopped; an ordinary restart still leaves a stopped service alone.
func TestServiceRestarter_StartsAStoppedServiceWhenAsked(t *testing.T) {
	r, restarts := fakeRestarter([]string{"0", "300"}, "/usr/local/bin/senhub-agent")
	started := false
	r.isActive = func() bool { return started }
	r.restart = func() error { *restarts++; started = true; return nil }
	r.startIfStopped = true
	line, err := r.run()
	if err != nil || *restarts != 1 || !strings.Contains(line, "0.6.1") {
		t.Fatalf("a stopped service must be started when asked, got %q, %v, %d restarts", line, err, *restarts)
	}
}

func TestServiceRestarter_RetriesAPIDThatVanishesBeforeItsBinaryIsRead(t *testing.T) {
	r, _ := fakeRestarter([]string{"100", "200", "300"}, "/usr/local/bin/senhub-agent")
	r.settle = 20 * time.Millisecond
	reads := 0
	r.exePath = func(pid string) (string, error) {
		reads++
		if reads == 2 {
			return "", errors.New("no such process")
		}
		return "/usr/local/bin/senhub-agent", nil
	}
	if _, err := r.run(); err != nil {
		t.Fatalf("a PID that vanishes before its binary is read must be probed again, got %v", err)
	}
}
