package aixstat

import (
	"testing"
	"time"
)

func TestParsePs_Fixture(t *testing.T) {
	processes := ParsePs(readFixture(t, "ps.txt"))
	if len(processes) != 5 {
		t.Fatalf("ParsePs returned %d processes, want 5", len(processes))
	}

	var oracle, init *Process
	for i := range processes {
		switch processes[i].PID {
		case 3014752:
			oracle = &processes[i]
		case 1:
			init = &processes[i]
		}
	}

	if oracle == nil {
		t.Fatal("oracle process (PID 3014752) not found")
	}
	if oracle.User != "oracle" {
		t.Errorf("oracle user = %q, want %q", oracle.User, "oracle")
	}
	if oracle.CPUPercent != 2.4 {
		t.Errorf("oracle CPUPercent = %v, want 2.4", oracle.CPUPercent)
	}
	if oracle.RSSBytes != 524288*1024 {
		t.Errorf("oracle RSSBytes = %d, want %d", oracle.RSSBytes, uint64(524288*1024))
	}
	if oracle.VSZBytes != 98304*1024 {
		t.Errorf("oracle VSZBytes = %d, want %d", oracle.VSZBytes, uint64(98304*1024))
	}
	if oracle.Threads != 1 {
		t.Errorf("oracle Threads = %d, want 1", oracle.Threads)
	}
	if oracle.Elapsed != 2*time.Hour+3*time.Minute+17*time.Second {
		t.Errorf("oracle Elapsed = %v, want 2h3m17s", oracle.Elapsed)
	}
	if oracle.Command != "oracle" {
		t.Errorf("oracle Command = %q, want %q", oracle.Command, "oracle")
	}

	if init == nil {
		t.Fatal("init process (PID 1) not found")
	}
	wantInitElapsed := 23*24*time.Hour + 4*time.Hour + 11*time.Minute + 52*time.Second
	if init.Elapsed != wantInitElapsed {
		t.Errorf("init Elapsed = %v, want %v", init.Elapsed, wantInitElapsed)
	}
}

func TestParseEtime(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{name: "MinutesAndSeconds", value: "00:05", want: 5 * time.Second},
		{name: "LongMinutesAndSeconds", value: "45:09", want: 45*time.Minute + 9*time.Second},
		{name: "HoursMinutesSeconds", value: "02:03:17", want: 2*time.Hour + 3*time.Minute + 17*time.Second},
		{name: "DaysHoursMinutesSeconds", value: "23-04:11:52", want: 23*24*time.Hour + 4*time.Hour + 11*time.Minute + 52*time.Second},
		{name: "NotNumeric", value: "abc", wantErr: true},
		{name: "TooManyFields", value: "1:2:3:4", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseEtime(tt.value)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseEtime(%q) = %v, want an error", tt.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseEtime(%q) returned error: %v", tt.value, err)
			}
			if got != tt.want {
				t.Errorf("ParseEtime(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestCountProcesses_Fixture(t *testing.T) {
	if got := CountProcesses(readFixture(t, "ps.txt")); got != 5 {
		t.Errorf("CountProcesses = %d, want 5", got)
	}
}
