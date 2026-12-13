// Package imagecompress 在转发前缩小对话历史里的 base64 图片，减少每轮整包重发的上传量。
//
// 规则固定且结果确定：同一张图在任意一轮都会得到相同字节，不会因重复压缩而反复改变提示词缓存前缀。
// 每个顶层消息数组（messages / input / contents）的最后一项保持原样，只处理更早的历史。
package imagecompress

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"strings"
	"sync"

	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	// MinEdge / MaxEdge 是设置允许的长边范围（像素）。
	MinEdge = 512
	MaxEdge = 4096

	jpegQuality = 80
	// 小图收益有限，不值得解码重编码。
	minRawBytes = 48 * 1024
	// 解码需要整幅像素，限制像素总量防止异常大图耗尽内存。
	maxPixels = 36 << 20
	// 收益不足 10% 时保留原图，避免白白损失清晰度。
	keepRatioNum, keepRatioDen = 9, 10

	cacheLimitBytes = 64 << 20
)

// Result 描述一次历史压缩的结果。Failed 的图片保持原样发送，调用方应记录日志。
type Result struct {
	Images      int
	Shrunk      int
	Failed      int
	BytesBefore int
	BytesAfter  int
	FirstError  error
}

// CompressHistory 压缩请求体历史中的图片；没有任何图片被缩小时原样返回 body。
func CompressHistory(body []byte, maxEdge int) ([]byte, Result, error) {
	var result Result
	if maxEdge < MinEdge || maxEdge > MaxEdge {
		return body, result, fmt.Errorf("图片长边上限必须在 %d 至 %d 之间，实际为 %d", MinEdge, MaxEdge, maxEdge)
	}
	if !mayContainImages(body) {
		return body, result, nil
	}
	payload, ok := codec.DecodeJSONObject(body)
	if !ok {
		return body, result, nil
	}
	w := walker{maxEdge: maxEdge, result: &result}
	for _, key := range []string{"messages", "input", "contents"} {
		items, ok := payload[key].([]interface{})
		if !ok || len(items) < 2 {
			continue
		}
		for _, item := range items[:len(items)-1] {
			w.walk(item)
		}
	}
	if result.Shrunk == 0 {
		return body, result, nil
	}
	out, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return body, result, fmt.Errorf("序列化压缩图片后的请求失败: %w", err)
	}
	return out, result, nil
}

var (
	imageNeedleBase64     = []byte(`"base64"`)
	imageNeedleInlineData = []byte(`"inlineData"`)
	imageNeedleDataURL    = []byte(`data:image/`)
)

func mayContainImages(body []byte) bool {
	return bytes.Contains(body, imageNeedleBase64) ||
		bytes.Contains(body, imageNeedleInlineData) ||
		bytes.Contains(body, imageNeedleDataURL)
}

type walker struct {
	maxEdge int
	result  *Result
}

func (w *walker) walk(value interface{}) {
	switch v := value.(type) {
	case []interface{}:
		for _, item := range v {
			w.walk(item)
		}
	case map[string]interface{}:
		w.shrinkBlock(v)
		for _, child := range v {
			switch child.(type) {
			case map[string]interface{}, []interface{}:
				w.walk(child)
			}
		}
	}
}

// shrinkBlock 识别 Claude image.source、Chat/Responses 的 data URL 与 Gemini inlineData 三种形态。
func (w *walker) shrinkBlock(block map[string]interface{}) {
	if source, ok := codec.MapField(block, "source"); ok {
		if kind, _ := codec.StringField(source, "type"); kind == "base64" {
			w.shrinkPair(source, "media_type", "data")
		}
	}
	if inline, ok := codec.MapField(block, "inlineData"); ok {
		w.shrinkPair(inline, "mimeType", "data")
	}
	switch url := block["image_url"].(type) {
	case string:
		if next, ok := w.shrinkDataURL(url); ok {
			block["image_url"] = next
		}
	case map[string]interface{}:
		if raw, ok := url["url"].(string); ok {
			if next, ok := w.shrinkDataURL(raw); ok {
				url["url"] = next
			}
		}
	}
}

func (w *walker) shrinkPair(holder map[string]interface{}, mimeKey, dataKey string) {
	mime, _ := codec.StringField(holder, mimeKey)
	data, _ := codec.StringField(holder, dataKey)
	nextMime, nextData, ok := w.shrink(mime, data)
	if ok {
		holder[mimeKey], holder[dataKey] = nextMime, nextData
	}
}

func (w *walker) shrinkDataURL(url string) (string, bool) {
	const prefix = "data:"
	if !strings.HasPrefix(url, prefix) {
		return "", false
	}
	header, data, found := strings.Cut(url[len(prefix):], ",")
	if !found || !strings.HasSuffix(header, ";base64") {
		return "", false
	}
	mime := strings.TrimSuffix(header, ";base64")
	nextMime, nextData, ok := w.shrink(mime, data)
	if !ok {
		return "", false
	}
	return prefix + nextMime + ";base64," + nextData, true
}

