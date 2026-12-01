//go:build !windows

package plugins

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

func runProcess(_ context.Context, command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
	err := command.Run()
	if command.Process != nil {
		killErr := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if !errors.Is(killErr, syscall.ESRCH) {
			err = errors.Join(err, killErr)
		}
	}
	return err
}
