//go:build !windows

package logicaldisk

import (
	"context"
	"fmt"
	"time"

	"senhub-agent.go/internal/agent/probes/aixstat"
	"senhub-agent.go/internal/agent/services/data_store"
	"senhub-agent.go/internal/agent/tags"
)

// aixMounts converts the AIX mount list. Remote mounts (Node != "") keep "node:device" as device.
func aixMounts(ms []aixstat.Mount) []mountInfo {
	mounts := make([]mountInfo, 0, len(ms))
	for _, m := range ms {
		device := m.Device
		if m.Node != "" {
			device = m.Node + ":" + m.Device
		}
		mounts = append(mounts, mountInfo{
			device:     device,
			mountpoint: m.MountPoint,
			fstype:     m.VFS,
			statPath:   m.MountPoint,
		})
	}
	return mounts
}

// getMountPointsAIX lists the mounts with the AIX mount command; AIX has no /proc/self/mountinfo.
func (c *unixLogicalDiskCollector) getMountPointsAIX() ([]mountInfo, error) {
	run := c.runAIX
	if run == nil {
		run = aixstat.ExecRunner(aixstat.DefaultTimeout)
	}

	ctx, cancel := context.WithTimeout(context.Background(), aixstat.DefaultTimeout)
	defer cancel()

	out, err := run(ctx, "mount")
	if err != nil {
		return nil, fmt.Errorf("listing mounts: %w", err)
	}
	return aixMounts(aixstat.ParseMount(out)), nil
}

// aixDiskIOPoints turns the since-boot totals of iostat into the Linux metric names. iostat gives no
// cumulative operation count nor busy time, so only the byte counters are reported.
func aixDiskIOPoints(disks []aixstat.DiskIO, base []tags.Tag, ts time.Time) []data_store.DataPoint {
	points := make([]data_store.DataPoint, 0, len(disks)*2)
	for _, disk := range disks {
		readTags := make([]tags.Tag, 0, len(base)+1)
		readTags = append(readTags, base...)
		readTags = append(readTags, tags.Tag{Key: "device", Value: disk.Name})
		points = append(points, data_store.DataPoint{
			Name:      "diskio_read_bytes",
			Timestamp: ts,
			Value:     float64(disk.ReadBytes),
			Tags:      readTags,
		})

		writeTags := make([]tags.Tag, 0, len(base)+1)
		writeTags = append(writeTags, base...)
		writeTags = append(writeTags, tags.Tag{Key: "device", Value: disk.Name})
		points = append(points, data_store.DataPoint{
			Name:      "diskio_write_bytes",
			Timestamp: ts,
			Value:     float64(disk.WrittenBytes),
			Tags:      writeTags,
		})
	}
	return points
}
