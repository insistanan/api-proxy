package search

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/conversion"
)

type Query struct {
	Operation string         `json:"operation,omitempty"`
	ChannelID string         `json:"channelId,omitempty"`
	Query     string         `json:"query,omitempty"`
	URL       string         `json:"url,omitempty"`
	Limit     int            `json:"limit,omitempty"`
	MaxChars  int            `json:"maxChars,omitempty"`
	Format    string         `json:"format,omitempty"`
	Language  string         `json:"language,omitempty"`
	Domains   []string       `json:"domains,omitempty"`
	From      string         `json:"from,omitempty"`
	To        string         `json:"to,omitempty"`
	Original  string         `json:"originalQuestion,omitempty"`
	Native    map[string]any `json:"-"`
}

func MaxResults(provider string, max int) int {
	switch provider {
	case "deepseek":
		return min(50, max)
	case "tavily", "brave":
		return min(20, max)
	}
	return max
}

func Filters(provider, template string) []string {
	switch provider {
	case "deepseek":
		return []string{"language", "domains", "from", "to", "originalQuestion"}
	case "tavily", "exa":
		return []string{"domains", "from", "to"}
	case "searxng", "brave":
		return []string{"language"}
	case "custom":
		filters := []string{}
		op, err := conversion.ParseSearchTemplate(template, "search")
		if err != nil {
			return filters
		}
		for _, k := range []string{"language", "domains", "from", "to"} {
			if op.Uses("{{" + k + "}}") {
				filters = append(filters, k)
			}
		}
		return filters
	}
	return []string{}
}

func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http")
}

func (q *Query) Validate(provider, template string, maxResults, maxChars int) error {
	if q.Operation == "read" {
		if !ValidURL(q.URL) {
			return fmt.Errorf("请提供不含凭据的 HTTP(S) 网页地址")
		}
		if q.MaxChars == 0 {
			q.MaxChars = maxChars
		}
		if q.MaxChars < 1 || q.MaxChars > maxChars {
			return fmt.Errorf("正文上限须为 1–%d", maxChars)
		}
		if q.Format != "" && q.Format != "markdown" && q.Format != "text" {
			return fmt.Errorf("正文格式只支持 markdown 或 text")
		}
		if q.Format == "text" && (provider == "deepseek" || provider == "exa") {
			return fmt.Errorf("当前渠道仅支持 markdown 正文")
		}
		return nil
	}
	if strings.TrimSpace(q.Query) == "" {
		return fmt.Errorf("查询内容不能为空")
	}
	q.MaxChars = maxChars
	maxResults = MaxResults(provider, maxResults)
	if q.Limit == 0 {
		q.Limit = min(10, maxResults)
	}
	if q.Limit < 1 || q.Limit > maxResults {
		return fmt.Errorf("结果条数须为 1–%d", maxResults)
	}
	filters := Filters(provider, template)
	for name, used := range map[string]bool{"language": q.Language != "", "domains": len(q.Domains) > 0, "from": q.From != "", "to": q.To != "", "originalQuestion": q.Original != ""} {
		if used && !slices.Contains(filters, name) {
			return fmt.Errorf("当前搜索渠道不支持参数 %s", name)
		}
	}
	for _, date := range []string{q.From, q.To} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return fmt.Errorf("日期须为 YYYY-MM-DD")
			}
		}
	}
	if q.To != "" && q.From > q.To {
		return fmt.Errorf("开始日期不得晚于结束日期")
	}
	for _, domain := range q.Domains {
		if strings.TrimSpace(domain) == "" || strings.ContainsAny(domain, " \t/:?") {
			return fmt.Errorf("无效域名")
		}
	}
	return nil
}

