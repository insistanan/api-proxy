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
		return nil, fmt.Errorf("empty models response body")
	}

	var raw any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON models response: %w", err)
	}

	models := utils.DedupeSortedStrings(appendModelIDs(nil, raw, 0))
	if len(models) == 0 {
		return nil, fmt.Errorf("no model ids found in response")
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
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		HasMore bool   `json:"has_more"`
		LastID  string `json:"last_id"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return parseFlexiblePage(body)
	}
	models := make([]string, 0, len(page.Data))
	for _, item := range page.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = strings.TrimSpace(item.DisplayName)
		}
		if id != "" {
			models = append(models, id)
		}
	}
	// Anthropic 兼容入口（根 /models 或无分页的网关）可能返回 OpenAI 形状。
	// 只有标准分页字段解析不出任何模型时才回退，真实空目录仍按空列表返回。
	if len(models) == 0 && !page.HasMore {
		if flexible, err := parseFlexiblePage(body); err == nil && len(flexible.models) > 0 {
			return flexible, nil
		}
	}
	return modelsPage{models: models, hasMore: page.HasMore, cursor: page.LastID}, nil
}

func parseGeminiPage(body []byte) (modelsPage, error) {
	var page struct {
		Models []struct {
			Name                       string   `json:"name"`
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
		id := strings.TrimPrefix(strings.TrimSpace(item.Name), "models/")
		if id != "" {
			models = append(models, id)
		}
	}
	if len(models) == 0 && page.NextPageToken == "" {
		// Gemini 地址也可能返回 OpenAI 兼容格式。
		return parseFlexiblePage(body)
	}
	return modelsPage{models: models, hasMore: page.NextPageToken != "", cursor: page.NextPageToken}, nil
}

// 限制遍历深度，并优先使用第一个能解析出模型的列表字段。
func appendModelIDs(ids []string, value any, depth int) []string {
	if depth > 6 {
		return ids
	}

	switch typed := value.(type) {
	case string:
		if id := normalizeExtractedModelID(typed); id != "" {
			return append(ids, id)
		}
	case []any:
		for _, item := range typed {
			ids = appendModelIDs(ids, item, depth+1)
		}
	case map[string]any:
		for _, key := range []string{"data", "models", "result", "results", "items", "list", "rows"} {
			nested, exists := typed[key]
			if !exists {
				continue
			}
			if next := appendModelIDs(ids, nested, depth+1); len(next) > len(ids) {
				return next
			}
		}
		if id := modelIDFromObject(typed); id != "" {
			return append(ids, id)
		}
		for _, nested := range typed {
			ids = appendModelIDs(ids, nested, depth+1)
		}
	}
	return ids
}

func modelIDFromObject(object map[string]any) string {
	for _, key := range []string{"id", "name", "model", "model_id", "modelId", "model_name", "modelName", "display_name"} {
		text, ok := object[key].(string)
		if !ok {
			continue
		}
		if id := normalizeExtractedModelID(text); id != "" {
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
