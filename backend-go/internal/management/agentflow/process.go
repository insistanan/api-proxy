package agentflow

import (
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
)

// StartProcess 建立本机客户端的 stdin/stdout 管道并启动进程；启动失败时关闭已建立的管道。
func StartProcess(cmd *exec.Cmd) (io.WriteCloser, io.Reader, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, nil, err
	}
	return stdin, stdout, nil
}

// TerminateProcess 结束本机客户端子进程；进程已退出时忽略，其他失败只记录日志。
func TerminateProcess(cmd *exec.Cmd, component string) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		log.Printf("[AgentFlow][%s] 结束子进程失败: %v", component, err)
	}
}
