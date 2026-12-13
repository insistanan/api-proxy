// Responses 工具契约：工具类型、上下文收集与输入输出规范化。
package converters

import (
	"encoding/json"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

type responseToolKind string

const (
	responseToolKindFunction   responseToolKind = "function"
	responseToolKindCustom     responseToolKind = "custom"
	responseToolKindToolSearch responseToolKind = "tool_search"
)

type responseToolSpec struct {
	Kind         responseToolKind
	OriginalName string
	Namespace    string
	Execution    string
}

type customToolSpec = responseToolSpec

func (s responseToolSpec) OriginalNameOr(fallback string) string {
	if strings.TrimSpace(s.OriginalName) != "" {
		return strings.TrimSpace(s.OriginalName)
	}
	return strings.TrimSpace(fallback)
}

func (s responseToolSpec) ExecutionOrDefault() string {
	if strings.TrimSpace(s.Execution) != "" {
		return strings.TrimSpace(s.Execution)
	}
	return "client"
}

func buildResponseToolContextFromRawRequest(raw []byte) map[string]responseToolSpec {
	if len(raw) == 0 || !gjson.ValidBytes(raw) {
		return nil
	}
	root := gjson.ParseBytes(raw)
	if !root.IsObject() {
		return nil
	}
	var toolsRes, inputRes gjson.Result
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case "tools":
			toolsRes = v
		case "input":
			inputRes = v
		}
		return true
	})

	var toolsRaw, inputRaw interface{}
	if toolsRes.Exists() && toolsRes.Type != gjson.Null {
		if err := json.Unmarshal([]byte(toolsRes.Raw), &toolsRaw); err != nil {
			return nil
		}
	}
	if inputRes.IsArray() && (strings.Contains(inputRes.Raw, "tool_search_output") || strings.Contains(inputRes.Raw, "additional_tools") || strings.Contains(inputRes.Raw, `\u`)) {
		if err := json.Unmarshal([]byte(inputRes.Raw), &inputRaw); err != nil {
			return nil
		}
	}
	if toolsRaw == nil && inputRaw == nil {
		return nil
	}
	return buildResponseToolContext(toolsRaw, inputRaw)
}

func buildResponseToolContext(toolsRaw interface{}, inputRaw interface{}) map[string]responseToolSpec {
	context := map[string]responseToolSpec{}
	collectResponseToolContextFromTools(context, toolsRaw)
	collectResponseToolContextFromToolSearchOutputs(context, inputRaw)
	if len(context) == 0 {
		return nil
	}
	return context
}

func collectResponseToolContextFromTools(context map[string]responseToolSpec, raw interface{}) {
	tools, err := normalizeMapSlice(raw)
	if err != nil || len(tools) == 0 {
		return
	}

	for _, tool := range tools {
		spec := normalizeResponsesToolDefinition(tool)
		switch spec.ToolType {
		case "", "function":
			if spec.Name == "" {
				continue
			}
			context[spec.Name] = responseToolSpec{
				Kind:         responseToolKindFunction,
				OriginalName: spec.Name,
			}
		case "custom":
			name, _ := tool["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				name = spec.Name
			}
			if name == "" {
				continue
			}
			context[name] = responseToolSpec{
				Kind:         responseToolKindCustom,
				OriginalName: name,
			}
		case "tool_search":
			execution, _ := tool["execution"].(string)
			context[openAIChatToolSearchName] = responseToolSpec{
				Kind:         responseToolKindToolSearch,
				OriginalName: openAIChatToolSearchName,
				Execution:    execution,
			}
		case "namespace":
			namespace, _ := tool["name"].(string)
			namespace = strings.TrimSpace(namespace)
			if namespace == "" {
				continue
			}
			children, err := namespaceChildren(tool)
			if err != nil {
				continue
			}
			for _, child := range children {
				childSpec := normalizeResponsesToolDefinition(child)
				if childSpec.ToolType != "" && childSpec.ToolType != "function" && childSpec.ToolType != "custom" {
					continue
				}
				if childSpec.Name == "" {
					continue
				}
				kind := responseToolKindFunction
				if childSpec.ToolType == "custom" {
					kind = responseToolKindCustom
				}
				context[flattenNamespaceToolName(namespace, childSpec.Name)] = responseToolSpec{
					Kind:         kind,
					OriginalName: childSpec.Name,
					Namespace:    namespace,
				}
			}
		}
	}
}

