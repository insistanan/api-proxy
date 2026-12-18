package history

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/infra/utils"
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
	return visitJSONLines(ctx, reader, size, jsonlTail, visit)
}

func readJSONL(ctx context.Context, path string, limit int64, complete bool, visit func(gjson.Result) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var reader io.Reader = file
	if strings.HasSuffix(path, ".zst") || strings.HasSuffix(path, ".zstd") {
		decoder, decodeErr := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(128<<20))
		if decodeErr != nil {
			return fmt.Errorf("解压会话失败: %w", decodeErr)
		}
		defer decoder.Close()
		reader = decoder
	}
	mode := jsonlHead
	if complete {
		mode = jsonlComplete
	}
	return visitJSONLines(ctx, bufio.NewReaderSize(io.LimitReader(reader, limit+1), 64<<10), limit, mode, visit)
}

type jsonlMode uint8

const (
	jsonlHead jsonlMode = iota
	jsonlTail
	jsonlComplete
)

func visitJSONLines(ctx context.Context, buffered *bufio.Reader, limit int64, mode jsonlMode, visit func(gjson.Result) error) error {
	var consumed int64
	lineNumber := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, readErr := readBoundedLine(buffered)
		consumed += int64(len(line))
		lineNumber++
		if consumed > limit {
			if mode == jsonlComplete {
				if limit == maxSourceBytes {
					return ErrSessionTooLarge
				}
				return fmt.Errorf("会话解压后超过 %d MiB 读取上限", limit>>20)
			}
			return nil
		}
		if len(strings.TrimSpace(string(line))) > 0 {
			if !gjson.ValidBytes(line) {
				if readErr == io.EOF {
					if mode == jsonlComplete {
						return fmt.Errorf("会话末行尚未写完，请稍后刷新")
					}
					return nil
				}
				if mode == jsonlTail {
					return fmt.Errorf("会话尾部存在无效 JSON")
				}
				return fmt.Errorf("第 %d 行不是有效 JSON", lineNumber)
			}
			if err := visit(gjson.ParseBytes(line)); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			if mode == jsonlTail {
				return readErr
			}
			return fmt.Errorf("读取会话失败（可能仍在写入压缩帧）: %w", readErr)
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
	raw, err := utils.ReadAllWithLimit(file, -1, maxSourceBytes)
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
