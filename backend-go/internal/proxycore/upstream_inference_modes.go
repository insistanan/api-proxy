package proxycore

import (
	"fmt"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
)

// 同一入口的不同候选可能使用不同协议，按本次转换完成后的实际渠道决定。
func applyUpstreamInferenceModes(req *http.Request, up *config.UpstreamConfig) error {
	switch up.ServiceType {
	case "responses":
		if up.GPTFastMode != "on" && up.GPTFastMode != "off" && up.PersistentMode != "on" && up.PersistentMode != "off" {
			return nil
		}
	case "claude":
		if up.ClaudeFastMode != "on" && up.ClaudeFastMode != "off" {
			return nil
		}
	default:
		return nil
	}
	if strings.HasSuffix(req.URL.Path, "/responses/compact") {
		return nil
	}
	original := req.Body
	body, err := upstreamreq.ReadBufferedBody(req)
	if err != nil {
		return fmt.Errorf("读取上游模式请求失败: %w", err)
	}
	req.Body = nil
	if err := original.Close(); err != nil {
		return fmt.Errorf("关闭原上游请求体失败: %w", err)
	}
	if up.ServiceType == "responses" {
		body, err = converters.ApplyResponsesModes(body, up.GPTFastMode, up.PersistentMode)
	} else {
		body, err = applyClaudeFastMode(body, req.Header, up.ClaudeFastMode == "on")
	}
	if err != nil {
		return err
	}
	upstreamreq.SetReplayableBody(req, body)
	req.TransferEncoding = nil
	return nil
}

func applyClaudeFastMode(body []byte, headers http.Header, enabled bool) ([]byte, error) {
	editor, err := codec.ParseRawObject(body)
	if err != nil {
		return nil, err
	}
	upstreamreq.SetClaudeFastBeta(headers, enabled)
	if enabled {
		editor.SetString("speed", "fast")
	} else {
		// 部分模型只要出现 speed 就需要 beta 头，关闭时一并移除。
		editor.Delete("speed")
	}
	return editor.Bytes(), nil
}
