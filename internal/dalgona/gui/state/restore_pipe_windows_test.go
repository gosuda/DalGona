//go:build windows

package state

import "errors"

func makePipe(string) error { return errors.ErrUnsupported }
