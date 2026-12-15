package selfrestart

import (
	"errors"
	"testing"
	"time"
)

func reset(t *testing.T) {
	t.Helper()
	mu.Lock()
	shared = restarter{delay: defaultDelay}
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		shared = restarter{delay: defaultDelay}
		mu.Unlock()
	})
}

func installWithDelay(supervised func() error, restart func(string), delay time.Duration) {
	Install(supervised, restart)
	mu.Lock()
	shared.delay = delay
	mu.Unlock()
}

func TestRequestRefusesWhenNothingIsInstalled(t *testing.T) {
	reset(t)
	if err := Request("fleet"); err == nil {
		t.Fatal("Request accepted with no service manager installed")
	}
}

func TestRequestRefusesWithTheSupervisorsReason(t *testing.T) {
	reset(t)
	terminal := errors.New("the agent runs in a terminal")
	Install(func() error { return terminal }, func(string) { t.Error("restart ran after a refusal") })
	if err := Request("fleet"); !errors.Is(err, terminal) {
		t.Fatalf("Request = %v, want it to carry %v", err, terminal)
	}
}

func TestRequestRestartsOnceWithTheReason(t *testing.T) {
	reset(t)
	got := make(chan string, 2)
	installWithDelay(func() error { return nil }, func(reason string) { got <- reason }, time.Millisecond)

	if err := Request("fleet: operator"); err != nil {
		t.Fatalf("Request: %v", err)
	}
	select {
	case reason := <-got:
		if reason != "fleet: operator" {
			t.Errorf("reason = %q", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restart never ran")
	}
}

func TestASecondRequestIsRefusedWhileOneIsUnderWay(t *testing.T) {
	reset(t)
	installWithDelay(func() error { return nil }, func(string) {}, time.Hour)

	if err := Request("first"); err != nil {
		t.Fatalf("first Request: %v", err)
	}
	if err := Request("second"); err == nil {
		t.Fatal("second Request accepted while a restart is under way")
	}
}
