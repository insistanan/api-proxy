// Package applog 将运行事件的时间、标签和文本直接交给存储，独立于控制台格式。
package applog

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

type Sink func(at time.Time, tag, message string) error

// Configure 在日志存储就绪后安装进程日志。未标级别的 log 消息不参与级别过滤。
func Configure(level, format string, console bool, write Sink) error {
	var minimum slog.Level
	if err := minimum.UnmarshalText([]byte(level)); err != nil {
		return fmt.Errorf("解析日志级别失败: %w", err)
	}
	options := &slog.HandlerOptions{Level: minimum}
	out := &output{write: write}
	var dest io.Writer = &out.buf
	if console {
		dest = io.MultiWriter(&out.buf, os.Stdout)
	}
	var encoder slog.Handler
	switch format {
	case "text":
		encoder = slog.NewTextHandler(dest, options)
	case "json":
		encoder = slog.NewJSONHandler(dest, options)
	default:
		return fmt.Errorf("不支持的日志格式 %q", format)
	}
	slog.SetDefault(slog.New(handler{encoder, out}))
	plain := plainWriter{write: write}
	if console {
		plain.console = log.New(os.Stdout, "", log.LstdFlags|log.Lmicroseconds)
	}
	log.SetFlags(0)
	log.SetOutput(plain)
	return nil
}

// WithAttrs 和 WithGroup 派生的编码器共用输出，同一条记录的格式化与取值不可交叉。
type output struct {
	sync.Mutex
	buf   bytes.Buffer
	write Sink
}

type handler struct {
	slog.Handler
	out *output
}

func (h handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return handler{h.Handler.WithAttrs(attrs), h.out}
}

func (h handler) WithGroup(name string) slog.Handler {
	return handler{h.Handler.WithGroup(name), h.out}
}

func (h handler) Handle(ctx context.Context, record slog.Record) error {
	line, err := h.encode(ctx, record)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[Logger-Console] %v\n", err)
	}
	tag, _ := splitTag(record.Message)
	return h.out.write(record.Time, tag, line)
}

func (h handler) encode(ctx context.Context, record slog.Record) (string, error) {
	h.out.Lock()
	defer h.out.Unlock()
	h.out.buf.Reset()
	err := h.Handler.Handle(ctx, record)
	return strings.TrimSuffix(h.out.buf.String(), "\n"), err
}

type plainWriter struct {
	write   Sink
	console *log.Logger
}

// 标准 log 每次调用只执行一次 Write，不需要缓存或重新解析日期前缀。
func (w plainWriter) Write(p []byte) (int, error) {
	message := strings.TrimSuffix(string(p), "\n")
	if w.console != nil {
		if err := w.console.Output(2, message); err != nil {
			fmt.Fprintf(os.Stderr, "[Logger-Console] %v\n", err)
		}
	}
	tag, body := splitTag(message)
	if err := w.write(time.Now(), tag, body); err != nil {
		return 0, err
	}
	return len(p), nil
}

func splitTag(message string) (string, string) {
	if rest, ok := strings.CutPrefix(message, "["); ok {
		if tag, body, found := strings.Cut(rest, "]"); found && tag != "" {
			return tag, strings.TrimSpace(body)
		}
	}
	return "", message
}
