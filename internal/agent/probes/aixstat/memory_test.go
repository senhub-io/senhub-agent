package aixstat

import "testing"

func TestParseCountList_VMStatFixtures(t *testing.T) {
	tests := []struct {
		name     string
		fixture  string
		expected map[string]float64
	}{
		{
			name:    "statistics",
			fixture: "vmstat_s.txt",
			expected: map[string]float64{
				"cpu context switches":        381026874,
				"device interrupts":           27740110,
				"total address trans. faults": 12586405,
				"paging space page outs":      42,
			},
		},
		{
			name:    "virtual memory",
			fixture: "vmstat_v.txt",
			expected: map[string]float64{
				"memory pages":       8388608,
				"free pages":         371222,
				"file pages":         3114822,
				"numperm percentage": 38.6,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCountList(readFixture(t, tt.fixture))
			if err != nil {
				t.Fatalf("ParseCountList() error = %v", err)
			}
			for key, want := range tt.expected {
				value, ok := got[key]
				if !ok {
					t.Errorf("ParseCountList() missing key %q", key)
					continue
				}
				if value != want {
					t.Errorf("ParseCountList()[%q] = %v, want %v", key, value, want)
				}
			}
		})
	}
}

func TestParseSvmonG_Fixtures(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		want    Svmon
	}{
		{
			name:    "kilobytes with available memory",
			fixture: "svmon_g_kb.txt",
			want: Svmon{
				Size:         33554432 * 1024,
				Inuse:        32069540 * 1024,
				Free:         1484892 * 1024,
				Pin:          6013700 * 1024,
				Virtual:      14318212 * 1024,
				Available:    18221036 * 1024,
				HasAvailable: true,
				PgSpaceSize:  8388608 * 1024,
				PgSpaceInuse: 84724 * 1024,
				Work:         14318212 * 1024,
				Pers:         0,
				Clnt:         17751328 * 1024,
			},
		},
		{
			name:    "four kilobyte pages without available memory",
			fixture: "svmon_g_pages.txt",
			want: Svmon{
				Size:         1048576 * PageSize,
				Inuse:        917504 * PageSize,
				Free:         131072 * PageSize,
				Pin:          262144 * PageSize,
				Virtual:      524288 * PageSize,
				HasAvailable: false,
				PgSpaceSize:  524288 * PageSize,
				PgSpaceInuse: 2048 * PageSize,
				Work:         524288 * PageSize,
				Pers:         65536 * PageSize,
				Clnt:         327680 * PageSize,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSvmonG(readFixture(t, tt.fixture))
			if err != nil {
				t.Fatalf("ParseSvmonG() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("ParseSvmonG() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseSvmonG_UnsupportedUnit(t *testing.T) {
	if _, err := ParseSvmonG([]byte("Unit: auto\n")); err == nil {
		t.Fatal("ParseSvmonG() error = nil, want unsupported unit error")
	}
}

func TestParseLspsS_Fixtures(t *testing.T) {
	tests := []struct {
		name            string
		fixture         string
		wantTotalBytes  uint64
		wantUsedPercent float64
	}{
		{
			name:            "megabytes",
			fixture:         "lsps_s.txt",
			wantTotalBytes:  8192 * 1024 * 1024,
			wantUsedPercent: 2,
		},
		{
			name:            "gigabytes",
			fixture:         "lsps_s_gb.txt",
			wantTotalBytes:  16 * 1024 * 1024 * 1024,
			wantUsedPercent: 12,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseLspsS(readFixture(t, tt.fixture))
			if err != nil {
				t.Fatalf("ParseLspsS() error = %v", err)
			}
			if got.TotalBytes != tt.wantTotalBytes {
				t.Errorf("ParseLspsS() TotalBytes = %d, want %d", got.TotalBytes, tt.wantTotalBytes)
			}
			if got.UsedPercent != tt.wantUsedPercent {
				t.Errorf("ParseLspsS() UsedPercent = %v, want %v", got.UsedPercent, tt.wantUsedPercent)
			}
		})
	}
}
