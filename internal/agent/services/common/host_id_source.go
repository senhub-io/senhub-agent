package common

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// HostIDCandidates returns every host id the agent could have derived on this
// machine, most authoritative first, and whether that list is complete. A
// non-root process cannot read the DMI product UUID, so a service and a
// root-run doctor may each derive a different id from the same machine;
// comparing a recorded identity against only one of them reports a copy that
// was never made.
func HostIDCandidates() (ids []string, complete bool) {
	sys := os.Getenv("HOST_SYS")
	if sys == "" {
		sys = "/sys"
	}
	etc := os.Getenv("HOST_ETC")
	if etc == "" {
		etc = "/etc"
	}
	return hostIDCandidatesFrom(
		filepath.Join(sys, "class/dmi/id/product_uuid"),
		filepath.Join(etc, "machine-id"),
		runtime.GOOS,
	)
}

func hostIDCandidatesFrom(productUUIDPath, machineIDPath string, goos string) (ids []string, complete bool) {
	if validConfiguredHostID(normalizeHostID(os.Getenv("SENHUB_HOST_ID"))) {
		return []string{effectiveHostID("")}, true
	}
	if goos != "linux" {
		info, err := cachedHostInfo()
		if err != nil {
			return nil, false
		}
		return []string{effectiveHostID(info.HostID)}, true
	}
	complete = true
	if product, err := firstLine(productUUIDPath); err != nil {
		if !os.IsNotExist(err) {
			complete = false
		}
	} else if product != "" {
		ids = append(ids, strings.ToLower(product))
	}
	if machine, err := firstLine(machineIDPath); err == nil && len(machine) == 32 {
		formatted := strings.ToLower(machine[0:8] + "-" + machine[8:12] + "-" + machine[12:16] + "-" + machine[16:20] + "-" + machine[20:32])
		if !containsString(ids, formatted) {
			ids = append(ids, formatted)
		}
	}
	if len(ids) == 0 && complete {
		if info, err := cachedHostInfo(); err == nil && info.HostID != "" {
			ids = append(ids, effectiveHostID(info.HostID))
		}
	}
	return ids, complete
}

func firstLine(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	line := string(data)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	return strings.TrimSpace(line), nil
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// HostIDFromConfiguration reports whether id was set by the deployment
// through SENHUB_HOST_ID rather than derived from the machine. The
// container entrypoint writes that value where the OS keeps its machine
// id, so from here on it is indistinguishable from a derived one; saying
// where it came from is what makes two hosts sharing a copied value
// diagnosable instead of a mystery.
func HostIDFromConfiguration(id string) bool {
	configured := normalizeHostID(os.Getenv("SENHUB_HOST_ID"))
	return configured != "" && configured == normalizeHostID(id)
}

// DegenerateHostID reports an identity no machine derives by chance: fewer
// than four distinct hexadecimal digits (all zeros, all f's), or a run of
// at least sixteen ascending steps, which is what an example value such as
// 01234567-89ab-cdef-0123-456789abcdef looks like. Every host carrying
// one merges with every other host carrying it, silently. It is judged on
// its shape rather than against a list, since the next example value
// will not be on any list.
func DegenerateHostID(id string) bool {
	h := normalizeHostID(id)
	if len(h) != 32 {
		return false
	}
	distinct := map[rune]bool{}
	ascending := 0
	for i, r := range h {
		distinct[r] = true
		if i > 0 && hexValue(r) == (hexValue(rune(h[i-1]))+1)%16 {
			ascending++
		}
	}
	return len(distinct) < 4 || ascending >= 16
}

// effectiveHostID is the host identity the agent reports: SENHUB_HOST_ID
// when the deployment set a usable one, the identity derived from the
// machine otherwise. The container entrypoint used to be the only reader
// of the variable, writing it where the OS keeps its machine id; but the
// derivation prefers the DMI product UUID whenever it is readable, which a
// root process in a container can do, so containers on one VM all came
// back as that VM. The configured value is rendered the way the derivation
// renders a machine id (lowercase, dashed 8-4-4-4-12), so a host keeps the
// same identity whichever way it was deployed.
func effectiveHostID(derived string) string {
	if c := normalizeHostID(os.Getenv("SENHUB_HOST_ID")); validConfiguredHostID(c) {
		return c[0:8] + "-" + c[8:12] + "-" + c[12:16] + "-" + c[16:20] + "-" + c[20:32]
	}
	return lowerHostID(derived)
}

// validConfiguredHostID accepts 32 hexadecimal digits that are not an
// example or blank value. A rejected value falls back to the derived
// identity; the entity detector names it at start.
func validConfiguredHostID(h string) bool {
	if len(h) != 32 {
		return false
	}
	for _, r := range h {
		if hexValue(r) < 0 {
			return false
		}
	}
	return !DegenerateHostID(h)
}

func normalizeHostID(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "-", ""))
}

func hexValue(r rune) int {
	switch {
	case r >= '0' && r <= '9':
		return int(r - '0')
	case r >= 'a' && r <= 'f':
		return int(r-'a') + 10
	}
	return -100
}
