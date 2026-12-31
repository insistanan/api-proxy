package llmgate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

// Embed 只在指定的向量空间内计算，不能把故障转移到不同模型。
func (c *Caller) Embed(ctx context.Context, id, model string, dim int, texts []string) (out [][]float32, err error) {
	kind := scheduler.ChannelKindEmbeddings
	sel, err := c.ChannelScheduler.SelectMappedChannel(kind, id)
	if err != nil {
		return nil, err
	}

	outcome := scheduler.ChannelHealthNeutral
	defer func() { sel.Permit.Finish(outcome) }()
	up := sel.Upstream
	if err = config.ValidateEmbeddingsUpstream(up); err != nil {
		return nil, err
	}
	if dim != up.EmbeddingsDimensions {
		return nil, fmt.Errorf("渠道维度已变化，请重新选择模型")
	}
	urls := c.ChannelScheduler.GetSortedURLsForChannel(kind, sel.ChannelIndex, up.GetAllBaseURLs())
	if len(urls) == 0 {
		return nil, fmt.Errorf("向量渠道没有可用地址")
	}
	base := urls[0].URL
	target := up.ForBaseURL(base)
	failed := map[string]bool{}
	var key string
	for range up.APIKeys {
		key, err = c.CfgManager.GetNextAPIKey(&target, failed, "Embeddings")
		if err != nil {
			return nil, err
		}
		if !c.ChannelScheduler.ShouldSuspendKey(base, key, sel.ChannelIndex, kind) {
			break
		}
		failed[key] = true
		key = ""
	}
	if key == "" {
		return nil, fmt.Errorf("向量渠道没有可用连接")
	}
	payload := map[string]any{"model": model, "input": texts, "encoding_format": "float"}
	if dim > 0 {
		payload["dimensions"] = dim
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	url := upstreamreq.BuildUpstreamURL(base, "/v1", "/embeddings", up.UseFullURL)
	ctx, cancel := context.WithTimeout(upstreamcontrol.WithScope(ctx), 60*time.Second)
	defer cancel()
	// 读取拒绝正文的短期限只中止 HTTP 传输，不能把已收到的拒绝记为调用方取消。
	requestCtx, stopRequest := context.WithCancel(ctx)
	defer stopRequest()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("向量渠道地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	upstreamreq.SetAuthenticationHeader(req.Header, key)
	sch := c.ChannelScheduler
	sch.RecordRequestStart(base, key, sel.ChannelIndex, kind)
	mid := sch.RecordRequestConnected(base, key, model, sel.ChannelIndex, kind)
	selection := &SelectedChannel{Kind: kind, ChannelIndex: sel.ChannelIndex, Upstream: up}
	trace := &callLogContext{CallMetadata: CallMetadata{RequestID: logger.NewRequestID(), APIType: "ai_embedding"}}
	started := time.Now()
	status := 0
	var usage types.Usage
	var reason string
	defer func() {
		state, detail := "completed", ""
		if err != nil {
			state, detail = "failed", err.Error()
			if ctxErr := ctx.Err(); ctxErr != nil && (status == 0 || status == http.StatusOK) {
				state, reason = httpclient.ContextFailure(ctxErr, status)
			} else if reason == "" {
				reason = "invalid_embedding"
			}
			if ctx.Err() != nil || status == http.StatusTooManyRequests && !up.Ignore429 || upstreamcontrol.IsLocalError(err) {
				c.recordFinalizeNeutral(base, key, selection, mid)
			} else {
				outcome = scheduler.ChannelHealthFailure
				c.recordFinalizeFailure(base, key, selection, mid)
			}
		} else {
			outcome = scheduler.ChannelHealthSuccess
			sch.RecordRequestFinalizeSuccess(base, key, sel.ChannelIndex, mid, &usage, kind)
			sch.RecordRequestEnd(base, key, sel.ChannelIndex, kind)
		}
		c.recordAttempt(selection, up, trace, logger.NewRequestID(), model, base, key, state, status, err == nil, started, reason, detail, false, &usage)
	}()
	req = req.WithContext(httpclient.WithSendObserver(req.Context(), func() { trace.sent = true }))
	res, err := httpclient.SendForUpstream(req, 60*time.Second, c.CfgManager, &target, key)
	if err != nil {
		reason = httpclient.SendErrorType(err)
		if upstreamcontrol.IsLocalError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("向量请求失败: %w", upstreamreq.RedactError(err, []string{url}, key))
	}
	defer res.Body.Close()
	status = res.StatusCode
	if status != http.StatusOK {
		if status >= 200 && status < 300 {
			reason = "unexpected_response_format"
		} else {
			reason = httpclient.ReadRejectionType(requestCtx, res, stopRequest)
		}
		return nil, fmt.Errorf("向量渠道 %s 返回 HTTP %d", up.Name, status)
	}
	b, err := readBoundedResponse(res)
	if err != nil {
		reason = httpclient.BodyErrorType(err, "read_response")
		return nil, err
	}
	var data struct {
		Model string
		Data  []struct {
			Index     int
			Embedding []float32
		}
		Usage struct {
			Prompt int `json:"prompt_tokens"`
		}
	}
	if err = json.Unmarshal(b, &data); err != nil {
		reason = "invalid_response"
		return nil, fmt.Errorf("无法解析向量结果: %w", err)
	}
	if data.Model != "" && data.Model != model {
		return nil, fmt.Errorf("实际返回模型 %s 与选定的 %s 不一致", data.Model, model)
	}
	usage.InputTokens = data.Usage.Prompt
	if len(data.Data) != len(texts) {
		if upstreamreq.IsUpstreamErrorEnvelope(b) {
			reason = upstreamreq.ResponseErrorType(status, b)
		}
		return nil, fmt.Errorf("向量结果数量不匹配")
	}
	out = make([][]float32, len(texts))
	for _, r := range data.Data {
		if r.Index < 0 || r.Index >= len(out) || out[r.Index] != nil || len(r.Embedding) == 0 || dim > 0 && len(r.Embedding) != dim {
			return nil, fmt.Errorf("向量结果的编号或维度无效")
		}
		out[r.Index] = r.Embedding
	}
	return out, nil
}
