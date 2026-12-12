//go:build !windows

package memo

import (
	"fmt"
	"os/exec"
	"runtime"
)

func openDefault(path string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	}
	output, err := exec.Command(command, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("启动默认应用失败: %w: %s", err, output)
	}
	return nil
}
