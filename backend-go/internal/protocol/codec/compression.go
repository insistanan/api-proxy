package codec

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// ErrDecompressedBodyTooLarge 表示解压缩输出超过了最大允许字节数（防御压缩炸弹）。
var ErrDecompressedBodyTooLarge = errors.New("decompressed body exceeds maximum allowed size")

// ErrUnsupportedContentEncoding 表示遇到了不受支持的压缩算法。
var ErrUnsupportedContentEncoding = errors.New("unsupported content-encoding")

// minZstdDecoderMemory 保证输出很小但声明常规窗口的 zstd 帧也能解码。
const minZstdDecoderMemory = 8 << 20

const defaultZstdPoolMemory = 64 << 20

type pooledGzipReader struct {
	gr *gzip.Reader
	br bytes.Reader
}

var gzipReaderPool sync.Pool

var zstdDefaultDecoderPool sync.Pool
var zstdMinDecoderPool sync.Pool

func acquirePooledZstdDecoder(decoderMemory uint64) (*zstd.Decoder, *sync.Pool, error) {
	var pool *sync.Pool
	switch decoderMemory {
	case defaultZstdPoolMemory:
		pool = &zstdDefaultDecoderPool
	case minZstdDecoderMemory:
		pool = &zstdMinDecoderPool
	}
	if pool != nil {
		if cached, ok := pool.Get().(*zstd.Decoder); ok {
			return cached, pool, nil
		}
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(decoderMemory), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, nil, err
	}
	return dec, pool, nil
}

func releasePooledZstdDecoder(dec *zstd.Decoder, pool *sync.Pool) {
	if dec == nil {
		return
	}
	if pool != nil {
		if err := dec.Reset(nil); err == nil {
			pool.Put(dec)
			return
		}
	}
	dec.Close()
}

func splitHeaderCodings(headers http.Header) []string {
	if headers == nil {
		return nil
	}
	values := headers.Values("Content-Encoding")
	if len(values) == 0 {
		return nil
	}
	if len(values) == 1 {
		return SplitContentCodings(values[0])
	}
	codings := make([]string, 0, len(values))
	for _, headerValue := range values {
		codings = append(codings, SplitContentCodings(headerValue)...)
	}
	return codings
}

// SplitContentCodings 将 Content-Encoding 头部值按逗号拆分为小写且去除 identity 和空值的 coding 列表。
func SplitContentCodings(contentEncoding string) []string {
	trimmedEncoding := strings.TrimSpace(contentEncoding)
	if trimmedEncoding == "" {
		return nil
	}

	if !strings.ContainsRune(trimmedEncoding, ',') {
		cleaned := strings.ToLower(trimmedEncoding)
		if cleaned == "" || cleaned == "identity" {
			return nil
		}
		return []string{cleaned}
	}

	parsedCodings := make([]string, 0, 2)
	for segment := range strings.SplitSeq(trimmedEncoding, ",") {
		cleanedCoding := strings.ToLower(strings.TrimSpace(segment))
		if cleanedCoding != "" && cleanedCoding != "identity" {
			parsedCodings = append(parsedCodings, cleanedCoding)
		}
	}
	return parsedCodings
}

// IsSingleSupportedCoding 检查单个 coding 是否受解压缩支持。
func IsSingleSupportedCoding(coding string) bool {
	switch strings.ToLower(strings.TrimSpace(coding)) {
	case "gzip", "x-gzip", "deflate", "br", "zstd", "zst":
		return true
	default:
		return false
	}
}

// IsSupportedContentEncoding 检查 Content-Encoding 是否全部可以被解压。
// 若包含未支持的编码或为空则返回 false。
func IsSupportedContentEncoding(contentEncoding string) bool {
	codings := SplitContentCodings(contentEncoding)
	return allCodingsSupported(codings)
}

func allCodingsSupported(codings []string) bool {
	if len(codings) == 0 {
		return false
	}
	for _, coding := range codings {
		if !IsSingleSupportedCoding(coding) {
			return false
		}
	}
	return true
}

// GetContentEncoding 从 HTTP Header 提取并规范化 Content-Encoding。
// 支持多个 Content-Encoding 头部值拼接；忽略 identity 和空值。
func GetContentEncoding(headers http.Header) string {
	codings := splitHeaderCodings(headers)
	if len(codings) == 0 {
		return ""
	}
	if len(codings) == 1 {
		return codings[0]
	}
	return strings.Join(codings, ", ")
}

