package auto_update

import (
	"strconv"
	"strings"
)

func msiVersionMatches(productVersion, requested string) bool {
	productVersion = strings.TrimSpace(productVersion)
	requested = strings.TrimSpace(requested)

	requested = strings.TrimPrefix(requested, "v")
	if i := strings.IndexAny(requested, "-+"); i >= 0 {
		requested = requested[:i]
	}

	pf := strings.Split(productVersion, ".")
	rf := strings.Split(requested, ".")
	if len(rf) != 3 || len(pf) < 3 {
		return false
	}
	if len(pf) == 4 {
		if pf[3] != "0" {
			return false
		}
	} else if len(pf) != 3 {
		return false
	}

	for i := 0; i < 3; i++ {
		pn, err := strconv.Atoi(pf[i])
		if err != nil {
			return false
		}
		rn, err := strconv.Atoi(rf[i])
		if err != nil {
			return false
		}
		if pn != rn {
			return false
		}
	}
	return true
}
