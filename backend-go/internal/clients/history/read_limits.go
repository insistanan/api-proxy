package history

import (
	"bufio"
	"errors"
	"time"
)

// ErrSessionTooLarge 表示会话超过大小预算，后台抽取应跳过该会话。
var ErrSessionTooLarge = errors.New("会话超过 64 MiB 读取上限")

// ErrSessionChanged 表示读取过程中底层文件或 SQLite WAL 发生变化，后台抽取可下次重试。
var ErrSessionChanged = errors.New("会话在读取期间发生变化，请刷新")

type readFailure struct {
	revision string
	until    time.Time
	err      error
}

// 总输入允许更大，但单行仍限额，防止一条图片/工具记录占满内存。
func readBoundedLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line)+len(part) > maxSourceBytes {
			return nil, ErrSessionTooLarge
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}
