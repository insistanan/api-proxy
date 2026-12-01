//go:build !windows && !linux && !darwin

package history

import "fmt"

func moveExclusive(from, to string) error {
	return fmt.Errorf("当前平台不支持原子防覆盖移动，请在原生客户端处理会话")
}
