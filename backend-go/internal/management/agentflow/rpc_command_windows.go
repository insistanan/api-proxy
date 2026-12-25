//go:build windows

package agentflow

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// RPCCommand 启动本机客户端 RPC 进程；Windows 下 npm 的 .cmd/.bat 入口必须交给 cmd.exe，
// 不能作为 PE 程序直接启动。client 只用于参数错误文案，nested 为允许双引号嵌套转义的固定内联参数。
func RPCCommand(binary string, args []string, client string, nested ...string) (*exec.Cmd, error) {
	ext := strings.ToLower(filepath.Ext(binary))
	if ext != ".cmd" && ext != ".bat" {
		return exec.Command(binary, args...), nil
	}
	quoted := make([]string, 0, len(args)+1)
	for _, arg := range append([]string{binary}, args...) {
		if slices.Contains(nested, arg) {
			if strings.ContainsAny(arg, "%\r\n") {
				return nil, fmt.Errorf("%s 批处理入口的内联参数不能包含百分号或换行", client)
			}
			quoted = append(quoted, `"`+strings.ReplaceAll(arg, `"`, `\"`)+`"`)
			continue
		}
		if strings.ContainsAny(arg, "\"%\r\n") {
			return nil, fmt.Errorf("%s 批处理入口的路径或参数不能包含双引号、百分号或换行", client)
		}
		quoted = append(quoted, `"`+arg+`"`)
	}
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /v:off /c "` + strings.Join(quoted, " ") + `"`}
	return cmd, nil
}
