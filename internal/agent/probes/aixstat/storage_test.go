package aixstat

import "testing"

func TestParseMount_AIXLocalAndNFS(t *testing.T) {
	mounts := ParseMount(readFixture(t, "mount.txt"))
	if len(mounts) != 12 {
		t.Fatalf("ParseMount returned %d mounts, want 12", len(mounts))
	}

	tests := []struct {
		name       string
		mountPoint string
		want       Mount
	}{
		{
			name:       "first local mount",
			mountPoint: "/",
			want: Mount{
				Device:     "/dev/hd4",
				MountPoint: "/",
				VFS:        "jfs2",
				Options:    "rw,log=/dev/hd8",
			},
		},
		{
			name:       "procfs",
			mountPoint: "/proc",
			want: Mount{
				Device:     "/proc",
				MountPoint: "/proc",
				VFS:        "procfs",
				Options:    "rw",
			},
		},
		{
			name:       "livedump mount point",
			mountPoint: "/var/adm/ras/livedump",
			want: Mount{
				Device:     "/dev/livedump",
				MountPoint: "/var/adm/ras/livedump",
				VFS:        "jfs2",
				Options:    "rw,log=/dev/hd8",
			},
		},
		{
			name:       "NFS mount",
			mountPoint: "/backup",
			want: Mount{
				Node:       "nfs-srv",
				Device:     "/export/backup",
				MountPoint: "/backup",
				VFS:        "nfs3",
				Options:    "bg,hard,intr,vers=3",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, got := range mounts {
				if got.MountPoint == tt.mountPoint {
					if got != tt.want {
						t.Errorf("mount %q = %+v, want %+v", tt.mountPoint, got, tt.want)
					}
					return
				}
			}
			t.Errorf("mount point %q not found", tt.mountPoint)
		})
	}
}

func TestParseIostatD_SkipsOpticalDisks(t *testing.T) {
	disks, err := ParseIostatD(readFixture(t, "iostat_d.txt"))
	if err != nil {
		t.Fatalf("ParseIostatD returned error: %v", err)
	}
	if len(disks) != 3 {
		t.Fatalf("ParseIostatD returned %d disks, want 3 (cd0 skipped)", len(disks))
	}

	tests := []struct {
		name string
		want DiskIO
	}{
		{
			name: "hdisk0",
			want: DiskIO{
				Name:         "hdisk0",
				ReadBytes:    18233012 * 1024,
				WrittenBytes: 41290877 * 1024,
			},
		},
		{
			name: "hdisk1",
			want: DiskIO{
				Name:         "hdisk1",
				ReadBytes:    512339120 * 1024,
				WrittenBytes: 398812004 * 1024,
			},
		},
		{
			name: "hdisk2",
			want: DiskIO{
				Name:         "hdisk2",
				ReadBytes:    1024 * 1024,
				WrittenBytes: 0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, got := range disks {
				if got.Name == tt.name {
					if got != tt.want {
						t.Errorf("disk %q = %+v, want %+v", tt.name, got, tt.want)
					}
					return
				}
			}
			t.Errorf("disk %q not found", tt.name)
		})
	}

	for _, disk := range disks {
		if disk.Name == "cd0" {
			t.Error("optical disk cd0 was not skipped")
		}
	}
}
