package responses

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

const responsesTurnKey = "__responses_session_turn"

func beginResponsesTurn(c *gin.Context, manager *session.SessionManager, body []byte, conversationID string) error {
	if manager == nil {
		return nil
	}
	if _, exists := c.Get(responsesTurnKey); exists {
		return nil
	}
	previous := strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String())
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if respitems.IsResponsesCompactionType(item.Get("type").String()) {
			previous = ""
			break
		}
	}
	var turn *session.Turn
	var err error
	if previous == "" {
		turn, err = manager.BeginIndependentTurn(c.Request.Context(), conversationID)
	} else {
		turn, err = manager.BeginTurn(c.Request.Context(), previous, conversationID)
	}
	if err != nil {
		return err
	}
	c.Set(responsesTurnKey, turn)
	providers.BindResponseSession(c, turn.Snapshot)
	return nil
}

func closeResponsesTurn(c *gin.Context) {
	if value, ok := c.Get(responsesTurnKey); ok {
		value.(*session.Turn).Close()
	}
}

type sessionCommitError struct{ Err error }

func (e *sessionCommitError) Error() string            { return e.Err.Error() }
func (e *sessionCommitError) Unwrap() error            { return e.Err }
func (e *sessionCommitError) LocalResponseError() bool { return true }

// commitResponsesTurn 共用普通、流式和 compact 的提交责任；已交付工具后的收尾有独立上限。
func commitResponsesTurn(c *gin.Context, manager *session.SessionManager, request *types.ResponsesRequest, output []types.ResponsesItem, tokens int, responseID, owner string, compact, delivered bool) error {
	validateCompaction := compact || respitems.ResponsesItemsContainCompaction(output)
	var input []types.ResponsesItem
	if !compact {
		var err error
		input, err = parseInputToItems(request.Input)
		if err != nil {
			return &sessionCommitError{Err: err}
		}
		for _, item := range input {
			if item.Type == "compaction_trigger" {
				validateCompaction = true
				break
			}
		}
	}
	// 自动压缩同样会替换历史，必须在裁剪窗口和提交前验证完整性。
	if validateCompaction {
		if err := respitems.ValidateResponsesCompactionOutput(output); err != nil {
			return &sessionCommitError{Err: err}
		}
	}
	items := output
	if !compact {
		items = respitems.ResponsesTurnItems(input, output)
	}
	if manager == nil {
		return nil
	}
	if responseID == "" {
		return &sessionCommitError{Err: fmt.Errorf("Responses 响应缺少 ID，无法发布可恢复历史")}
	}
	value, ok := c.Get(responsesTurnKey)
	if !ok {
		return &sessionCommitError{Err: fmt.Errorf("Responses 请求缺少调用前历史快照")}
	}
	turn := value.(*session.Turn)
	ctx := c.Request.Context()
	if delivered {
		// 只有已交付工具后的收尾脱离请求取消，并设置独立上限。
		// 正常提交沿用请求 Context，避免长历史编码与锁等待耗尽额外的 10 秒预算。
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
	}
	replace := compact || c.GetBool(upstreamreq.ContextKeyResponsesHistoryBoundary)
	// input 已按协议解析，图片检测无需再次解码含 base64 的整份请求正文。
	vision := false
	for _, item := range input {
		if visionmedia.ResponsesItemHasVisionContent(item) {
			vision = true
			break
		}
	}
	if err := turn.Commit(ctx, items, tokens, vision, responseID, owner, replace); err != nil {
		return &sessionCommitError{Err: fmt.Errorf("保存 Responses 历史失败: %w", err)}
	}
	if replace || respitems.ResponsesItemsContainCompaction(items) {
		session.DefaultResponseChainManager().Clear(turn.Snapshot.ConversationID)
	}
	return nil
}
