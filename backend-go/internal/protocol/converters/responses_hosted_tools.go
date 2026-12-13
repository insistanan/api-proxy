package converters

import (
	"bytes"
	"fmt"
	"maps"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/protocol/types"
)

var (
	hostedWebSearchNeedle = []byte("web_search")
	hostedUnicodeNeedle   = []byte(`\u`)
)

// Responses 内置托管搜索无法由非 Responses 上游执行。转换前按目标协议
// 显式移除工具声明、强制选择和历史调用，避免把“服务器搜索”伪装成客户端函数。
func isHostedResponsesToolType(toolType string) bool {
	return toolType == "web_search" || toolType == "web_search_preview"
}

func isHostedResponsesToolChoice(raw interface{}) bool {
	choice, ok := raw.(map[string]interface{})
	if !ok {
		return false
	}
	toolType, _ := choice["type"].(string)
	return isHostedResponsesToolType(toolType)
}

// filterHostedResponsesToolList 返回移除内置搜索后的工具列表。
// namespace 的空壳会一并移除，其他无法解析的条目原样保留给后续校验。
func filterHostedResponsesToolList(raw interface{}) (interface{}, int) {
	list, err := interfaceSlice(raw)
	if err != nil {
		return raw, 0
	}
	out := make([]interface{}, 0, len(list))
	removed := 0
	for _, entry := range list {
		tool, ok := entry.(map[string]interface{})
		if !ok {
			out = append(out, entry)
			continue
		}
		toolType, _ := tool["type"].(string)
		if isHostedResponsesToolType(toolType) {
			removed++
			continue
		}
		if toolType != "namespace" {
			out = append(out, entry)
			continue
		}
		childrenRaw := tool["tools"]
		if childrenRaw == nil {
			childrenRaw = tool["children"]
		}
		children, childRemoved := filterHostedResponsesToolList(childrenRaw)
		removed += childRemoved
		childList, _ := children.([]interface{})
		if childRemoved > 0 && len(childList) == 0 {
			continue
		}
		if childRemoved > 0 {
			cloned := maps.Clone(tool)
			cloned["tools"] = children
			delete(cloned, "children")
			out = append(out, cloned)
			continue
		}
		out = append(out, entry)
	}
	return out, removed
}

// filterHostedResponsesItems 移除内置搜索历史。tool_search_output 只包含
// 内置搜索工具时，连同对应的 tool_search_call 一起移除，避免留下悬空调用。
func filterHostedResponsesItems(items []types.ResponsesItem) ([]types.ResponsesItem, int) {
	hostedToolSearchOutputs := make(map[string]bool)
	for _, item := range items {
		if item.Type != "tool_search_output" || item.CallID == "" {
			continue
		}
		filtered, removed := filterHostedResponsesToolList(item.Tools)
		if removed == 0 {
			continue
		}
		if list, ok := filtered.([]interface{}); ok && len(list) == 0 {
			hostedToolSearchOutputs[item.CallID] = true
		}
	}

	out := make([]types.ResponsesItem, 0, len(items))
	removed := 0
	for _, item := range items {
		switch item.Type {
		case "web_search_call":
			removed++
			continue
		case "additional_tools", "tool_search_output":
			filtered, count := filterHostedResponsesToolList(item.Tools)
			if count == 0 {
				out = append(out, item)
				continue
			}
			removed += count
			if list, ok := filtered.([]interface{}); ok && len(list) == 0 {
				continue
			}
			item.Tools = filtered
			out = append(out, item)
		case "tool_search_call":
			if hostedToolSearchOutputs[item.CallID] {
				removed++
				continue
			}
			out = append(out, item)
		default:
			out = append(out, item)
		}
	}
	return out, removed
}

