package proxycore

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/imagecompress"
)

// historyImageMaxEdge 是历史图片压缩的固定长边（像素）；Claude 对更大的图片也会在服务端缩到约此尺寸。
const historyImageMaxEdge = 1568

// compressHistoryImages 在最终上游请求上缩小历史图片；非 JSON 或生图入口时不处理。
// 单张图片无法处理时保持原图并记录日志，整体改写失败才返回错误。
func compressHistoryImages(kind scheduler.ChannelKind, apiType string, req *http.Request) error {
	if kind == scheduler.ChannelKindImages || req == nil || req.Body == nil || req.Body == http.NoBody {
		return nil
	}
	if contentType := req.Header.Get("Content-Type"); contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return fmt.Errorf("解析最终上游请求媒体类型失败: %w", err)
		}
		if mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
			return nil
		}
	}
	body, err := upstreamreq.ReadBufferedBody(req)
	if err != nil {
		return err
	}
	compressed, result, err := imagecompress.CompressHistory(body, historyImageMaxEdge)
	if err != nil {
		return err
	}
	if result.Failed > 0 {
		log.Printf("[%s-ImageCompress] %d 张历史图片无法压缩，已保持原图发送: %v", apiType, result.Failed, result.FirstError)
	}
	if result.Shrunk == 0 {
		return nil
	}
	log.Printf("[%s-ImageCompress] 压缩 %d/%d 张历史图片，请求体 %d -> %d 字节", apiType, result.Shrunk, result.Images, len(body), len(compressed))
	upstreamreq.SetBufferedBody(req, compressed)
	// 重放与保活必须读取实际发送的最终正文。
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(compressed)), nil
	}
	req.ContentLength = int64(len(compressed))
	req.Header.Del("Content-Length")
	return nil
}
