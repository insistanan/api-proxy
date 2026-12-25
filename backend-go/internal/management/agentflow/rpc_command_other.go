//go:build !windows

package agentflow

import "os/exec"

// RPCCommand 启动本机客户端 RPC 进程；非 Windows 平台直接执行程序。
func RPCCommand(binary string, args []string, _ string, _ ...string) (*exec.Cmd, error) {
	return exec.Command(binary, args...), nil
}