// ContentEncodingWithGzipSniff 优先使用响应头声明的 Content-Encoding；
// 若未声明且正文以 gzip 魔数 (0x1f 0x8b) 开头，则兼容按 gzip 解压。
func ContentEncodingWithGzipSniff(headers http.Header, body []byte) string {
	encoding := GetContentEncoding(headers)
	if encoding == "" && len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		return "gzip"
	}
	return encoding
}

// ReadWithOutputLimit 从 reader 中读取解压内容，最多读取 maximumBytes 字节。
// 一旦解压输出超过预算立即截停并返回 ErrDecompressedBodyTooLarge，
// 防御压缩炸弹在内存中完全展开导致 OOM。
func ReadWithOutputLimit(reader io.Reader, maximumBytes int64) ([]byte, error) {
	return readWithOutputLimitHint(reader, maximumBytes, 0)
}

func readWithOutputLimitHint(reader io.Reader, maximumBytes, compressedHint int64) ([]byte, error) {
	if maximumBytes <= 0 {
		return nil, ErrDecompressedBodyTooLarge
	}
	var buf bytes.Buffer
	if compressedHint > 0 {
		initial := compressedHint * 2
		if initial < 4096 {
			initial = 4096
		}
		if initial > 1<<20 {
			initial = 1 << 20
		}
		if initial > maximumBytes {
			initial = maximumBytes
		}
		buf.Grow(int(initial))
	}
	if _, err := buf.ReadFrom(io.LimitReader(reader, maximumBytes+1)); err != nil {
		return nil, err
	}
	decompressedBytes := buf.Bytes()
	if int64(len(decompressedBytes)) > maximumBytes {
		return nil, ErrDecompressedBodyTooLarge
	}
	return decompressedBytes, nil
}

// DecompressSingle 解压单个 content-coding，输出受 maximumBytes 限制。
func DecompressSingle(coding string, bodyBytes []byte, maximumBytes int64) ([]byte, error) {
	hint := int64(len(bodyBytes))
	switch strings.ToLower(strings.TrimSpace(coding)) {
	case "gzip", "x-gzip":
		var entry *pooledGzipReader
		if cached, ok := gzipReaderPool.Get().(*pooledGzipReader); ok {
			entry = cached
			entry.br.Reset(bodyBytes)
			if err := entry.gr.Reset(&entry.br); err != nil {
				entry.br.Reset(nil)
				gzipReaderPool.Put(entry)
				return nil, fmt.Errorf("创建 gzip 解码器失败: %w", err)
			}
		} else {
			entry = &pooledGzipReader{}
			entry.br.Reset(bodyBytes)
			gr, err := gzip.NewReader(&entry.br)
			if err != nil {
				entry.br.Reset(nil)
				return nil, fmt.Errorf("创建 gzip 解码器失败: %w", err)
			}
			entry.gr = gr
		}
		decompressed, err := readWithOutputLimitHint(entry.gr, maximumBytes, hint)
		_ = entry.gr.Close()
		entry.br.Reset(nil)
		gzipReaderPool.Put(entry)
		return decompressed, err

	case "deflate":
		// RFC 9110: deflate 指 zlib 包裹格式；但部分上游/客户端违规发送 raw deflate 流。
		// 先按规范尝试 zlib，失败再回退 raw deflate。
		zlibReader, zlibErr := zlib.NewReader(bytes.NewReader(bodyBytes))
		if zlibErr == nil {
			decompressedBytes, readErr := readWithOutputLimitHint(zlibReader, maximumBytes, hint)
			_ = zlibReader.Close()
			if readErr == nil {
				return decompressedBytes, nil
			}
			if errors.Is(readErr, ErrDecompressedBodyTooLarge) {
				return nil, readErr
			}
		}

		// 回退到 raw deflate
		flateReader := flate.NewReader(bytes.NewReader(bodyBytes))
		defer flateReader.Close()
		decompressedBytes, flateErr := readWithOutputLimitHint(flateReader, maximumBytes, hint)
		if flateErr != nil {
			if zlibErr != nil {
				return nil, fmt.Errorf("deflate 解压失败: zlib 错误 (%v), raw deflate 错误 (%w)", zlibErr, flateErr)
			}
			return nil, flateErr
		}
		return decompressedBytes, nil

	case "br":
		brotliReader := brotli.NewReader(bytes.NewReader(bodyBytes))
		return readWithOutputLimitHint(brotliReader, maximumBytes, hint)

	case "zstd", "zst":
		if maximumBytes <= 0 {
			return nil, ErrDecompressedBodyTooLarge
		}
		// 输出限额本身不能限制解码器的窗口分配；单独约束窗口并关闭并行解码。
		decoderMemory := uint64(maximumBytes)
		if decoderMemory < minZstdDecoderMemory {
			decoderMemory = minZstdDecoderMemory
		}
		zstdDecoder, pool, err := acquirePooledZstdDecoder(decoderMemory)
		if err != nil {
			return nil, fmt.Errorf("创建 zstd 解码器失败: %w", err)
		}
		if err := zstdDecoder.Reset(bytes.NewReader(bodyBytes)); err != nil {
			releasePooledZstdDecoder(zstdDecoder, pool)
			return nil, fmt.Errorf("创建 zstd 解码器失败: %w", err)
		}
		decompressed, readErr := readWithOutputLimitHint(zstdDecoder, maximumBytes, hint)
		releasePooledZstdDecoder(zstdDecoder, pool)
		return decompressed, readErr

	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedContentEncoding, coding)
	}
}

