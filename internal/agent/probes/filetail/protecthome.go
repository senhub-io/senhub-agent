package filetail

import (
	"os"
	"path"
	"strings"
)

// ProtectHomeFix is the operator action that exposes the hidden directories.
const ProtectHomeFix = "add a drop-in (systemctl edit senhub-agent) with [Service] ProtectHome=read-only, then restart"

var protectHomePrefixes = []string{"/home", "/root", "/run/user"}

// HiddenByProtectHome returns the directory that the packaged systemd unit
// (ProtectHome=true) makes invisible to the agent and that p sits under.
// p may be a glob: only its leading directories matter.
func HiddenByProtectHome(p string) (string, bool) {
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	clean := path.Clean(p)
	for _, prefix := range protectHomePrefixes {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return prefix, true
		}
	}
	return "", false
}

// hiddenFromAgent reports whether p sits under a directory ProtectHome hides
// AND this process cannot see it.
func hiddenFromAgent(p string, stat func(string) (os.FileInfo, error), glob func(string) ([]string, error)) (string, bool) {
	dir, ok := HiddenByProtectHome(p)
	if !ok {
		return "", false
	}
	clean := path.Clean(p)
	var fixed string
	if hasGlobMeta(clean) {
		if matches, err := glob(clean); err == nil && len(matches) > 0 {
			return "", false
		}
		fixed = fixedDir(clean)
	} else {
		if _, err := stat(clean); err == nil {
			return "", false
		}
		fixed = path.Dir(clean)
	}
	if _, err := stat(fixed); err != nil {
		return dir, true
	}
	if fixed != dir {
		return "", false
	}
	return dir, true
}

func fixedDir(p string) string {
	elems := strings.Split(p, "/")
	fixed := ""
	for _, e := range elems {
		if e == "" {
			continue
		}
		if hasGlobMeta(e) {
			break
		}
		fixed += "/" + e
	}
	if fixed == "" {
		fixed = "/"
	}
	return fixed
}
