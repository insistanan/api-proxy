// 模型目录解析兼容原生响应和常见代理的列表格式。
package modelcatalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/utils"
)

// parseModelsFlexible 兼容常见代理的列表包装和裸数组。
func parseModelsFlexible(body []byte) ([]string, error) {
	body = bytes.TrimPrefix(bytes.TrimSpace(body), []byte("\ufeff"))
	if len(body) == 0 {
		return nil, fmt.Errorf("上游返回了空响应")
	}

	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("上游未返回有效的 JSON 模型目录: %w", err)
	}

	switch root := raw.(type) {
	case map[string]any:
		if root["success"] == false || (root["error"] != nil && root["error"] != false && root["error"] != "") {
			return nil, fmt.Errorf("上游返回了错误信息，未提供模型目录")
		}
	case []any:
	default:
		return nil, fmt.Errorf("上游模型目录格式无效")
	}
	models := utils.DedupeSortedStrings(appendModelIDs(nil, raw, 0, false))
	if len(models) == 0 {
		return nil, fmt.Errorf("上游响应中没有可识别的模型 ID")
	}
	return models, nil
}

func parseOllamaModels(body []byte) ([]string, error) {
	var resp struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return parseModelsFlexible(body)
	}
	models := make([]string, 0, len(resp.Models))
	for _, item := range resp.Models {
		id := strings.TrimSpace(item.Name)
		if id == "" {
			id = strings.TrimSpace(item.Model)
		}
		if id != "" {
			models = append(models, id)
		}
	}
	if len(models) == 0 {
		return parseModelsFlexible(body)
	}
	return utils.DedupeSortedStrings(models), nil
}

func supportsGeminiGeneration(methods []string) bool {
	if len(methods) == 0 {
		// 部分代理省略能力字段，仍保留这些模型。
		return true
	}
	for _, method := range methods {
		switch method {
		case "generateContent", "streamGenerateContent":
			return true
		}
	}
	return false
}

type modelsPage struct {
	models  []string
	hasMore bool
	cursor  string
}

func parseFlexiblePage(body []byte) (modelsPage, error) {
	models, err := parseModelsFlexible(body)
	return modelsPage{models: models}, err
}

func parseAnthropicPage(body []byte) (modelsPage, error) {
	var page struct {
		Data    []json.RawMessage `json:"data"`
		HasMore bool              `json:"has_more"`
		LastID  string            `json:"last_id"`
		Error   any               `json:"error"`
		Success *bool             `json:"success"`
	}
	if err := json.Unmarshal(body, &page); err != nil || page.Data == nil {
		return parseFlexiblePage(body)
	}
	result := modelsPage{hasMore: page.HasMore, cursor: page.LastID}
	if len(page.Data) == 0 && page.Error == nil && (page.Success == nil || *page.Success) {
		return result, nil
	}
	models, err := parseModelsFlexible(body)
	result.models = models
	return result, err
}

func parseGeminiPage(body []byte) (modelsPage, error) {
	var page struct {
		Models []struct {
			Name                       string
			Slug                       string
			ID                         string
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return parseFlexiblePage(body)
	}
	models := make([]string, 0, len(page.Models))
	for _, item := range page.Models {
		if !supportsGeminiGeneration(item.SupportedGenerationMethods) {
			continue
		}
		id := strings.TrimSpace(item.Slug)
		if id == "" {
			id = strings.TrimSpace(item.ID)
		}
		if id == "" {
			id = normalizeExtractedModelID(item.Name)
		}
		if id != "" {
			models = append(models, id)
		}
	}
	if page.Models == nil {
		// Gemini 地址也可能返回 OpenAI 兼容格式。
		return parseFlexiblePage(body)
	}
	return modelsPage{models: models, hasMore: page.NextPageToken != "", cursor: page.NextPageToken}, nil
}

// 限制遍历深度，并优先使用第一个能解析出模型的列表字段。
func appendModelIDs(ids []string, value any, depth int, catalog bool) []string {
	if depth > 6 {
		return ids
	}

	switch typed := value.(type) {
	case string:
		if id := normalizeExtractedModelID(typed); depth > 0 && id != "" {
			return append(ids, id)
		}
	case []any:
		for _, item := range typed {
			ids = appendModelIDs(ids, item, depth+1, catalog)
		}
	case map[string]any:
		for _, key := range []string{"data", "models", "result", "results", "items", "list", "rows"} {
			nested := typed[key]
			switch nested.(type) {
			case []any, map[string]any:
			default:
				continue
			}
			if next := appendModelIDs(ids, nested, depth+1, key == "models"); len(next) > len(ids) {
				return next
			}
		}
		if id := modelIDFromObject(typed, catalog); depth > 0 && id != "" {
			return append(ids, id)
		}

	}
	return ids
}

func modelIDFromObject(object map[string]any, catalog bool) string {
	// Codex 目录的 slug 才是请求标识，data[] 仍以 OpenAI id 为准。
	first, second := "id", "slug"
	if catalog {
		first, second = second, first
	}
	for _, key := range []string{first, second, "model", "model_id", "modelId", "name", "model_name", "modelName", "display_name"} {
		text, ok := object[key].(string)
		if !ok {
			continue
		}
		if key == "id" || key == "slug" {
			if id := strings.TrimSpace(text); id != "" {
				return id
			}
		} else if id := normalizeExtractedModelID(text); id != "" {
			return id
		}
	}
	return ""
}

func normalizeExtractedModelID(raw string) string {
	id := strings.TrimSpace(raw)
	if id == "" {
		return ""
	}
	// 宽松遍历可能遇到状态值，避免把它们当成模型。
	switch strings.ToLower(id) {
	case "list", "model", "models", "object", "error", "success", "ok", "true", "false":
		return ""
	}
	if len(id) < 2 {
		return ""
	}
	return strings.TrimPrefix(id, "models/")
}
