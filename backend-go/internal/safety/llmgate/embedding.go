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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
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
	defer func() {
		state, reason, detail := "completed", "", ""
		if err != nil {
			state, reason, detail = "failed", "embedding", err.Error()
			if ctx.Err() != nil || status == 429 || upstreamcontrol.IsLocalError(err) {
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
		if upstreamcontrol.IsLocalError(err) {
			return nil, err
		}
		return nil, fmt.Errorf("向量请求失败: %s", redactCallText(err.Error(), key))
	}
	defer res.Body.Close()
	status = res.StatusCode
	if status != 200 {
		return nil, fmt.Errorf("向量渠道 %s 返回 HTTP %d", up.Name, status)
	}
	b, err := readBoundedResponse(res)
	if err != nil {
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
		return nil, fmt.Errorf("无法解析向量结果: %w", err)
	}
	if data.Model != "" && data.Model != model {
		return nil, fmt.Errorf("实际返回模型 %s 与选定的 %s 不一致", data.Model, model)
	}
	usage.InputTokens = data.Usage.Prompt
	if len(data.Data) != len(texts) {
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