// stripHostedToolsForConvertedUpstream 只修改 Responses 请求中受影响的字段，
// 保留其他扩展字段的原始形态。返回移除项数量，供上层记录显式降级日志。
func stripHostedToolsForConvertedUpstream(body []byte) ([]byte, int, error) {
	if !bytes.Contains(body, hostedWebSearchNeedle) && !bytes.Contains(body, hostedUnicodeNeedle) {
		return body, 0, nil
	}
	if !gjson.ValidBytes(body) {
		// 非法 JSON 交给既有校验给出明确错误。
		return body, 0, nil
	}
	result := body
	removed := 0

	if tools := gjson.GetBytes(result, "tools"); tools.Exists() && (strings.Contains(tools.Raw, "web_search") || strings.Contains(tools.Raw, `\u`)) {
		filtered, count := filterHostedResponsesToolList(tools.Value())
		if count > 0 {
			removed += count
			var err error
			if list, ok := filtered.([]interface{}); ok && len(list) == 0 {
				result, err = sjson.DeleteBytes(result, "tools")
			} else {
				result, err = sjson.SetBytes(result, "tools", filtered)
			}
			if err != nil {
				return nil, 0, fmt.Errorf("移除 Responses 内置搜索工具失败: %w", err)
			}
		}
	}

	if input := gjson.GetBytes(result, "input"); input.Exists() && input.IsArray() {
		needsFilter := false
		input.ForEach(func(_, item gjson.Result) bool {
			switch item.Get("type").String() {
			case "web_search_call":
				needsFilter = true
			case "additional_tools", "tool_search_output":
				if strings.Contains(item.Get("tools").Raw, "web_search") {
					needsFilter = true
				}
			}
			return !needsFilter
		})
		if needsFilter {
			items, err := parseResponsesInput(input.Value())
			if err != nil {
				return nil, 0, fmt.Errorf("解析 Responses input 以移除内置搜索历史失败: %w", err)
			}
			filtered, count := filterHostedResponsesItems(items)
			if count > 0 {
				removed += count
				var err error
				result, err = sjson.SetBytes(result, "input", filtered)
				if err != nil {
					return nil, 0, fmt.Errorf("移除 Responses 内置搜索历史失败: %w", err)
				}
			}
		}
	}

	var err error
	choice := gjson.GetBytes(result, "tool_choice")
	if choice.Exists() && isHostedResponsesToolChoice(choice.Value()) {
		result, err = sjson.DeleteBytes(result, "tool_choice")
		if err != nil {
			return nil, 0, fmt.Errorf("移除 Responses 内置搜索 tool_choice 失败: %w", err)
		}
		removed++
	}

	if removed > 0 {
		tools := gjson.GetBytes(result, "tools")
		// 动态声明也可能是唯一剩余工具，不能只看顶层 tools 就清除选择约束。
		definitions, definitionsErr := collectResponsesToolDefinitions(tools.Value(), gjson.GetBytes(result, "input").Value())
		if definitionsErr != nil {
			return nil, 0, &types.InvalidRequestError{Err: fmt.Errorf("读取剩余 Responses 工具声明失败: %w", definitionsErr)}
		}
		if len(definitions) == 0 {
			result, err = sjson.DeleteBytes(result, "tool_choice")
			if err != nil {
				return nil, 0, fmt.Errorf("移除 Responses tool_choice 失败: %w", err)
			}
			result, err = sjson.DeleteBytes(result, "parallel_tool_calls")
			if err != nil {
				return nil, 0, fmt.Errorf("移除 Responses parallel_tool_calls 失败: %w", err)
			}
		}
	}
	return result, removed, nil
}

// stripHostedToolsFromSession 返回移除了内置搜索历史的会话副本，不修改调用方持有的会话。
func stripHostedToolsFromSession(sess *types.Session) (*types.Session, int) {
	if sess == nil || len(sess.Messages) == 0 {
		return sess, 0
	}
	filtered, removed := filterHostedResponsesItems(sess.Messages)
	if removed == 0 {
		return sess, 0
	}
	cloned := *sess
	cloned.Messages = filtered
	return &cloned, removed
}
