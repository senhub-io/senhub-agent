//go:build !windows

package app

import "errors"

func recordHTTPPort(int) error {
	return errors.New("only used by the Windows installer")
}
