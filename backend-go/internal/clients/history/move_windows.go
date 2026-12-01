package history

import "golang.org/x/sys/windows"

// 不带 REPLACE_EXISTING，原生客户端并发创建目标时由系统原子拒绝覆盖。
func moveExclusive(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_WRITE_THROUGH)
}
