package app

import (
	"runtime"
	"testing"
)

func TestSupervisedLinuxNeedsSystemd(t *testing.T) {
	if runtime.GOOS != "linux" {
		if err := supervisedLinux(); err == nil {
			t.Fatal("a restart was accepted outside Linux")
		}
		return
	}
	t.Setenv("INVOCATION_ID", "")
	if err := supervisedLinux(); err == nil {
		t.Error("a restart was accepted outside systemd")
	}
	t.Setenv("INVOCATION_ID", "4f2a")
	if err := supervisedLinux(); err != nil {
		t.Errorf("a restart under systemd was refused: %v", err)
	}
}

func TestSupervisedWindowsServiceNeedsTheRecoveryAction(t *testing.T) {
	if err := supervisedWindowsService(false)(); err == nil {
		t.Error("a restart was accepted without the recovery action")
	}
	if err := supervisedWindowsService(true)(); err != nil {
		t.Errorf("a restart with the recovery action was refused: %v", err)
	}
}

func TestShutdownRunsOnceWhenAStopAndARestartCross(t *testing.T) {
	prg := &program{}
	prg.stopOnce.Do(func() {})
	if prg.shutdown() {
		t.Fatal("a second shutdown ran after a stop: the restart would override the operator's stop")
	}
}
