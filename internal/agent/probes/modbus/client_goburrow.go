//go:build !aix

package modbus

import (
	"fmt"

	modbuslib "github.com/goburrow/modbus"
)

func platformSupport() error { return nil }

// goburrowClientWrapper adapts the goburrow/modbus library to our interface.
type goburrowClientWrapper struct {
	handler *modbuslib.TCPClientHandler
	client  modbuslib.Client
}

func newGoburrowClient(cfg probeConfig) modbusClient {
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	handler := modbuslib.NewTCPClientHandler(addr)
	handler.Timeout = cfg.Timeout
	handler.SlaveId = byte(cfg.UnitID) // #nosec G115 - UnitID is 1-247 by spec
	return &goburrowClientWrapper{
		handler: handler,
		client:  modbuslib.NewClient(handler),
	}
}

func (w *goburrowClientWrapper) Connect() error {
	return w.handler.Connect()
}

func (w *goburrowClientWrapper) Close() error {
	return w.handler.Close()
}

func (w *goburrowClientWrapper) ReadHoldingRegisters(address, quantity uint16) ([]byte, error) {
	return w.client.ReadHoldingRegisters(address, quantity)
}
