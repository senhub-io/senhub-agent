package postgresql

import (
	"strings"
	"testing"
)

func TestBackendsQuery_DropsBackendTypeBeforePG10(t *testing.T) {
	cases := []struct {
		versionNum int
		wantFilter bool
	}{
		{90624, false},
		{99999, false},
		{100000, true},
		{160001, true},
		{0, true},
	}
	for _, c := range cases {
		got := strings.Contains(backendsQuery(c.versionNum), "backend_type")
		if got != c.wantFilter {
			t.Errorf("versionNum %d: backend_type filter = %v, want %v", c.versionNum, got, c.wantFilter)
		}
		if !c.wantFilter && !strings.Contains(backendsQuery(c.versionNum), "autovacuum") {
			t.Errorf("versionNum %d: autovacuum workers are counted as client backends", c.versionNum)
		}
	}
}
