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

var (
	validDepths     = []string{"fast", "basic", "advanced", "deep"}
	validTopics     = []string{"general", "news", "finance", "research", "code", "company", "people"}
	validTimeRanges = []string{"day", "week", "month", "year"}

	tavilyTopics      = []string{"general", "news", "finance"}
	tavilyDepthMap    = map[string]string{"fast": "fast", "basic": "basic", "advanced": "advanced", "deep": "advanced"}
	exaDepthMap       = map[string]string{"fast": "fast", "basic": "auto", "advanced": "deep", "deep": "deep"}
	exaTopicMap       = map[string]string{"general": "", "news": "news", "research": "research paper", "company": "company", "people": "people"}
	searxngTopicMap   = map[string]string{"general": "", "news": "news", "research": "science", "code": "it"}
	braveFreshnessMap = map[string]string{"day": "pd", "week": "pw", "month": "pm", "year": "py"}
)

type Query struct {
	Operation      string         `json:"operation,omitempty"`
	ChannelID      string         `json:"channelId,omitempty"`
	Query          string         `json:"query,omitempty"`
	URL            string         `json:"url,omitempty"`
	Limit          int            `json:"limit,omitempty"`
	MaxChars       int            `json:"maxChars,omitempty"`
	Format         string         `json:"format,omitempty"`
	ReadDepth      string         `json:"readDepth,omitempty"`
	Language       string         `json:"language,omitempty"`
	Domains        []string       `json:"domains,omitempty"`
	ExcludeDomains []string       `json:"excludeDomains,omitempty"`
	From           string         `json:"from,omitempty"`
	To             string         `json:"to,omitempty"`
	Depth          string         `json:"depth,omitempty"`
	Topic          string         `json:"topic,omitempty"`
	TimeRange      string         `json:"timeRange,omitempty"`
	Original       string         `json:"originalQuestion,omitempty"`
	Native         map[string]any `json:"-"`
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
		return []string{"language", "domains", "excludeDomains", "from", "to", "timeRange", "originalQuestion"}
	case "tavily", "exa":
		return []string{"domains", "excludeDomains", "from", "to", "depth", "topic", "timeRange"}
	case "brave":
		return []string{"language", "domains", "excludeDomains", "from", "to", "timeRange"}
	case "searxng":
		return []string{"language", "domains", "excludeDomains", "topic", "timeRange"}
	case "custom":
		return customFilters(template, "search", []string{"language", "domains", "excludeDomains", "from", "to", "depth", "topic", "timeRange"})
	}
	return []string{}
}

func ReadFilters(provider, template string) []string {
	switch provider {
	case "tavily":
		return []string{"format", "readDepth"}
	case "custom":
		return customFilters(template, "read", []string{"format", "readDepth"})
	}
	return []string{}
}

func customFilters(template, opName string, candidates []string) []string {
	op, err := conversion.ParseSearchTemplate(template, opName)
	if err != nil {
		return []string{}
	}
	filters := make([]string, 0, len(candidates))
	for _, k := range candidates {
		if op.Uses("{{" + k + "}}") {
			filters = append(filters, k)
		}
	}
	return filters
}

func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && u.Hostname() != "" && u.User == nil && (u.Scheme == "https" || u.Scheme == "http")
}

func (q *Query) Validate(provider, template string, maxResults, maxChars int) error {
	if q.Operation == "read" {
		return q.validateRead(provider, template, maxChars)
	}
	return q.validateSearch(provider, template, maxResults, maxChars)
}

func (q *Query) validateRead(provider, template string, maxChars int) error {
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
	if q.ReadDepth != "" {
		if q.ReadDepth != "basic" && q.ReadDepth != "advanced" {
			return fmt.Errorf("readDepth 只支持 basic 或 advanced")
		}
		if !slices.Contains(ReadFilters(provider, template), "readDepth") {
			return fmt.Errorf("当前读取渠道不支持参数 readDepth")
		}
	}
	return nil
}

