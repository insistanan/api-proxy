package conversion

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

type SearchMapping struct {
	Mode        string `json:"mode"`
	Items       string `json:"items"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Snippet     string `json:"snippet"`
	PublishedAt string `json:"publishedAt"`
	Content     string `json:"content"`
	Score       string `json:"score"`
	Format      string `json:"format"`
}

type SearchOperation struct {
	Method   string         `json:"method"`
	Path     string         `json:"path"`
	Params   map[string]any `json:"params"`
	Body     map[string]any `json:"body"`
	Response SearchMapping  `json:"response"`
}

func ParseSearchTemplate(raw, op string) (SearchOperation, error) {
	var t struct {
		Version int             `json:"version"`
		Search  SearchOperation `json:"search"`
		Read    SearchOperation `json:"read"`
	}
	var e SearchOperation
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		return e, fmt.Errorf("接口模板解析失败：%w", err)
	}
	if !json.Valid([]byte(raw)) || t.Version != 1 {
		return e, fmt.Errorf("请提供单个版本为 1 的 JSON 模板")
	}
	e = t.Search
	if op == "read" {
		e = t.Read
	} else if op != "search" {
		return e, fmt.Errorf("请选择 search 或 read")
	}
	u, err := url.Parse(e.Path)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(e.Path, "/") || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "..") {
		return e, fmt.Errorf("%s 的 path 须为以 / 开头的相对路径", op)
	}
	if e.Method != "GET" && e.Method != "POST" || e.Method == "GET" && e.Body != nil {
		return e, fmt.Errorf("%s 仅支持 GET 查询或 POST 请求", op)
	}
	r := e.Response
	if r.Mode != "" && r.Mode != "standard" && r.Mode != "raw" {
		return e, fmt.Errorf("无法识别响应模式")
	}
	if op == "search" && (r.Items == "" || r.Mode != "raw" && (r.Title == "" || r.URL == "")) || op == "read" && r.Content == "" {
		return e, fmt.Errorf("%s 缺少必要响应字段路径", op)
	}
	if r.Format != "" && r.Format != "text" && r.Format != "markdown" {
		return e, fmt.Errorf("正文格式须为 text 或 markdown")
	}
	vars := map[string]any{
		"query": "", "limit": 1, "language": "", "from": "", "to": "",
		"domains": "example.org", "excludeDomains": "example.org",
		"depth": "", "topic": "", "timeRange": "",
	}
	required := "{{query}}"
	if op == "read" {
		vars = map[string]any{"url": "", "maxChars": 1, "format": "", "readDepth": ""}
		required = "{{url}}"
	}
	if !e.Uses(required) {
		return e, fmt.Errorf("%s 缺少参数 %s", op, required)
	}
	for _, m := range []map[string]any{e.Body, e.Params} {
		if _, err := ExpandSearchFields(m, vars); err != nil {
			return e, err
		}
	}
	return e, nil
}

func (op SearchOperation) Uses(token string) bool {
	return containsSearchValue(op.Body, token) || containsSearchValue(op.Params, token)
}

func containsSearchValue(fields map[string]any, token string) bool {
	for _, field := range fields {
		if nested, ok := field.(map[string]any); ok && containsSearchValue(nested, token) {
			return true
		}
		if field == token {
			return true
		}
	}
	return false
}

// 占位符只能占据整个值，避免字符串拼接改变数值和列表类型。
func ExpandSearchFields(m map[string]any, vars map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch x := v.(type) {
		case map[string]any:
			nested, err := ExpandSearchFields(x, vars)
			if err != nil {
				return nil, err
			}
			out[k] = nested
		case string:
			if strings.Contains(x, "{{") {
				val, ok := vars[strings.TrimSuffix(strings.TrimPrefix(x, "{{"), "}}")]
				if !ok || !strings.HasPrefix(x, "{{") || !strings.HasSuffix(x, "}}") {
					return nil, fmt.Errorf("无效占位符：%s", x)
				}
				if val != nil {
					out[k] = val
				}
			} else {
				out[k] = v
			}
		case []any:
			data, err := json.Marshal(x)
			if err != nil {
				return nil, err
			}
			if strings.Contains(string(data), "{{") {
				return nil, fmt.Errorf("数组内不能嵌套占位符，请直接使用列表占位符")
			}
			out[k] = v
		default:
			out[k] = v
		}
	}
	return out, nil
}
