package responses

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// 引用使用随机身份，并绑定网关认证范围，客户端无需额外提供会话头。
func compactionScope(env *config.EnvConfig) string {
	sum := sha256.Sum256([]byte("responses-compaction\x00" + env.Current().ProxyAccessKey))
	return hex.EncodeToString(sum[:])
}

func expandCompactionReferences(c *gin.Context, env *config.EnvConfig, manager *session.SessionManager, body []byte) ([]byte, error) {
	scope := compactionScope(env)
	expanded, changed, err := respitems.ExpandProxyCompactions(body, func(id string) ([]types.ResponsesItem, error) {
		if manager == nil {
			return nil, fmt.Errorf("网关摘要引用需要会话存储")
		}
		items, err := manager.ResolveCompaction(c.Request.Context(), id, scope)
		if err == nil && c.GetString(upstreamreq.ContextKeyLocalCompactionResponseID) == "" {
			c.Set(upstreamreq.ContextKeyLocalCompactionResponseID, id)
		}
		return items, err
	})
	if err != nil {
		return nil, err
	}
	if changed {
		c.Set(upstreamreq.ContextKeyLocalCompaction, true)
	}
	return expanded, nil
}

func prepareSummaryCompaction(c *gin.Context, env *config.EnvConfig, manager *session.SessionManager, spec proxycore.ProtocolSpec, body []byte, conversationID string, compact bool) (proxycore.ProtocolSpec, []byte, error) {
	if manager == nil {
		return spec, nil, fmt.Errorf("文本摘要压缩需要持久化会话存储")
	}
	if err := manager.RequireCompactionStore(c.Request.Context()); err != nil {
		return spec, nil, err
	}
	if err := beginResponsesTurn(c, manager, body, conversationID); err != nil {
		return spec, nil, err
	}
	value, ok := c.Get(responsesTurnKey)
	if !ok {
		return spec, nil, fmt.Errorf("压缩请求缺少历史快照")
	}
	turn := value.(*session.Turn)
	summaryBody, err := respitems.BuildProxyCompactionSummary(body, turn.Snapshot.Messages)
	if err != nil {
		return spec, nil, err
	}
	stream := !compact && gjson.GetBytes(body, "stream").Bool()
	model := gjson.GetBytes(body, "model").String()
	scope := compactionScope(env)
	spec.HandleSuccess = func(c *gin.Context, resp *http.Response, up *config.UpstreamConfig, apiKey string, requestBody []byte, start time.Time) (*types.Usage, error) {
		return finishSummaryCompaction(c, resp, up, requestBody, env, turn, scope, model, compact, stream)
	}
	return spec, summaryBody, nil
}

// 保存摘要和历史边界后才交付成功，失败时保留原历史。
func finishSummaryCompaction(c *gin.Context, resp *http.Response, up *config.UpstreamConfig, requestBody []byte, env *config.EnvConfig, turn *session.Turn, scope, model string, compact, stream bool) (*types.Usage, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取摘要响应失败: %w", err)
	}
	decoded, changed, err := codec.DecompressResponseBodyIfNeeded(resp, body, env.Current().MaxRequestBodySize)
	if err != nil {
		return nil, fmt.Errorf("解压摘要响应失败: %w", err)
	}
	if changed {
		body = decoded
	}
	usage := tokenusage.ExtractJSONUsage(body)
	response, err := converters.ConvertUpstreamResponseToResponses(up.ServiceType, requestBody, body, "", providers.ResponseToolsForRequest(c))
	if err != nil {
		return usage, err
	}
	normalized, err := codec.MarshalJSONNoEscape(response)
	if err != nil {
		return usage, err
	}
	normalized, err = pipeline.RunAttachedPostResponseHooks(c.Request.Context(), c, normalized, resp)
	if err != nil {
		return usage, err
	}
	if err := json.Unmarshal(normalized, response); err != nil {
		return usage, fmt.Errorf("解析已还原摘要失败: %w", err)
	}
	text, err := compactionSummaryText(response)
	if err != nil {
		return usage, err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return usage, &sessionCommitError{Err: fmt.Errorf("生成摘要引用失败: %w", err)}
	}
	id := respitems.ProxyCompactionIDPrefix + hex.EncodeToString(random[:])
	item := types.ResponsesItem{ID: "cmp_" + hex.EncodeToString(random[:]), Type: "compaction", EncryptedContent: respitems.ProxyCompactionPrefix + id}
	result := types.ResponsesResponse{
		ID: id, Object: "response", Model: model, Status: "completed",
		Output: []types.ResponsesItem{item}, Usage: response.Usage, CreatedAt: time.Now().Unix(),
	}
	if compact {
		result.Object = "response.compaction"
	}
	delivery, err := encodeCompactionDelivery(result, stream)
	if err != nil {
		return usage, &sessionCommitError{Err: err}
	}
	ref := session.CompactionReference{ID: id, Scope: scope, Items: []types.ResponsesItem{{
		ID: "msg_" + hex.EncodeToString(random[:]), Type: "message", Role: "user",
		Content: []types.ContentBlock{{Type: "input_text", Text: text}},
	}}}
	if err := turn.CommitCompaction(c.Request.Context(), ref.Items, ref); err != nil {
		return usage, &sessionCommitError{Err: fmt.Errorf("保存压缩摘要失败: %w", err)}
	}
	session.DefaultResponseChainManager().Clear(turn.Snapshot.ConversationID)
	proxycore.MarkRequestLogFirstToken(c)
	if stream {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		return usage, common.WriteStream(c.Writer, c.Writer, delivery)
	}
	return usage, common.WriteJSONResponse(c, http.StatusOK, delivery)
}

func compactionSummaryText(response *types.ResponsesResponse) (string, error) {
	if response.Status != "completed" || len(response.IncompleteDetails) != 0 {
		return "", fmt.Errorf("摘要未完整生成，保留压缩前历史")
	}
	var texts []string
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Status != "" && item.Status != "completed" {
			return "", fmt.Errorf("摘要响应包含未完成条目或非文本输出")
		}
		if text, ok := item.Content.(string); ok {
			texts = append(texts, text)
			continue
		}
		encoded, err := json.Marshal(item.Content)
		if err != nil {
			return "", err
		}
		var parts []types.ContentBlock
		if err := json.Unmarshal(encoded, &parts); err != nil {
			return "", fmt.Errorf("解析摘要文本失败: %w", err)
		}
		for _, part := range parts {
			if part.Type != "output_text" && part.Type != "text" {
				return "", fmt.Errorf("摘要响应包含非文本内容 %q", part.Type)
			}
			texts = append(texts, part.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" {
		return "", fmt.Errorf("摘要响应为空，保留压缩前历史")
	}
	return text, nil
}

func encodeCompactionDelivery(response types.ResponsesResponse, stream bool) ([]byte, error) {
	if !stream {
		return json.Marshal(response)
	}
	created := response
	created.Status, created.Output = "in_progress", []types.ResponsesItem{}
	events := []map[string]any{
		{"type": "response.created", "response": created},
		{"type": "response.output_item.added", "output_index": 0, "item": response.Output[0]},
		{"type": "response.output_item.done", "output_index": 0, "item": response.Output[0]},
		{"type": "response.completed", "response": response},
	}
	var delivery strings.Builder
	for index, event := range events {
		event["sequence_number"] = index
		body, err := json.Marshal(event)
		if err != nil {
			return nil, fmt.Errorf("编码压缩事件失败: %w", err)
		}
		delivery.WriteString("event: " + event["type"].(string) + "\ndata: " + string(body) + "\n\n")
	}
	return []byte(delivery.String()), nil
}
