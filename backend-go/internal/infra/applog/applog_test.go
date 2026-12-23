package applog

import (
	"log"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestConfigure_RecordMetadataIndependentOfFormat(t *testing.T) {
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() { slog.SetDefault(previous); log.SetOutput(writer); log.SetFlags(flags) })
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			var tags, lines []string
			record := func(at time.Time, tag, line string) error {
				require.False(t, at.IsZero())
				tags = append(tags, tag)
				lines = append(lines, line)
				return nil
			}
			require.NoError(t, Configure("warn", format, false, record))
			slog.Info("filtered")
			require.Empty(t, lines)
			slog.With("method", "GET").WithGroup("response").Warn("[HTTP-访问] 请求结束", "status", 429)
			log.Print("[Logger-Write] 写入失败")
			log.Print(`{"time":"not a record","msg":"[Unknown] text"}`)
			require.Equal(t, []string{"HTTP-访问", "Logger-Write", ""}, tags)
			require.Contains(t, lines[0], "WARN")
			require.Contains(t, lines[0], "GET")
			require.Contains(t, lines[0], "429")
			if format == "json" {
				require.Contains(t, lines[0], `"response":{"status":429}`)
			} else {
				require.Contains(t, lines[0], "response.status=429")
			}
			require.Equal(t, "写入失败", lines[1])
			require.Error(t, Configure("invalid", format, false, record))
			require.Error(t, Configure("info", "invalid", false, record))
		})
	}
}
