package history

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tidwall/gjson"
)

// 摘要只读有界头尾；尾部从完整行开始，不把截断片段当作损坏记录。
func readJSONLTail(ctx context.Context, path string, size int64, visit func(gjson.Result) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	start := max(int64(0), info.Size()-size)
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReader(io.LimitReader(file, size))
	if start > 0 {
		if _, err := reader.ReadBytes('\n'); err != nil && err != io.EOF {
			return err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := reader.ReadBytes('\n')
		if strings.TrimSpace(string(line)) != "" {
			if !gjson.ValidBytes(line) {
				if readErr == io.EOF {
					return nil
				}
				return fmt.Errorf("会话尾部存在无效 JSON")
			}
			if err := visit(gjson.ParseBytes(line)); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func readBoundedFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if before.Size() > maxSourceBytes {
		return nil, ErrSessionTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxSourceBytes {
		return nil, ErrSessionTooLarge
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if stamp(before) != stamp(after) {
		return nil, fmt.Errorf("文件读取期间已变化，请稍后刷新")
	}
	return raw, nil
}

func (s *SourceStatus) addError(message string) {
	s.ErrorCount++
	if len(s.Errors) < 32 {
		s.Errors = append(s.Errors, message)
	}
}
