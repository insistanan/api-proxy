package search

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/conversion"
)

type Result struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Snippet     string   `json:"snippet,omitempty"`
	PublishedAt string   `json:"publishedAt,omitempty"`
	Score       *float64 `json:"score,omitempty"`
}

type Document struct {
	Title       string `json:"title,omitempty"`
	URL         string `json:"url"`
	Content     string `json:"content"`
	Format      string `json:"format"`
	Truncated   bool   `json:"truncated"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

func value(v any, key string) any {
	if key == "" {
		return nil
	}
	for _, segment := range strings.Split(key, ".") {
		switch data := v.(type) {
		case map[string]any:
			v = data[segment]
		case []any:
			i, err := strconv.Atoi(segment)
			if err != nil || i < 0 || i >= len(data) {
				return nil
			}
			v = data[i]
		default:
			return nil
		}
	}
	return v
}

func field(v any, key string) string {
	s, _ := value(v, key).(string)
	return s
}

func mapping(provider string, q Query, r conversion.SearchMapping) conversion.SearchMapping {
	if provider == "custom" {
		return r
	}
	r = conversion.SearchMapping{Items: "results", Title: "title", URL: "url", Snippet: "content", Score: "score", Format: "markdown"}
	switch provider {
	case "deepseek":
		r.Snippet = "summary"
		r.PublishedAt = "date"
		r.Score = "rerank_score"
		r.Content = "content"
	case "exa":
		r.PublishedAt = "publishedDate"
		r.Content = "results.0.text"
		r.Snippet = "highlights.0"
		if q.Operation == "read" {
			r.Title = "results.0.title"
			r.PublishedAt = "results.0.publishedDate"
		}
	case "tavily":
		r.PublishedAt = "published_date"
		r.Content = "results.0.raw_content"
		if q.Format != "" {
			r.Format = q.Format
		}
	case "brave":
		r.Items = "web.results"
		r.Snippet = "description"
		r.PublishedAt = "page_age"
	case "searxng":
		r.PublishedAt = "publishedDate"
	}
	return r
}

func Convert(provider string, q Query, r conversion.SearchMapping, data any) (map[string]any, error) {
	r = mapping(provider, q, r)
	if r.Mode == "raw" {
		return raw(q, r, data)
	}
	if q.Operation == "read" {
		doc := Document{URL: q.URL, Title: field(data, r.Title), PublishedAt: field(data, r.PublishedAt), Content: field(data, r.Content), Format: r.Format}
		if strings.TrimSpace(doc.Content) == "" {
			return nil, fmt.Errorf("未获取到网页正文")
		}
		if doc.Format == "" {
			doc.Format = "text"
		}
		if q.Format != "" && q.Format != doc.Format {
			return nil, fmt.Errorf("读取渠道未返回请求的正文格式")
		}
		if utf8.RuneCountInString(doc.Content) > q.MaxChars {
			doc.Content = string([]rune(doc.Content)[:q.MaxChars])
			doc.Truncated = true
		}
		return map[string]any{"document": doc}, nil
	}
	items, ok := value(data, r.Items).([]any)
	if !ok {
		return nil, fmt.Errorf("未找到结果数组 %s", r.Items)
	}
	results := make([]Result, 0, min(len(items), q.Limit))
	for i, item := range items[:min(len(items), q.Limit)] {
		hit := Result{Title: field(item, r.Title), URL: field(item, r.URL), Snippet: field(item, r.Snippet), PublishedAt: field(item, r.PublishedAt)}
		if score, ok := value(item, r.Score).(float64); ok {
			hit.Score = &score
		}
		if provider == "deepseek" && hit.Snippet == "" {
			hit.Snippet = field(item, "snippet")
		}
		if provider == "exa" {
			if highlights, ok := value(item, "highlights").([]any); ok {
				var parts []string
				for _, v := range highlights {
					if str, ok := v.(string); ok {
						parts = append(parts, str)
					}
				}
				hit.Snippet = strings.Join(parts, "\n")
			}
		}
		if strings.TrimSpace(hit.Title) == "" || !ValidURL(hit.URL) {
			return nil, fmt.Errorf("第 %d 条结果缺少标题或有效网页链接", i+1)
		}
		results = append(results, hit)
	}
	return map[string]any{"results": results}, nil
}

// raw 只传回模板选定的业务节点，不把整个上游响应作为调试信息交付。
func raw(q Query, r conversion.SearchMapping, data any) (map[string]any, error) {
	path := r.Items
	if q.Operation == "read" {
		path = r.Content
	}
	node := value(data, path)
	if node == nil {
		return nil, fmt.Errorf("未找到业务字段 %s", path)
	}
	truncated := false
	if items, ok := node.([]any); ok && q.Operation == "search" && len(items) > q.Limit {
		node = items[:q.Limit]
		truncated = true
	}
	bytes, err := json.Marshal(node)
	if err != nil {
		return nil, fmt.Errorf("编码业务数据：%w", err)
	}
	if utf8.RuneCount(bytes) > q.MaxChars {
		node = string([]rune(string(bytes))[:q.MaxChars])
		truncated = true
	}
	return map[string]any{"mode": "raw", "raw": node, "truncated": truncated}, nil
}
