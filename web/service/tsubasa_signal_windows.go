//go:build windows

package service

import (
	"errors"
	"os"
)

func sendTsubasaReloadSignal(_ *os.Process) error {
	return errors.New("SIGHUP not supported on windows")
}
