//go:build windows

package claudesdk

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// npm 的 .cmd 入口必须交给 cmd.exe，不能作为 PE 程序直接启动。
func rpcCommand(binary string, args []string) (*exec.Cmd, error) {
	ext := strings.ToLower(filepath.Ext(binary))
	if ext != ".cmd" && ext != ".bat" {
		return exec.Command(binary, args...), nil
	}
	quoted := make([]string, 0, len(args)+1)
	for _, arg := range append([]string{binary}, args...) {
		if strings.ContainsAny(arg, "\"%\r\n") {
			return nil, fmt.Errorf("Claude Code 批处理入口的路径或参数不能包含双引号、百分号或换行")
		}
		quoted = append(quoted, `"`+arg+`"`)
	}
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /v:off /c "` + strings.Join(quoted, " ") + `"`}
	return cmd, nil
}
