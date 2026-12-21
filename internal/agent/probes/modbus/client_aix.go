//go:build aix

package modbus

import "errors"

var errUnsupportedPlatform = errors.New("modbus probe is not supported on AIX")

func platformSupport() error { return errUnsupportedPlatform }

func newGoburrowClient(_ probeConfig) modbusClient { return unsupportedClient{} }

type unsupportedClient struct{}

func (unsupportedClient) Connect() error { return errUnsupportedPlatform }

func (unsupportedClient) Close() error { return nil }

func (unsupportedClient) ReadHoldingRegisters(_, _ uint16) ([]byte, error) {
	return nil, errUnsupportedPlatform
}
