package utils

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadAllWithLimit(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		contentLength int64
		limit         int64
		want          string
	}{
		{"未知长度读取全部", "hello", -1, 10, "hello"},
		{"已知长度读取全部", "hello", 5, 10, "hello"},
		{"实际长度短于声明长度", "hi", 5, 10, "hi"},
		{"实际长度长于声明长度", "hello", 2, 10, "hello"},
		{"声明为零但有正文", "hello", 0, 10, "hello"},
		{"长度恰好等于上限", "hello", 5, 5, "hello"},
		{"长度等于上限加一", "hello", 5, 4, "hello"},
		{"声明远大于上限", "hello", math.MaxInt64, 3, "hell"},
		{"未知长度且超限", "hello", -1, 3, "hell"},
		{"声明超过上限", "hello", 100, 3, "hell"},
		{"超限且声明偏小", "hello", 2, 3, "hell"},
		{"空正文", "", 0, 3, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ReadAllWithLimit(bytes.NewReader([]byte(tt.body)), tt.contentLength, tt.limit)
			require.NoError(t, err, "读取失败: %v", err)
			require.False(t, string(got) != tt.want, "读取结果 %q，期望 %q", got, tt.want)
			require.False(t, int64(len(got)) > tt.limit+1, "读取 %d 字节，超过上限加一 %d", len(got), tt.limit+1)
		})
	}
}

var errFailingRead = errors.New("读取失败")

func TestReadAllWithLimit_ReadError(t *testing.T) {
	for _, contentLength := range []int64{-1, 10} {
		_, err := ReadAllWithLimit(&failingReader{data: []byte("hello")}, contentLength, 10)
		require.True(t, errors.Is(err, errFailingRead), "contentLength=%d 时错误 %v，期望 %v", contentLength, err, errFailingRead)
	}
}

type failingReader struct {
	data []byte
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, errFailingRead
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

var benchmarkBody = bytes.Repeat([]byte("abcdefgh"), 8<<10)

var benchmarkResult []byte

func BenchmarkReadAllWithLimit(b *testing.B) {
	const limit = 1 << 20
	b.SetBytes(int64(len(benchmarkBody)))
	b.ReportAllocs()
	for b.Loop() {
		data, err := ReadAllWithLimit(bytes.NewReader(benchmarkBody), int64(len(benchmarkBody)), limit)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkResult = data
	}
}

func BenchmarkReadAllLimitReaderBaseline(b *testing.B) {
	const limit = 1 << 20
	b.SetBytes(int64(len(benchmarkBody)))
	b.ReportAllocs()
	for b.Loop() {
		data, err := io.ReadAll(io.LimitReader(bytes.NewReader(benchmarkBody), limit+1))
		if err != nil {
			b.Fatal(err)
		}
		benchmarkResult = data
	}
}