func (q *Query) validateSearch(provider, template string, maxResults, maxChars int) error {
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
	for _, check := range []struct {
		name string
		used bool
	}{
		{"language", q.Language != ""},
		{"domains", len(q.Domains) > 0},
		{"excludeDomains", len(q.ExcludeDomains) > 0},
		{"from", q.From != ""},
		{"to", q.To != ""},
		{"depth", q.Depth != ""},
		{"topic", q.Topic != ""},
		{"timeRange", q.TimeRange != ""},
		{"originalQuestion", q.Original != ""},
	} {
		if check.used && !slices.Contains(filters, check.name) {
			return fmt.Errorf("当前搜索渠道不支持参数 %s", check.name)
		}
	}
	if q.Depth != "" && !slices.Contains(validDepths, q.Depth) {
		return fmt.Errorf("depth 只支持 fast、basic、advanced 或 deep")
	}
	if err := validateProviderTopic(provider, q.Topic); err != nil {
		return err
	}
	if q.TimeRange != "" {
		if !slices.Contains(validTimeRanges, q.TimeRange) {
			return fmt.Errorf("timeRange 只支持 day、week、month 或 year")
		}
		if q.From != "" || q.To != "" {
			return fmt.Errorf("timeRange 与 from/to 日期范围不能同时使用")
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
	for _, domain := range append(slices.Clone(q.Domains), q.ExcludeDomains...) {
		if strings.TrimSpace(domain) == "" || strings.ContainsAny(domain, " \t/:?") {
			return fmt.Errorf("无效域名")
		}
	}
	return nil
}

func validateProviderTopic(provider, topic string) error {
	if topic == "" {
		return nil
	}
	if !slices.Contains(validTopics, topic) {
		return fmt.Errorf("topic 只支持 general、news、finance、research、code、company 或 people")
	}
	switch provider {
	case "tavily":
		if !slices.Contains(tavilyTopics, topic) {
			return fmt.Errorf("Tavily 仅支持 general、news 或 finance 主题")
		}
	case "exa":
		if _, ok := exaTopicMap[topic]; !ok {
			return fmt.Errorf("Exa 仅支持 general、news、research、company 或 people 分类")
		}
	case "searxng":
		if _, ok := searxngTopicMap[topic]; !ok {
			return fmt.Errorf("SearXNG 仅支持 general、news、research 或 code 分类")
		}
	}
	return nil
}

func (q Query) Build(provider, template string) (conversion.SearchOperation, error) {
	switch provider {
	case "deepseek":
		return q.deepseek()
	case "exa":
		return q.exa(), nil
	case "tavily":
		return q.tavily(), nil
	case "brave":
		return q.brave()
	case "searxng":
		return q.searxng()
	case "custom":
		return q.custom(template)
	default:
		return conversion.SearchOperation{}, fmt.Errorf("未知搜索服务商")
	}
}

func timeRangeStartDate(timeRange string, now time.Time) string {
	switch timeRange {
	case "day":
		return now.AddDate(0, 0, -1).Format(time.DateOnly)
	case "week":
		return now.AddDate(0, 0, -7).Format(time.DateOnly)
	case "month":
		return now.AddDate(0, -1, 0).Format(time.DateOnly)
	case "year":
		return now.AddDate(-1, 0, 0).Format(time.DateOnly)
	default:
		return ""
	}
}

func (q Query) effectiveFromDate() string {
	if q.From != "" || q.TimeRange == "" {
		return q.From
	}
	return timeRangeStartDate(q.TimeRange, time.Now().UTC())
}

func appendDomainOperators(query string, domains, excludeDomains []string) string {
	if len(domains) == 1 {
		query += " site:" + domains[0]
	} else if len(domains) > 1 {
		query += " (site:" + strings.Join(domains, " OR site:") + ")"
	}
	for _, d := range excludeDomains {
		query += " -site:" + d
	}
	return query
}

func (q Query) deepseek() (conversion.SearchOperation, error) {
	e := conversion.SearchOperation{Method: "POST", Path: "/v1/tools/search", Body: map[string]any{}}
	if q.Operation == "read" {
		e.Path = "/v1/tools/fetch"
		e.Body["url"] = q.URL
		return e, nil
	}
	query := appendDomainOperators(q.Query, q.Domains, q.ExcludeDomains)
	if q.Language != "" {
		query += " lang:" + q.Language
	}
	if from := q.effectiveFromDate(); from != "" {
		query += " after:" + from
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

func (q Query) exa() conversion.SearchOperation {
	b := map[string]any{}
	if q.Operation == "read" {
		b["ids"] = []string{q.URL}
		b["text"] = true
		return conversion.SearchOperation{Method: "POST", Path: "/contents", Body: b}
	}
	b["query"] = q.Query
	b["numResults"] = q.Limit
	b["contents"] = map[string]bool{"highlights": true}
	if depth := exaDepthMap[q.Depth]; depth != "" {
		b["type"] = depth
	}
	if cat := exaTopicMap[q.Topic]; cat != "" {
		b["category"] = cat
	}
	if len(q.Domains) > 0 {
		b["includeDomains"] = q.Domains
	}
	if len(q.ExcludeDomains) > 0 {
		b["excludeDomains"] = q.ExcludeDomains
	}
	if from := q.effectiveFromDate(); from != "" {
		b["startPublishedDate"] = from + "T00:00:00Z"
	}
	if q.To != "" {
		b["endPublishedDate"] = q.To + "T23:59:59Z"
	}
	return conversion.SearchOperation{Method: "POST", Path: "/search", Body: b}
}

func (q Query) tavily() conversion.SearchOperation {
	b := map[string]any{}
	if q.Operation == "read" {
		b["urls"] = []string{q.URL}
		if q.Format != "" {
			b["format"] = q.Format
		}
		if q.ReadDepth != "" {
			b["extract_depth"] = q.ReadDepth
		}
		return conversion.SearchOperation{Method: "POST", Path: "/extract", Body: b}
	}
	b["query"] = q.Query
	b["max_results"] = q.Limit
	if depth := tavilyDepthMap[q.Depth]; depth != "" {
		b["search_depth"] = depth
	}
	if q.Topic != "" {
		b["topic"] = q.Topic
	}
	if q.TimeRange != "" {
		b["time_range"] = q.TimeRange
	}
	if len(q.Domains) > 0 {
		b["include_domains"] = q.Domains
	}
	if len(q.ExcludeDomains) > 0 {
		b["exclude_domains"] = q.ExcludeDomains
	}
	if q.From != "" {
		b["start_date"] = q.From
	}
	if q.To != "" {
		b["end_date"] = q.To
	}
	return conversion.SearchOperation{Method: "POST", Path: "/search", Body: b}
}

func (q Query) brave() (conversion.SearchOperation, error) {
	if q.Operation != "search" {
		return conversion.SearchOperation{}, fmt.Errorf("当前渠道不支持读取网页")
	}
	params := map[string]any{
		"q":     appendDomainOperators(q.Query, q.Domains, q.ExcludeDomains),
		"count": q.Limit,
	}
	if q.Language != "" {
		params["search_lang"] = q.Language
	}
	if freshness := braveFreshnessMap[q.TimeRange]; freshness != "" {
		params["freshness"] = freshness
	} else if q.From != "" || q.To != "" {
		from, to := q.From, q.To
		if from == "" {
			from = "1970-01-01"
		}
		if to == "" {
			to = time.Now().UTC().Format(time.DateOnly)
		}
		params["freshness"] = from + "to" + to
	}
	return conversion.SearchOperation{Method: "GET", Path: "/res/v1/web/search", Params: params}, nil
}

func (q Query) searxng() (conversion.SearchOperation, error) {
	if q.Operation != "search" {
		return conversion.SearchOperation{}, fmt.Errorf("当前渠道不支持读取网页")
	}
	params := map[string]any{
		"q":      appendDomainOperators(q.Query, q.Domains, q.ExcludeDomains),
		"format": "json",
	}
	if q.Language != "" {
		params["language"] = q.Language
	}
	if q.TimeRange != "" {
		params["time_range"] = q.TimeRange
	}
	if cat := searxngTopicMap[q.Topic]; cat != "" {
		params["categories"] = cat
	}
	return conversion.SearchOperation{Method: "GET", Path: "/search", Params: params}, nil
}

func (q Query) custom(raw string) (conversion.SearchOperation, error) {
	e, err := conversion.ParseSearchTemplate(raw, q.Operation)
	if err != nil {
		return e, err
	}
	vars := map[string]any{"query": q.Query, "limit": q.Limit, "url": q.URL, "maxChars": q.MaxChars}
	for k, v := range map[string]string{
		"language":  q.Language,
		"from":      q.From,
		"to":        q.To,
		"format":    q.Format,
		"readDepth": q.ReadDepth,
		"depth":     q.Depth,
		"topic":     q.Topic,
		"timeRange": q.TimeRange,
	} {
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
	if len(q.ExcludeDomains) > 0 {
		vars["excludeDomains"] = q.ExcludeDomains
	} else {
		vars["excludeDomains"] = nil
	}
	e.Params, err = conversion.ExpandSearchFields(e.Params, vars)
	if err != nil {
		return e, err
	}
	e.Body, err = conversion.ExpandSearchFields(e.Body, vars)
	return e, err
}
