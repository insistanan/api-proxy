package history

import (
	"bufio"
	"fmt"
	"time"
)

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
			return nil, fmt.Errorf("会话单条记录超过 64 MiB 上限")
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}
