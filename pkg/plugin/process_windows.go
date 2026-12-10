//go:build windows

package plugin

import (
	"os"
	"os/exec"
)

func configureProcess(cmd *exec.Cmd) {}

func signalTerminate(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}

func signalKill(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}
