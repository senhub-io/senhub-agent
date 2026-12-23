package app

import (
	"fmt"
	"strconv"

	"golang.org/x/sys/windows/registry"
)

func recordHTTPPort(port int) error {
	// The key belongs to the MSI and any user may read it; the wizard's last
	// page runs as that user and cannot read the configuration directory.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Sensor Factory\SenHub Agent`, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return fmt.Errorf("open agent registry key: %w", err)
	}
	defer key.Close()

	if err := key.SetStringValue("HttpPort", strconv.Itoa(port)); err != nil {
		return fmt.Errorf("set HttpPort registry value: %w", err)
	}
	return nil
}
