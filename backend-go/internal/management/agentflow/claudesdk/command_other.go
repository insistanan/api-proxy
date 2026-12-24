//go:build !windows

package claudesdk

import "os/exec"

func rpcCommand(binary string, args []string) (*exec.Cmd, error) {
	return exec.Command(binary, args...), nil
}
