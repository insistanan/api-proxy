package logger

import (
	"strings"
	"time"
	"unicode/utf8"
)

const maxAppLineBytes = 64 << 10

// RecordRuntimeLog 保留事件时间与标签，仅在超长消息分段时复制，避免队列持有整段原文。
func (s *Store) RecordRuntimeLog(at time.Time, tag, message string) error {
	entry := AppLog{UnixMilli: at.UnixMilli(), Timestamp: at.UTC().Format(time.RFC3339Nano), Tag: tag}
	if len(message) <= maxAppLineBytes {
		entry.Message = message
		return s.record(queuedWrite{kind: writeApp, app: entry})
	}
	entry.Tag = strings.Clone(tag)
	for len(message) > 0 {
		end := min(len(message), maxAppLineBytes)
		for end < len(message) && end > maxAppLineBytes-utf8.UTFMax && !utf8.RuneStart(message[end]) {
			end--
		}
		entry.Message = strings.Clone(message[:end])
		if err := s.record(queuedWrite{kind: writeApp, app: entry}); err != nil {
			return err
		}
		message = message[end:]
	}
	return nil
}
