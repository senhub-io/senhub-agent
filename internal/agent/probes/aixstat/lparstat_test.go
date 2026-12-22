package aixstat

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()

	out, err := os.ReadFile(filepath.Join("testdata", name)) // #nosec G304 - fixture under testdata
	if err != nil {
		t.Fatalf("read fixture %q: %v", name, err)
	}
	return out
}

func TestParseLparstat_SharedUncapped(t *testing.T) {
	got, err := ParseLparstat(readFixture(t, "lparstat_shared.txt"))
	if err != nil {
		t.Fatalf("ParseLparstat() error = %v", err)
	}

	if got.Type != "shared" {
		t.Errorf("Type = %q, want %q", got.Type, "shared")
	}
	if got.Mode != "uncapped" {
		t.Errorf("Mode = %q, want %q", got.Mode, "uncapped")
	}
	if got.SMT != 4 {
		t.Errorf("SMT = %d, want 4", got.SMT)
	}
	if got.LCPU != 16 {
		t.Errorf("LCPU = %d, want 16", got.LCPU)
	}
	if got.MemMB != 32768 {
		t.Errorf("MemMB = %v, want 32768", got.MemMB)
	}
	if !got.HasPoolSize || got.PoolSize != 24 {
		t.Errorf("PoolSize = %v (present %t), want 24 (present true)", got.PoolSize, got.HasPoolSize)
	}
	if !got.HasEntitlement || got.Entitlement != 2.00 {
		t.Errorf("Entitlement = %v (present %t), want 2.00 (present true)", got.Entitlement, got.HasEntitlement)
	}

	wantColumns := map[string]float64{
		"%user": 12.4,
		"%sys":  4.1,
		"%wait": 0.8,
		"%idle": 82.7,
		"physc": 0.61,
		"%entc": 30.5,
		"lbusy": 9.8,
		"app":   18.42,
		"vcsw":  2214,
		"phint": 3,
	}
	if !reflect.DeepEqual(got.Columns, wantColumns) {
		t.Errorf("Columns = %#v, want %#v", got.Columns, wantColumns)
	}
}

func TestParseLparstat_DedicatedCapped(t *testing.T) {
	got, err := ParseLparstat(readFixture(t, "lparstat_dedicated.txt"))
	if err != nil {
		t.Fatalf("ParseLparstat() error = %v", err)
	}

	if got.Type != "dedicated" {
		t.Errorf("Type = %q, want %q", got.Type, "dedicated")
	}
	if got.Mode != "capped" {
		t.Errorf("Mode = %q, want %q", got.Mode, "capped")
	}
	if got.SMT != 8 || got.LCPU != 32 || got.MemMB != 65536 {
		t.Errorf("SMT/LCPU/MemMB = %d/%d/%v, want 8/32/65536", got.SMT, got.LCPU, got.MemMB)
	}
	if got.HasEntitlement {
		t.Errorf("HasEntitlement = true, want false; entitlement = %v", got.Entitlement)
	}
	if got.HasPoolSize {
		t.Errorf("HasPoolSize = true, want false; pool size = %v", got.PoolSize)
	}
	if _, ok := got.Columns["physc"]; ok {
		t.Errorf("Columns contains physc = %v, want it absent", got.Columns["physc"])
	}

	wantColumns := map[string]float64{
		"%user": 3.2,
		"%sys":  1.0,
		"%wait": 0.1,
		"%idle": 95.7,
	}
	if !reflect.DeepEqual(got.Columns, wantColumns) {
		t.Errorf("Columns = %#v, want %#v", got.Columns, wantColumns)
	}
}

func TestParseLparstat_DedicatedDonating(t *testing.T) {
	got, err := ParseLparstat(readFixture(t, "lparstat_donating.txt"))
	if err != nil {
		t.Fatalf("ParseLparstat() error = %v", err)
	}

	if got.Type != "dedicated" {
		t.Errorf("Type = %q, want %q", got.Type, "dedicated")
	}
	if got.Mode != "donating" {
		t.Errorf("Mode = %q, want %q", got.Mode, "donating")
	}
	if got.Columns["physc"] != 0.95 {
		t.Errorf("Columns[physc] = %v, want 0.95", got.Columns["physc"])
	}
	if got.Columns["vcsw"] != 410 {
		t.Errorf("Columns[vcsw] = %v, want 410", got.Columns["vcsw"])
	}
	if got.HasEntitlement {
		t.Errorf("HasEntitlement = true, want false")
	}
}

func TestParseLparstat_Errors(t *testing.T) {
	tests := []struct {
		name string
		out  string
	}{
		{
			name: "empty input",
			out:  "",
		},
		{
			name: "missing system configuration",
			out:  "%user %sys\n----- -----\n 1.0 2.0\n",
		},
		{
			name: "missing values line",
			out: "System configuration: type=Shared mode=Uncapped smt=4 lcpu=16 mem=32768MB\n\n" +
				"%user %sys\n----- -----\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseLparstat([]byte(tt.out)); err == nil {
				t.Fatal("ParseLparstat() error = nil, want an error")
			}
		})
	}
}

