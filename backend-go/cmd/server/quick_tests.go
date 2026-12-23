package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// 后台测试复用真实代理入口，沿用鉴权、限流、协议转换、日志与用量记录。
func (a *app) runQuickTest(ctx context.Context, plan modelcatalog.QuickTestPlan, input modelcatalog.QuickTestInput, progress func(modelcatalog.QuickTestResult)) (modelcatalog.QuickTestResult, error) {
	result := modelcatalog.QuickTestResult{Kind: input.Kind}
	upstreams, _, err := a.infra.cfgManager.GetChannelConfig(plan.Protocol)
	if err != nil {
		return result, err
	}
	index := -1
	for i, upstream := range upstreams {
		if upstream.ID == plan.ChannelID && upstream.Status != config.ChannelStatusDeleted {
			index = i
			break
		}
	}
	if index < 0 {
		return result, fmt.Errorf("测试渠道已不存在")
	}
	var body map[string]any
	if err := json.Unmarshal(input.Body, &body); err != nil {
		return result, err
	}
	id := uuid.NewString()
	metadata := map[string]any{"channel_index": index, "purpose": "quick_test"}
	if plan.Protocol != "embeddings" && plan.Protocol != "decisions" {
		metadata["user_id"], metadata["session_id"], metadata["thread_id"] = id, id, "thread-"+id
	}
	body["metadata"] = metadata
	if plan.Protocol != "gemini" {
		body["model"] = plan.Model
	}
	if plan.Protocol == "chat" {
		body["stream_options"] = map[string]bool{"include_usage": true}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return result, err
	}
	paths := map[string]string{"messages": "/v1/messages", "responses": "/v1/responses", "chat": "/v1/chat/completions",
		"images": "/v1/images/generations", "embeddings": "/v1/embeddings", "decisions": "/v1/decisions"}
	path := paths[plan.Protocol]
	if plan.Protocol == "gemini" {
		path = "/v1beta/models/" + url.PathEscape(strings.TrimPrefix(plan.Model, "models/")) + ":streamGenerateContent"
	}
	if path == "" {
		return result, fmt.Errorf("测试协议无效")
	}
	timeout := 90 * time.Second
	if plan.Protocol == "images" {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(upstreamcontrol.WithBackgroundAdmission(ctx), timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+path, bytes.NewReader(data))
	if err != nil {
		return result, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-api-key", a.infra.envCfg.AccessKey())
	request.Header.Set("x-proxy-purpose", "quick_test")
	request.Header.Set("X-Channel-ID", plan.ChannelID)
	request.Header.Set("x-proxy-test-effort", input.Effort)
	writer := modelcatalog.NewQuickTestWriter(plan.Protocol, input, progress)
	common.ServeInternal(a.infra.engine, writer, request)
	result, err = writer.Finish()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		message := err.Error()
		for _, key := range append(append([]string{}, upstreams[index].APIKeys...), a.infra.envCfg.AccessKey()) {
			if key != "" {
				message = strings.ReplaceAll(message, key, "[REDACTED]")
			}
		}
		err = errors.New(sensitive.RedactAuditText(message))
	}
	return result, err
}