func decompressCodingsWithLimit(codings []string, bodyBytes []byte, maximumBytes int64) ([]byte, bool, error) {
	if len(codings) == 0 {
		return bodyBytes, false, nil
	}

	for _, coding := range codings {
		if !IsSingleSupportedCoding(coding) {
			return bodyBytes, false, fmt.Errorf("%w: %s", ErrUnsupportedContentEncoding, coding)
		}
	}

	currentBytes := bodyBytes
	// 反向解码：列表末尾是最后应用的编码，须最先解
	for reverseIndex := len(codings) - 1; reverseIndex >= 0; reverseIndex-- {
		targetCoding := codings[reverseIndex]
		decompressedResult, err := DecompressSingle(targetCoding, currentBytes, maximumBytes)
		if err != nil {
			if errors.Is(err, ErrDecompressedBodyTooLarge) {
				return nil, false, err
			}
			return nil, false, fmt.Errorf("%w (%s): %w", ErrResponseDecode, targetCoding, err)
		}
		currentBytes = decompressedResult
	}

	return currentBytes, true, nil
}

// DecompressBodyWithLimit 根据 content-encoding 解压 body 字节。
// 支持堆叠编码（如 "gzip, zstd"），按 RFC 9110 §8.4 反向解码（最后应用的先解）。
// 每个 coding 的解压输出都受 maximumBytes 限制，超限立即中止并返回 ErrDecompressedBodyTooLarge。
// 返回: (decompressedBytes, wasDecompressed, error)
func DecompressBodyWithLimit(contentEncoding string, bodyBytes []byte, maximumBytes int64) ([]byte, bool, error) {
	return decompressCodingsWithLimit(SplitContentCodings(contentEncoding), bodyBytes, maximumBytes)
}

// DecompressResponseBodyIfNeeded 检测并解压缩 HTTP 响应体。
// 当响应包含受支持的 Content-Encoding 时进行安全有界解压；
// 若解压成功，返回 (decompressedBytes, true, nil)；
// 若无压缩或编码为 identity，返回 (bodyBytes, false, nil)；
// 若超限，返回 (nil, false, ErrDecompressedBodyTooLarge)；
// 若遇到不支持的编码或解码失败，记录警告并返回 (bodyBytes, false, err)，由调用方决定是透传还是报错。
func DecompressResponseBodyIfNeeded(response *http.Response, bodyBytes []byte, maximumBytes int64) ([]byte, bool, error) {
	if response == nil || len(bodyBytes) == 0 {
		return bodyBytes, false, nil
	}

	codings := splitHeaderCodings(response.Header)
	if len(codings) == 0 {
		return bodyBytes, false, nil
	}

	if !allCodingsSupported(codings) {
		return nil, false, fmt.Errorf("%w: %s", ErrUnsupportedContentEncoding, strings.Join(codings, ", "))
	}

	decompressedResult, decodedSuccessfully, decompressErr := decompressCodingsWithLimit(codings, bodyBytes, maximumBytes)
	if decompressErr != nil {
		if errors.Is(decompressErr, ErrDecompressedBodyTooLarge) {
			log.Printf("[Gzip-Limit] 上游响应体解压输出超过限制 (%d 字节): %v", maximumBytes, decompressErr)
			return nil, false, decompressErr
		}
		log.Printf("[Gzip-Warning] 解压上游响应体失败 (%s): %v", strings.Join(codings, ", "), decompressErr)
		return bodyBytes, false, decompressErr
	}

	return decompressedResult, decodedSuccessfully, nil
}