func TestParseLparstatInfo_SharedUncapped(t *testing.T) {
	got, err := ParseLparstatInfo(readFixture(t, "lparstat_i_shared.txt"))
	if err != nil {
		t.Fatalf("ParseLparstatInfo() error = %v", err)
	}

	if got.PartitionName != "lpar-test-01" {
		t.Errorf("PartitionName = %q, want %q", got.PartitionName, "lpar-test-01")
	}
	if got.PartitionNumber != 7 {
		t.Errorf("PartitionNumber = %d, want 7", got.PartitionNumber)
	}
	if got.Type != "Shared-SMT-4" {
		t.Errorf("Type = %q, want %q", got.Type, "Shared-SMT-4")
	}
	if got.Mode != "Uncapped" {
		t.Errorf("Mode = %q, want %q", got.Mode, "Uncapped")
	}
	if !got.HasEntitledCapacity || got.EntitledCapacity != 2.0 {
		t.Errorf("EntitledCapacity = %v (present %t), want 2.0 (present true)", got.EntitledCapacity, got.HasEntitledCapacity)
	}
	if !got.HasOnlineVirtualCPUs || got.OnlineVirtualCPUs != 4 {
		t.Errorf("OnlineVirtualCPUs = %d (present %t), want 4 (present true)", got.OnlineVirtualCPUs, got.HasOnlineVirtualCPUs)
	}
	if !got.HasOnlineMemoryMB || got.OnlineMemoryMB != 32768 {
		t.Errorf("OnlineMemoryMB = %v (present %t), want 32768 (present true)", got.OnlineMemoryMB, got.HasOnlineMemoryMB)
	}
	if got.Fields["Unallocated Variable Memory Capacity Weight"] != "-" {
		t.Errorf("Fields[Unallocated Variable Memory Capacity Weight] = %q, want %q",
			got.Fields["Unallocated Variable Memory Capacity Weight"], "-")
	}
	if got.Fields["Shared Pool ID"] != "0" {
		t.Errorf("Fields[Shared Pool ID] = %q, want %q", got.Fields["Shared Pool ID"], "0")
	}
}

func TestParseLparstatInfo_DedicatedCapped(t *testing.T) {
	got, err := ParseLparstatInfo(readFixture(t, "lparstat_i_dedicated.txt"))
	if err != nil {
		t.Fatalf("ParseLparstatInfo() error = %v", err)
	}

	if got.PartitionNumber != 3 {
		t.Errorf("PartitionNumber = %d, want 3", got.PartitionNumber)
	}
	if got.Type != "Dedicated-SMT-8" {
		t.Errorf("Type = %q, want %q", got.Type, "Dedicated-SMT-8")
	}
	if got.Mode != "Capped" {
		t.Errorf("Mode = %q, want %q", got.Mode, "Capped")
	}
	if !got.HasEntitledCapacity || got.EntitledCapacity != 4.0 {
		t.Errorf("EntitledCapacity = %v (present %t), want 4.0 (present true)", got.EntitledCapacity, got.HasEntitledCapacity)
	}
	if !got.HasOnlineVirtualCPUs || got.OnlineVirtualCPUs != 4 {
		t.Errorf("OnlineVirtualCPUs = %d (present %t), want 4 (present true)", got.OnlineVirtualCPUs, got.HasOnlineVirtualCPUs)
	}
	if !got.HasOnlineMemoryMB || got.OnlineMemoryMB != 65536 {
		t.Errorf("OnlineMemoryMB = %v (present %t), want 65536 (present true)", got.OnlineMemoryMB, got.HasOnlineMemoryMB)
	}
	if got.Fields["Shared Pool ID"] != "-" {
		t.Errorf("Fields[Shared Pool ID] = %q, want %q", got.Fields["Shared Pool ID"], "-")
	}
}

func TestParseLparstatInfo_ErrorsAndAbsentValues(t *testing.T) {
	t.Run("no fields", func(t *testing.T) {
		if _, err := ParseLparstatInfo([]byte("not a key value line\n\n")); err == nil {
			t.Fatal("ParseLparstatInfo() error = nil, want an error")
		}
	})

	t.Run("dash makes typed values absent", func(t *testing.T) {
		got, err := ParseLparstatInfo([]byte("Partition Number : -\nEntitled Capacity : -\nOnline Virtual CPUs : -\nOnline Memory : -\n"))
		if err != nil {
			t.Fatalf("ParseLparstatInfo() error = %v", err)
		}
		if got.PartitionNumber != 0 || got.HasEntitledCapacity || got.HasOnlineVirtualCPUs || got.HasOnlineMemoryMB {
			t.Errorf("typed values = %+v, want zero values with optional fields absent", got)
		}
		if got.Fields["Online Memory"] != "-" {
			t.Errorf("Fields[Online Memory] = %q, want %q", got.Fields["Online Memory"], "-")
		}
	})
}
