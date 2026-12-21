//go:build aix

package cliArgs

func canonicalConfigPathForOS() string {
	return "/etc/senhub-agent/agent.yaml"
}
