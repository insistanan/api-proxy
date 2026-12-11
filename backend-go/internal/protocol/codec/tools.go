package codec

// FunctionToolDefinition 复制嵌套 function 或扁平工具字段，供原生 Chat 与 Responses 转换共用。
// 保留嵌套扩展字段；只为缺失或 null 的 parameters 补空对象，不改写名称。
func FunctionToolDefinition(tool map[string]interface{}) map[string]interface{} {
	function := make(map[string]interface{})
	if nested, ok := tool["function"].(map[string]interface{}); ok {
		for key, value := range nested {
			function[key] = value
		}
	} else {
		for _, key := range []string{"name", "description", "parameters", "strict"} {
			if value, exists := tool[key]; exists {
				function[key] = value
			}
		}
	}
	if function["parameters"] == nil {
		function["parameters"] = EmptyToolParameters()
	}
	return function
}

func EmptyToolParameters() map[string]interface{} {
	return map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
}
