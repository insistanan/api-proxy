package embeddings

import (
	"context"
	"encoding/json"
	"insistanan/api-proxy/internal/proxycore"
	"strings"
	"time"
)

func serveLocal(c *proxycore.ProxyContext, body []byte, model string, embed Local) bool {
	if !strings.HasPrefix(model, "local/") {
		return false
	}
	var req struct {
		Input      json.RawMessage
		Dimensions int
		Format     string `json:"encoding_format"`
		Type       string `json:"input_type"`
	}
	fail := func(code int, message string) bool {
		c.WriteError(code, "INVALID_REQUEST_BODY", message)
		return true
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Format != "" && req.Format != "float" {
		return fail(400, "本地模型仅支持 float 格式")
	}
	var texts []string
	if err := json.Unmarshal(req.Input, &texts); err != nil {
		var one string
		if err = json.Unmarshal(req.Input, &one); err != nil {
			return fail(400, "请输入文本或文本数组")
		}
		texts = []string{one}
	}
	if len(texts) == 0 || len(texts) > 32 {
		return fail(400, "每批支持 1 至 32 条文本")
	}
	for _, text := range texts {
		if len(text) > 32768 || strings.TrimSpace(text) == "" {
			return fail(400, "文本为空或超过 32 KiB")
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	vectors, tokens, err := embed(ctx, strings.TrimPrefix(model, "local/"), texts, req.Type == "query")
	if err != nil {
		c.WriteError(503, "LOCAL_EMBEDDING_UNAVAILABLE", "本地向量模型不可用，请检查安装和运行状态")
		return true
	}
	data := make([]map[string]any, len(vectors))
	for i, v := range vectors {
		if req.Dimensions != 0 && req.Dimensions != len(v) {
			return fail(400, "请求维度与模型不匹配")
		}
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": v}
	}
	c.JSON(200, map[string]any{"object": "list", "model": model, "data": data, "usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens}})
	return true
}