// DecompressGzipIfNeeded 兼容历史调用的解压缩包装函数。
// 现已升级支持 gzip、deflate、br、zstd 等多算法有界解压（默认上限 64MB）。
func DecompressGzipIfNeeded(resp *http.Response, bodyBytes []byte) []byte {
	decompressedResult, decodedSuccessfully, decompressErr := DecompressResponseBodyIfNeeded(resp, bodyBytes, 64*1024*1024)
	if decompressErr != nil || !decodedSuccessfully {
		return bodyBytes
	}
	return decompressedResult
}

type decompressReadCloser struct {
	reader       io.Reader
	sourceCloser io.Closer
	readerCloser io.Closer
	customClose  func()
	readMu       sync.Mutex
	closeOnce    sync.Once
	closeErr     error
}

func (wrapper *decompressReadCloser) Read(p []byte) (int, error) {
	wrapper.readMu.Lock()
	defer wrapper.readMu.Unlock()
	n, err := wrapper.reader.Read(p)
	if err != nil && err != io.EOF {
		return n, fmt.Errorf("%w: %w", ErrResponseDecode, err)
	}
	return n, err
}

func (wrapper *decompressReadCloser) Close() error {
	wrapper.closeOnce.Do(func() {
		// 先关闭源连接解除 Read 阻塞，再串行释放解码器，避免取消时 Close/Read 竞态。
		if wrapper.sourceCloser != nil {
			wrapper.closeErr = wrapper.sourceCloser.Close()
		}
		wrapper.readMu.Lock()
		defer wrapper.readMu.Unlock()
		if wrapper.customClose != nil {
			wrapper.customClose()
		}
		if wrapper.readerCloser != nil {
			if err := wrapper.readerCloser.Close(); err != nil && wrapper.closeErr == nil {
				wrapper.closeErr = err
			}
		}
	})
	return wrapper.closeErr
}

// WrapStreamReaderIfNeeded 检查响应头是否含有 Content-Encoding。
// 如果包含受支持的单层压缩格式（如 gzip、br、zstd、deflate），则包装流式解码 Reader 以便事件流逐块解压消费。
// 若无压缩，返回 (response.Body, false, nil)。
func WrapStreamReaderIfNeeded(response *http.Response) (io.ReadCloser, bool, error) {
	if response == nil || response.Body == nil {
		return nil, false, nil
	}
	codings := splitHeaderCodings(response.Header)
	if len(codings) == 0 {
		return response.Body, false, nil
	}
	if len(codings) != 1 {
		return response.Body, false, fmt.Errorf("%w：不支持多层堆叠流式编码: %s", ErrUnsupportedContentEncoding, strings.Join(codings, ", "))
	}

	singleCoding := codings[0]
	switch singleCoding {
	case "gzip", "x-gzip":
		gzipReader, err := gzip.NewReader(response.Body)
		if err != nil {
			return response.Body, false, fmt.Errorf("%w：创建流式 gzip reader 失败: %w", ErrResponseDecode, err)
		}
		return &decompressReadCloser{
			reader:       gzipReader,
			sourceCloser: response.Body,
			readerCloser: gzipReader,
		}, true, nil
	case "deflate":
		flateReader := flate.NewReader(response.Body)
		return &decompressReadCloser{
			reader:       flateReader,
			sourceCloser: response.Body,
			readerCloser: flateReader,
		}, true, nil
	case "br":
		brotliReader := brotli.NewReader(response.Body)
		return &decompressReadCloser{
			reader:       brotliReader,
			sourceCloser: response.Body,
		}, true, nil
	case "zstd", "zst":
		zstdDecoder, err := zstd.NewReader(response.Body, zstd.WithDecoderMaxMemory(minZstdDecoderMemory), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return response.Body, false, fmt.Errorf("%w：创建流式 zstd reader 失败: %w", ErrResponseDecode, err)
		}
		return &decompressReadCloser{
			reader:       zstdDecoder,
			sourceCloser: response.Body,
			customClose: func() {
				zstdDecoder.Close()
			},
		}, true, nil
	default:
		return response.Body, false, fmt.Errorf("%w: %s", ErrUnsupportedContentEncoding, singleCoding)
	}
}
