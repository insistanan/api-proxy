package streams

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

// NativeJSONSpec 描述保留原生协议的非流式 JSON 代理入口。
type NativeJSONSpec struct {
	PreRoute         func(*proxycore.ProxyContext, []byte, string, string, time.Time) bool
	Kind             scheduler.ChannelKind
	LogName          string
	Path             string
	ValidateUpstream func(*config.UpstreamConfig) error
	ExtractPrompts   func(map[string]any) []string
	EditPayload      func(map[string]any, *config.UpstreamConfig)
}

func (s NativeJSONSpec) Handler(env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler) http.HandlerFunc {
	spec := proxycore.ProtocolSpec{
		Kind:                 s.Kind,
		PreRoute:             s.PreRoute,
		LogName:              s.LogName,
		ParseRequest:         s.parseRequest,
		BuildUpstreamRequest: s.buildUpstreamRequest,
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, _ *config.UpstreamConfig, _ string, body []byte, start time.Time) (*types.Usage, error) {
			return ForwardJSONWithUsage(common.HTTPContext(core), resp, env, start, body, s.LogName)
		},
	}
	return common.Handle(func(c *common.Context) {
		common.RunProxyRequest(c, env, cfg, sch, spec)
	})
}

func (s NativeJSONSpec) parseRequest(c *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
	if len(body) == 0 {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "Invalid " + s.LogName + " request body"})
		return "", false, nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "Invalid " + s.LogName + " request body", "detail": err.Error()})
		return "", false, nil, false
	}
	model, _ := payload["model"].(string)
	model = strings.TrimSpace(model)
	if model == "" {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "model is required"})
		return "", false, nil, false
	}
	return model, false, s.ExtractPrompts(payload), true
}

func (s NativeJSONSpec) buildUpstreamRequest(core *proxycore.ProxyContext, upstream *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
	if err := s.ValidateUpstream(upstream); err != nil {
		return nil, err
	}
	rewritten, err := s.RewriteBody(body, upstream)
	if err != nil {
		return nil, err
	}
	incoming := core.Request
	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", s.Path, upstream.UseFullURL)
	req, err := http.NewRequestWithContext(incoming.Context(), http.MethodPost, url, bytes.NewReader(rewritten))
	if err != nil {
		return nil, &config.ConfigError{Message: fmt.Sprintf("创建 %s 请求失败: %s", s.LogName, err)}
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(incoming.Header, req.URL.Host)
	req.Header.Set("Content-Type", "application/json")
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	return req, nil
}

// RewriteBody 保留原生 JSON 字段和数字精度，只应用配置改写并剥离网关路由元数据。
func (s NativeJSONSpec) RewriteBody(body []byte, upstream *config.UpstreamConfig) ([]byte, error) {
	var payload map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("解析 %s 请求体失败: %w", s.LogName, err)}
	}
	model, ok := payload["model"].(string)
	if !ok || strings.TrimSpace(model) == "" {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("model is required")}
	}
	if mapped := config.ResolveUpstreamModel(model, upstream); strings.TrimSpace(mapped) != "" {
		payload["model"] = mapped
	}
	if s.EditPayload != nil {
		s.EditPayload(payload, upstream)
	}
	// 旧版快捷测试会把仅用于网关观测的会话标识放进 metadata。
	if metadata, ok := payload["metadata"].(map[string]any); ok {
		if purpose, _ := metadata["purpose"].(string); strings.EqualFold(strings.TrimSpace(purpose), "quick_test") {
			for _, field := range []string{"user_id", "session_id", "thread_id"} {
				delete(metadata, field)
			}
		}
	}
	upstreamreq.StripRoutingMetadata(payload)
	result, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return nil, &proxycore.RequestValidationError{Err: err}
	}
	return result, nil
}
