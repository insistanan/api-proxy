package search

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/protocol/search"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/metrics"
)

func Capabilities(s config.SearchSettings) map[string]any {
	channels := []map[string]any{}
	for _, c := range s.Channels {
		if !c.Enabled {
			continue
		}
		channels = append(channels, map[string]any{
			"id": c.ID, "name": c.Name, "provider": c.Provider, "priority": c.Priority,
			"tags": c.Tags, "instructions": c.Instructions, "capabilities": c.Capabilities,
			"maxResults":  search.MaxResults(c.Provider, s.MaxResults),
			"filters":     search.Filters(c.Provider, c.Template),
			"readFilters": search.ReadFilters(c.Provider, c.Template),
		})
	}
	return map[string]any{"revision": s.Revision(), "generatedAt": time.Now().UTC().Format(time.RFC3339), "defaultSearchId": s.DefaultSearchID, "defaultReadId": s.DefaultReadID, "maxResults": s.MaxResults, "maxChars": s.MaxChars, "channels": channels}
}

func nativeQuery(c *common.Context, op string) (search.Query, error) {
	var body struct {
		Query        string `json:"query"`
		URL          string `json:"url"`
		Count        *int   `json:"count"`
		Original     string `json:"ori_question"`
		Localization string `json:"localization"`
		NeedContent  bool   `json:"need_content"`
	}
	if err := bind(c, &body); err != nil {
		return search.Query{}, err
	}
	q := search.Query{Query: body.Query, URL: body.URL, ChannelID: c.Request.Header.Get("X-Search-Channel"), Original: body.Original, Native: map[string]any{}}
	if body.Count != nil {
		if *body.Count < 1 {
			return q, fmt.Errorf("count 须大于零")
		}
		q.Limit = *body.Count
	}
	if op == "read" && (q.Query != "" || q.Original != "" || q.Limit != 0 || body.NeedContent || body.Localization != "") {
		return q, fmt.Errorf("Fetch 仅支持 url")
	}
	q.Native["query"] = q.Query
	if body.Original != "" {
		q.Native["ori_question"] = body.Original
	}
	if body.Localization != "" {
		q.Native["localization"] = body.Localization
	}
	q.Native["need_content"] = body.NeedContent
	return q, nil
}

func decode(c *common.Context, op string) (search.Query, error) {
	var q search.Query
	var err error
	switch c.Request.Header.Get("X-Search-Protocol") {
	case "":
		err = bind(c, &q)
	case "deepseek":
		q, err = nativeQuery(c, op)
	default:
		return q, fmt.Errorf("不支持的搜索协议")
	}
	if err != nil {
		return q, err
	}
	hasSearch := q.Query != "" || q.Limit != 0 || q.Language != "" || len(q.Domains) != 0 || len(q.ExcludeDomains) != 0 || q.From != "" || q.To != "" || q.Depth != "" || q.Topic != "" || q.TimeRange != "" || q.Original != ""
	hasRead := q.URL != "" || q.MaxChars != 0 || q.Format != "" || q.ReadDepth != ""
	if q.Operation == "capabilities" {
		if op != "search" || hasRead || hasSearch || q.ChannelID != "" {
			return q, fmt.Errorf("能力查询不能携带其他参数")
		}
		return q, nil
	}
	if q.Operation != "" && q.Operation != op || op == "read" && hasSearch || op == "search" && hasRead {
		return q, fmt.Errorf("参数与操作不匹配")
	}
	q.Operation = op
	return q, nil
}

func Register(group common.Router, env *config.EnvConfig, cm *config.ConfigManager, logs *metrics.RequestLogStore) {
	g := group.With(middleware.ProxyAuthMiddleware(env))
	for path, op := range map[string]string{"": "search", "/read": "read"} {
		g.Post("/v1/search"+path, common.Handle(func(c *common.Context) {
			id := uuid.NewString()
			c.Header("X-Request-Id", id)
			common.NoStore(c)
			q, err := decode(c, op)
			if err != nil {
				c.JSON(400, map[string]any{"requestId": id, "error": map[string]any{"code": "invalid_request", "message": err.Error()}})
				return
			}
			settings := cm.GetSearchSettings()
			if q.Operation == "capabilities" {
				c.JSON(200, Capabilities(settings))
				return
			}
			out, failure := proxycore.SearchWeb(c.Request.Context(), cm, logs, settings, q, id)
			if failure != nil {
				c.JSON(failure.Status, map[string]any{"requestId": id, "error": failure})
				return
			}
			c.JSON(200, out)
		}))
	}
}