func (q Query) deepseek() (conversion.SearchOperation, error) {
	e := conversion.SearchOperation{Method: "POST", Path: "/v1/tools/search", Body: map[string]any{}}
	if q.Operation == "read" {
		e.Path = "/v1/tools/fetch"
		e.Body["url"] = q.URL
		return e, nil
	}
	query := q.Query
	if len(q.Domains) > 0 {
		query += " site:" + strings.Join(q.Domains, " OR site:")
	}
	if q.Language != "" {
		query += " lang:" + q.Language
	}
	if q.From != "" {
		query += " after:" + q.From
	}
	if q.To != "" {
		query += " before:" + q.To
	}
	if utf8.RuneCountInString(query) > 128 || utf8.RuneCountInString(q.Original) > 128 {
		return e, fmt.Errorf("DeepSeek 查询（含过滤词）和原问题各不得超过 128 个字符")
	}
	e.Body["query"] = query
	e.Body["count"] = q.Limit
	if q.Original != "" {
		e.Body["ori_question"] = q.Original
	}
	if q.Native != nil {
		e.Body = q.Native
		e.Body["count"] = q.Limit
	}
	return e, nil
}

func (q Query) Build(provider, template string) (conversion.SearchOperation, error) {
	if provider == "deepseek" {
		return q.deepseek()
	}
	if provider == "custom" {
		return q.custom(template)
	}
	b := map[string]any{}
	e := conversion.SearchOperation{Body: b, Method: "POST"}
	switch provider {
	case "exa":
		if q.Operation == "read" {
			e.Path = "/contents"
			b["ids"] = []string{q.URL}
			b["text"] = true
			break
		}
		e.Path = "/search"
		b["query"] = q.Query
		b["numResults"] = q.Limit
		b["contents"] = map[string]bool{"highlights": true}
		if len(q.Domains) > 0 {
			b["includeDomains"] = q.Domains
		}
		if q.From != "" {
			b["startPublishedDate"] = q.From + "T00:00:00Z"
		}
		if q.To != "" {
			b["endPublishedDate"] = q.To + "T23:59:59Z"
		}
	case "tavily":
		if q.Operation == "read" {
			e.Path = "/extract"
			b["urls"] = []string{q.URL}
			if q.Format != "" {
				b["format"] = q.Format
			}
			break
		}
		e.Path = "/search"
		b["query"] = q.Query
		b["max_results"] = q.Limit
		if len(q.Domains) > 0 {
			b["include_domains"] = q.Domains
		}
		if q.From != "" {
			b["start_date"] = q.From
		}
		if q.To != "" {
			b["end_date"] = q.To
		}
	case "brave", "searxng":
		if q.Operation != "search" {
			return e, fmt.Errorf("当前渠道不支持读取网页")
		}
		e.Body = nil
		e.Method = "GET"
		e.Params = map[string]any{"q": q.Query}
		if provider == "brave" {
			e.Path = "/res/v1/web/search"
			e.Params["count"] = q.Limit
			if q.Language != "" {
				e.Params["search_lang"] = q.Language
			}
		} else {
			e.Path = "/search"
			e.Params["format"] = "json"
			if q.Language != "" {
				e.Params["language"] = q.Language
			}
		}
	default:
		return e, fmt.Errorf("未知搜索服务商")
	}
	return e, nil
}

func (q Query) custom(raw string) (conversion.SearchOperation, error) {
	e, err := conversion.ParseSearchTemplate(raw, q.Operation)
	if err != nil {
		return e, err
	}
	vars := map[string]any{"query": q.Query, "limit": q.Limit, "url": q.URL, "maxChars": q.MaxChars}
	for k, v := range map[string]string{"language": q.Language, "from": q.From, "to": q.To, "format": q.Format} {
		if v == "" {
			vars[k] = nil
		} else {
			vars[k] = v
		}
	}
	if len(q.Domains) > 0 {
		vars["domains"] = q.Domains
	} else {
		vars["domains"] = nil
	}
	e.Params, err = conversion.ExpandSearchFields(e.Params, vars)
	if err != nil {
		return e, err
	}
	e.Body, err = conversion.ExpandSearchFields(e.Body, vars)
	return e, err
}
