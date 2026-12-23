//go:build !windows

package pirpc

import "os/exec"

func rpcCommand(binary string, args []string) (*exec.Cmd, error) {
	return exec.Command(binary, args...), nil
}
