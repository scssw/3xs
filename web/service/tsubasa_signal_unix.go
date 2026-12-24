//go:build !windows

package service

import (
	"os"
	"syscall"
)

func sendTsubasaReloadSignal(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Signal(syscall.SIGHUP)
}
