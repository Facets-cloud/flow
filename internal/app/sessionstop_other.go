//go:build !darwin && !linux

package app

import (
	"errors"
	"time"
)

var errStopUnsupported = errors.New("verified session stop is supported on macOS and Linux")

func stopProcessStart(int) (time.Time, error) {
	return time.Time{}, errStopUnsupported
}

func signalStopProcess(stopIdentity) error {
	return errStopUnsupported
}