func (w *walker) shrink(mime, data string) (string, string, bool) {
	kind := strings.ToLower(strings.TrimSpace(mime))
	if kind != "image/jpeg" && kind != "image/png" {
		return "", "", false
	}
	w.result.Images++
	nextMime, nextData, err := shrinkCached(kind, data, w.maxEdge)
	if err != nil {
		w.result.Failed++
		if w.result.FirstError == nil {
			w.result.FirstError = err
		}
		return "", "", false
	}
	if nextData == "" {
		return "", "", false
	}
	w.result.Shrunk++
	w.result.BytesBefore += len(data)
	w.result.BytesAfter += len(nextData)
	return nextMime, nextData, true
}

type cacheEntry struct {
	mime string
	data string // 空串表示这张图无需或无法受益于压缩，保持原样
}

type resultCache struct {
	mu      sync.Mutex
	entries map[[32]byte]cacheEntry
	order   [][32]byte
	bytes   int
}

var cache = &resultCache{entries: make(map[[32]byte]cacheEntry)}

// 同时解码的图片数受限，避免多个并发请求各自持有整幅像素。
var decodeSlots = make(chan struct{}, 2)

func (c *resultCache) get(key [32]byte) (cacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	return entry, ok
}

func (c *resultCache) put(key [32]byte, entry cacheEntry) {
	cost := len(entry.data) + 64
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		return
	}
	c.entries[key] = entry
	c.order = append(c.order, key)
	c.bytes += cost
	for c.bytes > cacheLimitBytes && len(c.order) > 1 {
		oldest := c.order[0]
		c.order = c.order[1:]
		c.bytes -= len(c.entries[oldest].data) + 64
		delete(c.entries, oldest)
	}
}

func shrinkCached(mime, data string, maxEdge int) (string, string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "%s|%d|", mime, maxEdge)
	hash.Write([]byte(data))
	var key [32]byte
	hash.Sum(key[:0])
	if entry, ok := cache.get(key); ok {
		return entry.mime, entry.data, nil
	}
	nextMime, nextData, err := shrinkImage(mime, data, maxEdge)
	if err != nil {
		return "", "", err
	}
	cache.put(key, cacheEntry{mime: nextMime, data: nextData})
	return nextMime, nextData, nil
}

// shrinkImage 返回空 data 表示保留原图。
func shrinkImage(mime, data string, maxEdge int) (string, string, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", "", fmt.Errorf("图片 base64 解码失败: %w", err)
	}
	if len(raw) < minRawBytes {
		return "", "", nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return "", "", fmt.Errorf("读取图片尺寸失败: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return "", "", fmt.Errorf("图片尺寸 %dx%d 超出压缩上限", cfg.Width, cfg.Height)
	}

	decodeSlots <- struct{}{}
	defer func() { <-decodeSlots }()

	src, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", "", fmt.Errorf("图片解码失败: %w", err)
	}
	resized := false
	if edge := max(cfg.Width, cfg.Height); edge > maxEdge {
		src = boxResize(src, cfg.Width*maxEdge/edge, cfg.Height*maxEdge/edge)
		resized = true
	}

	var out bytes.Buffer
	outMime := "image/jpeg"
	// 带透明度的 PNG 转 JPEG 会丢失透明区，保持 PNG 编码。
	if format == "png" && !isOpaque(src) {
		if !resized {
			return "", "", nil
		}
		outMime = "image/png"
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, src)
	} else {
		err = jpeg.Encode(&out, src, &jpeg.Options{Quality: jpegQuality})
	}
	if err != nil {
		return "", "", fmt.Errorf("图片重新编码失败: %w", err)
	}
	if out.Len()*keepRatioDen >= len(raw)*keepRatioNum {
		return "", "", nil
	}
	return outMime, base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

func isOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// boxResize 用区域平均缩小图片；缩小场景下它比最近邻平滑，且不需要额外依赖。
func boxResize(src image.Image, width, height int) image.Image {
	width, height = max(width, 1), max(height, 1)
	bounds := src.Bounds()
	rgba, ok := src.(*image.RGBA)
	if !ok || bounds.Min != (image.Point{}) {
		rgba = image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
		draw.Draw(rgba, rgba.Bounds(), src, bounds.Min, draw.Src)
	}
	srcW, srcH := rgba.Bounds().Dx(), rgba.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		y0, y1 := y*srcH/height, max((y+1)*srcH/height, y*srcH/height+1)
		for x := 0; x < width; x++ {
			x0, x1 := x*srcW/width, max((x+1)*srcW/width, x*srcW/width+1)
			var r, g, b, a, n int
			for sy := y0; sy < y1; sy++ {
				row := rgba.Pix[sy*rgba.Stride+x0*4 : sy*rgba.Stride+x1*4]
				for i := 0; i < len(row); i += 4 {
					r += int(row[i])
					g += int(row[i+1])
					b += int(row[i+2])
					a += int(row[i+3])
					n++
				}
			}
			o := y*dst.Stride + x*4
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(b/n), uint8(a/n)
		}
	}
	return dst
}
