package proxycore

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/streammode"
)

// compact 是控制请求，不能被对话渠道的流式偏好改为 SSE。
func hasStreamOverride(req *http.Request, up *config.UpstreamConfig) bool {
	return req != nil && req.URL != nil && up != nil && (up.StreamMode == "stream" || up.StreamMode == "non_stream") &&
		!strings.HasSuffix(req.URL.Path, "/responses/compact")
}

func applyUpstreamStreamMode(req *http.Request, up *config.UpstreamConfig) error {
	if !hasStreamOverride(req, up) {
		return nil
	}
	if req.Body == nil {
		return fmt.Errorf("设置上游响应方式失败: 请求体为空")
	}
	body, err := upstreamreq.ReadBufferedBody(req)
	if err != nil {
		return fmt.Errorf("读取流式模式请求失败: %w", err)
	}
	if closeErr := req.Body.Close(); closeErr != nil {
		return fmt.Errorf("关闭流式模式请求失败: %w", closeErr)
	}
	body, err = streammode.SetUpstreamRequestStream(body, up.ServiceType, up.ResolveStreamMode(false))
	if err != nil {
		return err
	}
	upstreamreq.SetReplayableBody(req, body)
	stream := up.ResolveStreamMode(false)
	if up.ServiceType == "gemini" {
		path := req.URL.Path
		if stream {
			path = strings.Replace(path, ":generateContent", ":streamGenerateContent", 1)
		} else {
			path = strings.Replace(path, ":streamGenerateContent", ":generateContent", 1)
		}
		req.URL.Path, req.URL.RawPath = path, ""
		query := req.URL.Query()
		if stream {
			query.Set("alt", "sse")
		} else if query.Get("alt") == "sse" {
			query.Del("alt")
		}
		req.URL.RawQuery = query.Encode()
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	return nil
}

func adaptUpstreamStreamMode(ctx context.Context, resp *http.Response, up *config.UpstreamConfig, requested bool, maximum int64) error {
	if !hasStreamOverride(resp.Request, up) || up.ResolveStreamMode(requested) == requested {
		return nil
	}
	reader, _, err := codec.WrapStreamReaderIfNeeded(resp)
	if err != nil {
		return fmt.Errorf("%w: %w", codec.ErrResponseDecode, err)
	}
	defer reader.Close()
	var body []byte
	if requested {
		body, err = codec.ReadWithOutputLimit(reader, maximum)
		if err != nil {
			return fmt.Errorf("%w: %w", codec.ErrResponseRead, err)
		}
		codec.ObserveUpstreamJSON(ctx, body)
		body, err = streammode.ResponseJSONToSSE(up.ServiceType, body)
	} else {
		body, err = streammode.ResponseSSEToJSON(ctx, up.ServiceType, reader, maximum)
	}
	if err != nil {
		return fmt.Errorf("%w（响应方式）: %w", codec.ErrResponseConversion, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	resp.Body = upstreamreq.NewImmutableBody(body)
	resp.ContentLength = -1
	resp.Header.Del("Content-Length")
	resp.Header.Del("Content-Encoding")
	if requested {
		resp.Header.Set("Content-Type", "text/event-stream")
	} else {
		resp.Header.Set("Content-Type", "application/json")
	}
	return nil
}
