package responses

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// 避免将缺省会话管理器装入非 nil 接口，使历史缺失仍返回协议错误。
func responseSessions(manager *session.SessionManager) providers.ResponseSessions {
	if manager == nil {
		return nil
	}
	return manager
}

func parseResponsesEnvelopeCached(c *common.Context, body []byte) (*types.ResponsesRequest, error) {
	state := common.RequestState(c)
	if state.ResponsesRequest != nil && common.SameBodySlice(state.ResponsesRequestBody, body) {
		return state.ResponsesRequest, nil
	}
	parsed, err := types.ParseResponsesRequestEnvelope(body)
	if err != nil {
		return nil, err
	}
	state.ResponsesRequest = &parsed
	state.ResponsesRequestBody = body
	return state.ResponsesRequest, nil
}

func beginResponsesTurn(c *common.Context, manager *session.SessionManager, body []byte, conversationID string) error {
	if manager == nil {
		return nil
	}
	if common.RequestState(c).ResponsesTurn != nil {
		return nil
	}
	var previous string
	if req, err := parseResponsesEnvelopeCached(c, body); err == nil && req != nil {
		previous = strings.TrimSpace(req.PreviousResponseID)
		if previous != "" && respitems.ResponsesItemsContainCompactionFromInput(req.Input) {
			previous = ""
		}
	} else {
		previous = strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String())
		if previous != "" {
			for _, item := range gjson.GetBytes(body, "input").Array() {
				if respitems.IsResponsesCompactionType(item.Get("type").String()) {
					previous = ""
					break
				}
			}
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
	common.RequestState(c).ResponsesTurn = turn
	common.BindResponseSession(c, turn.Snapshot)
	return nil
}

func closeResponsesTurn(c *common.Context) {
	if turn := common.RequestState(c).ResponsesTurn; turn != nil {
		turn.Close()
	}
}

type sessionCommitError struct{ Err error }

func (e *sessionCommitError) Error() string            { return e.Err.Error() }
func (e *sessionCommitError) Unwrap() error            { return e.Err }
func (e *sessionCommitError) LocalResponseError() bool { return true }

// commitResponsesTurn 共用普通、流式和 compact 的提交责任；已交付工具后的收尾有独立上限。
func commitResponsesTurn(c *common.Context, manager *session.SessionManager, request *types.ResponsesRequest, output []types.ResponsesItem, tokens int, responseID, owner string, compact, delivered bool) error {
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
	turn := common.RequestState(c).ResponsesTurn
	if turn == nil {
		return &sessionCommitError{Err: fmt.Errorf("Responses 请求缺少调用前历史快照")}
	}
	ctx := c.Request.Context()
	if delivered {
		// 只有已交付工具后的收尾脱离请求取消，并设置独立上限。
		// 正常提交沿用请求 Context，避免长历史编码与锁等待耗尽额外的 10 秒预算。
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
	}
	replace := compact || common.RequestState(c).HistoryBoundary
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
