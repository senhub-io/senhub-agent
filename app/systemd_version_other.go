//go:build !linux

package app

func hostSystemdVersion() int { return 0 }

func printSyscallFilterNotice() {}
