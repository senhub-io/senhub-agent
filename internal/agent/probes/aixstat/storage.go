package aixstat

import (
	"fmt"
	"strconv"
	"strings"
)

// Mount is one line of the AIX `mount` command.
type Mount struct {
	Node       string // remote node for NFS, "" for a local mount
	Device     string // "mounted" column
	MountPoint string // "mounted over" column
	VFS        string // e.g. jfs2, procfs, ahafs, nfs3
	Options    string // e.g. "rw,log=/dev/hd8"; "" when absent
}

// ParseMount parses the AIX `mount` output.
func ParseMount(out []byte) []Mount {
	var mounts []Mount
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isStorageDashLine(line) {
			continue
		}

		fields := strings.Fields(trimmed)
		if len(fields) == 0 || fields[0] == "node" {
			continue
		}

		// Local mounts are indented; an NFS mount starts directly with its node.
		node := ""
		if line[0] != ' ' && line[0] != '\t' {
			node = fields[0]
			fields = fields[1:]
		}
		if len(fields) < 3 {
			continue
		}

		mount := Mount{
			Node:       node,
			Device:     fields[0],
			MountPoint: fields[1],
			VFS:        fields[2],
		}
		// Three date fields follow the VFS, then the optional options.
		if len(fields) > 6 {
			mount.Options = strings.Join(fields[6:], " ")
		}
		mounts = append(mounts, mount)
	}
	return mounts
}

func isStorageDashLine(line string) bool {
	hasDash := false
	for _, r := range line {
		switch r {
		case '-':
			hasDash = true
		case ' ', '\t', '\r':
		default:
			return false
		}
	}
	return hasDash
}

// DiskIO is the since-boot transfer total of one disk from `iostat -d`.
type DiskIO struct {
	Name         string
	ReadBytes    uint64 // Kb_read * 1024
	WrittenBytes uint64 // Kb_wrtn * 1024
}

// ParseIostatD parses the since-boot report of `iostat -d`.
func ParseIostatD(out []byte) ([]DiskIO, error) {
	lines := strings.Split(string(out), "\n")
	headerAt := -1
	var header []string
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "Disks:" {
			headerAt = i
			header = fields
			break
		}
	}
	if headerAt < 0 {
		return nil, fmt.Errorf("parse iostat -d: Disks header not found")
	}
	if len(header) < 2 || header[len(header)-2] != "Kb_read" || header[len(header)-1] != "Kb_wrtn" {
		return nil, fmt.Errorf("parse iostat -d: header does not end with Kb_read Kb_wrtn")
	}

	var disks []DiskIO
	for _, line := range lines[headerAt+1:] {
		if strings.TrimSpace(line) == "" {
			break
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || isOpticalDisk(fields[0]) {
			continue
		}

		// "% tm_act" occupies two header tokens but one value, so the transfer
		// columns are reliably located from the end of each data line.
		readKB, err := strconv.ParseUint(fields[len(fields)-2], 10, 64)
		if err != nil {
			continue
		}
		writtenKB, err := strconv.ParseUint(fields[len(fields)-1], 10, 64)
		if err != nil {
			continue
		}
		disks = append(disks, DiskIO{
			Name:         fields[0],
			ReadBytes:    readKB * 1024,
			WrittenBytes: writtenKB * 1024,
		})
	}
	return disks, nil
}

func isOpticalDisk(name string) bool {
	if len(name) < 3 || !strings.HasPrefix(name, "cd") {
		return false
	}
	for _, r := range name[2:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
