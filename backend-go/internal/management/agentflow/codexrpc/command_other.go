//go:build !windows

package codexrpc

import "os/exec"

func rpcCommand(binary string, args []string) (*exec.Cmd, error) {
	return exec.Command(binary, args...), nil
}
