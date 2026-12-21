//go:build aix

package logger

// LogBaseDir returns the agent log directory on AIX.
func LogBaseDir() string {
	return "/var/log/senhub-agent"
}
