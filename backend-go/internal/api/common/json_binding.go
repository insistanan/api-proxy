package common

import (
	"encoding/json"
	"net/http"
)

// BindJSON 解码一个 JSON 值，专用接口自行决定错误格式和校验规则。
func BindJSON(c *Context, target any) error {
	return json.NewDecoder(c.Request.Body).Decode(target)
}

// BindJSONOrError 使用管理接口通用的 400 响应。
func BindJSONOrError(c *Context, target any, invalid string) bool {
	if err := BindJSON(c, target); err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": invalid})
		return false
	}
	return true
}