func collectResponseToolContextFromToolSearchOutputs(context map[string]responseToolSpec, raw interface{}) {
	switch value := raw.(type) {
	case []interface{}:
		for _, item := range value {
			collectResponseToolContextFromToolSearchOutputs(context, item)
		}
	case map[string]interface{}:
		itemType, _ := value["type"].(string)
		if itemType == "tool_search_output" || itemType == "additional_tools" {
			collectResponseToolContextFromTools(context, value["tools"])
		}
	case []types.ResponsesItem:
		for _, item := range value {
			collectResponseToolContextFromToolSearchOutputs(context, item)
		}
	case types.ResponsesItem:
		if value.Type == "tool_search_output" || value.Type == "additional_tools" {
			collectResponseToolContextFromTools(context, value.Tools)
		}
	}
}

// extractTextFromContent 从 content 中提取文本内容
// 支持三种格式：
// 1. string - 直接返回
// 2. []ContentBlock - 提取 input_text/output_text 类型的 text 字段
// 3. []interface{} - 动态解析为 ContentBlock
func extractTextFromContent(content interface{}) string {
	var texts []string
	switch value := content.(type) {
	case string:
		return value
	case []types.ContentBlock:
		for _, block := range value {
			if block.Type == "input_text" || block.Type == "output_text" {
				texts = append(texts, block.Text)
			}
		}
	case []interface{}:
		for _, item := range value {
			block, ok := item.(map[string]interface{})
			if !ok || (block["type"] != "input_text" && block["type"] != "output_text") {
				continue
			}
			if text, ok := block["text"].(string); ok {
				texts = append(texts, text)
			}
		}
	}
	return strings.Join(texts, "\n")
}

type normalizedResponsesToolDefinition struct {
	ToolType    string
	Name        string
	Description string
	Parameters  interface{}
	Strict      interface{}
	Function    map[string]interface{}
}

func normalizeResponsesToolDefinition(tool map[string]interface{}) normalizedResponsesToolDefinition {
	spec := normalizedResponsesToolDefinition{Function: codec.FunctionToolDefinition(tool)}
	spec.ToolType, _ = tool["type"].(string)
	spec.ToolType = strings.TrimSpace(spec.ToolType)

	if spec.ToolType == "custom" {
		spec.Function = map[string]interface{}{
			"name":        extractNamedToolChoice(tool),
			"description": customResponsesToolDescription(tool),
			"parameters":  customResponsesToolParameters(tool),
		}
	}

	spec.Name, _ = spec.Function["name"].(string)
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Description, _ = spec.Function["description"].(string)
	spec.Parameters = spec.Function["parameters"]
	spec.Strict = spec.Function["strict"]
	return spec
}

func extractNamedToolChoice(raw map[string]interface{}) string {
	name, _ := raw["name"].(string)
	if name != "" {
		return strings.TrimSpace(name)
	}
	if fn, ok := raw["function"].(map[string]interface{}); ok {
		if name, _ := fn["name"].(string); name != "" {
			return strings.TrimSpace(name)
		}
	}
	if tool, ok := raw["tool"].(map[string]interface{}); ok {
		if name, _ := tool["name"].(string); name != "" {
			return strings.TrimSpace(name)
		}
	}
	return ""
}

func isResponsesToolOutputType(itemType string) bool {
	return itemType == "function_call_output" || itemType == "custom_tool_call_output" || itemType == "tool_search_output"
}

func responsesToolChoiceModes(choice string) (claude, gemini string, valid bool) {
	switch choice {
	case "auto":
		return "auto", "AUTO", true
	case "required":
		return "any", "ANY", true
	case "none":
		return "none", "NONE", true
	default:
		return "", "", false
	}
}
