package converters

import (
	"fmt"
	"maps"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/types"
)

// collectResponsesToolDefinitions 只读取工具声明及顶层 additional_tools/tool_search_output，
// 按工具身份合并动态发现，避免把业务结果里的同名对象误认为工具定义。
func collectResponsesToolDefinitions(toolsRaw interface{}, inputRaws ...interface{}) ([]map[string]interface{}, error) {
	definitions, err := normalizeMapSlice(toolsRaw)
	if err != nil {
		return nil, err
	}
	for _, raw := range inputRaws {
		var items []types.ResponsesItem
		switch input := raw.(type) {
		case nil, string:
			continue
		case []types.ResponsesItem:
			items = input
		default:
			items, err = parseResponsesInput(input)
			if err != nil {
				return nil, err
			}
		}
		for _, item := range items {
			if item.Type != "tool_search_output" && item.Type != "additional_tools" {
				continue
			}
			if item.Type == "additional_tools" && item.Tools == nil {
				return nil, fmt.Errorf("additional_tools 的 tools 必须是数组")
			}
			found, err := normalizeMapSlice(item.Tools)
			if err != nil {
				return nil, fmt.Errorf("%s 的 tools 无效: %w", item.Type, err)
			}
			definitions = append(definitions, found...)
		}
	}
	return mergeResponseToolDefinitions(definitions)
}

func mergeResponseToolDefinitions(definitions []map[string]interface{}) ([]map[string]interface{}, error) {
	result := make([]map[string]interface{}, 0, len(definitions))
	indices := make(map[string]int)
	for _, definition := range definitions {
		key := responseToolDefinitionKey(definition)
		position, exists := indices[key]
		if !exists {
			indices[key] = len(result)
			result = append(result, maps.Clone(definition))
			continue
		}
		if normalizeResponsesToolDefinition(definition).ToolType == "namespace" {
			left, err := namespaceChildren(result[position])
			if err != nil {
				return nil, err
			}
			right, err := namespaceChildren(definition)
			if err != nil {
				return nil, err
			}
			merged, err := mergeResponseToolDefinitions(append(left, right...))
			if err != nil {
				return nil, err
			}
			result[position]["tools"] = merged
			delete(result[position], "children")
		} else {
			left, err := codec.CanonicalJSON(result[position])
			if err != nil {
				return nil, fmt.Errorf("规范化工具 %s 定义失败: %w", key, err)
			}
			right, err := codec.CanonicalJSON(definition)
			if err != nil {
				return nil, fmt.Errorf("规范化工具 %s 定义失败: %w", key, err)
			}
			if left != right {
				return nil, fmt.Errorf("工具 %s 的重复定义不一致", key)
			}
		}
	}
	return result, nil
}

func namespaceChildren(tool map[string]interface{}) ([]map[string]interface{}, error) {
	raw := tool["tools"]
	if raw == nil {
		raw = tool["children"]
	}
	return normalizeMapSlice(raw)
}

func validateToolIdentities(definitions []map[string]interface{}, target string) error {
	seen := make(map[string]string)
	register := func(name, identity string) error {
		if name == "" {
			return contract.Invalid("工具缺少 name")
		}
		if previous, exists := seen[name]; exists && previous != identity {
			return contract.Unsupported("转换到 %s 后工具名 %q 冲突: %s / %s", target, name, previous, identity)
		}
		seen[name] = identity
		return nil
	}
	for _, tool := range definitions {
		spec := normalizeResponsesToolDefinition(tool)
		switch spec.ToolType {
		case "web_search", "web_search_preview":
			return contract.Unsupported("%s 无法执行 Responses 内置联网搜索，请选择原生 Responses 渠道", target)
		case "namespace":
			children, err := namespaceChildren(tool)
			if err != nil {
				return contract.Invalid("namespace %s 无效: %v", spec.Name, err)
			}
			for _, child := range children {
				childSpec := normalizeResponsesToolDefinition(child)
				if childSpec.ToolType != "" && childSpec.ToolType != "function" && childSpec.ToolType != "custom" {
					return contract.Unsupported("%s 不支持 namespace 子工具 %q", target, childSpec.ToolType)
				}
				if err := register(flattenNamespaceToolName(spec.Name, childSpec.Name), spec.Name+"."+childSpec.ToolType+":"+childSpec.Name); err != nil {
					return err
				}
			}
		case "tool_search":
			if execution, _ := tool["execution"].(string); execution != "" && execution != "client" {
				return contract.Unsupported("%s 不能执行服务器 tool_search", target)
			}
			if err := register(openAIChatToolSearchName, "tool_search"); err != nil {
				return err
			}
		default:
			if err := register(spec.Name, spec.ToolType+":"+spec.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func responseToolDefinitionKey(tool map[string]interface{}) string {
	spec := normalizeResponsesToolDefinition(tool)
	typ := spec.ToolType
	if typ == "" {
		typ = "function"
	}
	return typ + ":" + strings.TrimSpace(spec.Name)
}

// 三种目标协议使用同一套函数名与参数 schema，只有外层请求格式不同。
func mapResponsesTools[T any](tools []map[string]any, target string, build func(map[string]any) T) ([]T, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	out := make([]T, 0, len(tools))
	for index, tool := range tools {
		spec := normalizeResponsesToolDefinition(tool)
		switch spec.ToolType {
		case "", "function", "custom":
			if spec.Name == "" {
				return nil, fmt.Errorf("%s tool 第 %d 项缺少 function.name", target, index)
			}
			out = append(out, build(spec.Function))
		case "namespace":
			namespace, _ := tool["name"].(string)
			if strings.TrimSpace(namespace) == "" {
				return nil, fmt.Errorf("%s namespace tool 第 %d 项缺少 name", target, index)
			}
			children, err := namespaceChildren(tool)
			if err != nil {
				return nil, fmt.Errorf("%s namespace tool 第 %d 项 children 非法: %w", target, index, err)
			}
			for _, child := range children {
				spec := normalizeResponsesToolDefinition(child)
				if spec.Name != "" && (spec.ToolType == "" || spec.ToolType == "function" || spec.ToolType == "custom") {
					spec.Function["name"] = flattenNamespaceToolName(namespace, spec.Name)
					out = append(out, build(spec.Function))
				}
			}
		case "tool_search":
			out = append(out, build(map[string]any{"name": openAIChatToolSearchName, "description": toolSearchDescription, "parameters": toolSearchSchema()}))
		case "web_search", "web_search_preview":
			return nil, contract.Unsupported("%s 转换不支持内置 web_search 的服务器执行与回程，请使用原生 Responses 渠道", target)
		default:
			return nil, contract.Unsupported("%s 不支持第 %d 个 Responses tool type %q", target, index, spec.ToolType)
		}
	}
	return out, nil
}

const toolSearchDescription = "Search and load Codex tools, plugins, connectors, and MCP namespaces for the current task."

func toolSearchSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{"type": "string", "description": "Search query for tools or connectors to load."},
			"limit": map[string]any{"type": "integer", "description": "Maximum number of tool groups to return."},
		},
		"required": []string{"query"},
	}
}
