package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/conversion"
)

type SearchSettings struct {
	DefaultSearchID string          `json:"defaultSearchId"`
	DefaultReadID   string          `json:"defaultReadId"`
	MaxResults      int             `json:"maxResults"`
	MaxChars        int             `json:"maxChars"`
	TimeoutSeconds  int             `json:"timeoutSeconds"`
	Channels        []SearchChannel `json:"channels"`
}

type SearchChannel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	Enabled       bool     `json:"enabled"`
	URL           string   `json:"url"`
	ProxyMode     string   `json:"proxyMode,omitempty"`
	ProxyURL      string   `json:"proxyUrl,omitempty"`
	Auth          string   `json:"auth"`
	AuthName      string   `json:"authName"`
	Key           string   `json:"key"`
	Priority      int      `json:"priority"`
	Tags          []string `json:"tags"`
	Instructions  string   `json:"instructions"`
	Note          string   `json:"note"`
	Capabilities  []string `json:"capabilities"`
	Template      string   `json:"template"`
	MaxConcurrent int      `json:"maxConcurrent"`
}

func (s SearchSettings) Clone() SearchSettings {
	s.Channels = slices.Clone(s.Channels)
	for i := range s.Channels {
		c := &s.Channels[i]
		c.Tags = slices.Clone(c.Tags)
		c.Capabilities = slices.Clone(c.Capabilities)
	}
	return s
}

func (s SearchSettings) Validate() error {
	if s.MaxResults < 1 || s.MaxResults > 100 || s.MaxChars < 1 || s.MaxChars > 1000000 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 300 {
		return fmt.Errorf("搜索结果上限应为 1–100，正文上限为 1–1000000 字符，超时为 1–300 秒")
	}
	if s.Channels == nil {
		return fmt.Errorf("缺少搜索渠道列表")
	}
	ids := map[string]bool{}
	for _, c := range s.Channels {
		if ids[c.ID] || strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Name) == "" {
			return fmt.Errorf("请填写渠道名称和唯一标识")
		}
		ids[c.ID] = true
		if err := c.validate(); err != nil {
			return fmt.Errorf("搜索渠道 %s：%w", c.Name, err)
		}
	}
	for op, id := range map[string]string{"search": s.DefaultSearchID, "read": s.DefaultReadID} {
		if id != "" {
			if _, err := s.Select(op, id); err != nil {
				return fmt.Errorf("请先解除或替换默认渠道引用：%w", err)
			}
		}
	}
	return nil
}

func (c SearchChannel) Upstream() *UpstreamConfig {
	return &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{ProxyMode: c.ProxyMode, ProxyURL: c.ProxyURL}}
}

func (c SearchChannel) validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("地址须为不含凭据或查询参数的 HTTP(S) 根地址")
	}
	if c.MaxConcurrent < 0 || c.MaxConcurrent > 256 {
		return fmt.Errorf("并发限制须为 0–256")
	}
	if err := validateUpstreamProxyConfig(c.Upstream()); err != nil {
		return err
	}
	switch c.Auth {
	case "header", "query":
		if strings.TrimSpace(c.AuthName) == "" || strings.ContainsAny(c.AuthName, "\r\n :") {
			return fmt.Errorf("请填写合法的鉴权字段名")
		}
	case "none", "bearer":
	default:
		return fmt.Errorf("不支持的鉴权方式")
	}
	if c.Enabled && c.Auth != "none" && strings.TrimSpace(c.Key) == "" {
		return fmt.Errorf("启用前请填写密钥")
	}
	if len(c.Capabilities) == 0 {
		return fmt.Errorf("至少选择一项能力")
	}
	for _, op := range c.Capabilities {
		if op != "search" && op != "read" {
			return fmt.Errorf("未知能力 %s", op)
		}
		switch c.Provider {
		case "deepseek", "exa", "tavily":
		case "searxng", "brave":
			if op != "search" {
				return fmt.Errorf("仅支持搜索")
			}
		case "custom":
			if _, err := conversion.ParseSearchTemplate(c.Template, op); err != nil {
				return err
			}
		default:
			return fmt.Errorf("未知搜索服务商")
		}
	}
	return nil
}

// Select 仅在没有显式渠道和默认渠道时按优先级选源。
func (s SearchSettings) Select(op, id string) (SearchChannel, error) {
	if id == "" {
		if op == "read" {
			id = s.DefaultReadID
		} else {
			id = s.DefaultSearchID
		}
	}
	var picked SearchChannel
	for _, c := range s.Channels {
		if !c.Enabled || !slices.Contains(c.Capabilities, op) {
			continue
		}
		if id != "" {
			if id == c.ID {
				return c, nil
			}
			continue
		}
		if picked.ID == "" || picked.Priority < c.Priority || picked.Priority == c.Priority && picked.ID > c.ID {
			picked = c
		}
	}
	if picked.ID == "" {
		return picked, fmt.Errorf("没有支持 %s 的可用渠道（%s）", op, id)
	}
	return picked, nil
}

func (s SearchSettings) Revision() string {
	data, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (cfg Config) searchSettings() SearchSettings {
	if cfg.Search == nil {
		return SearchSettings{MaxResults: 20, MaxChars: 50000, TimeoutSeconds: 45, Channels: []SearchChannel{}}
	}
	return cfg.Search.Clone()
}
func (cm *ConfigManager) GetSearchSettings() SearchSettings {
	return cm.readSnapshot().config.searchSettings()
}

var ErrSearchConflict = errors.New("搜索设置已更改，请刷新重试")

func (cm *ConfigManager) UpdateSearchSettings(s SearchSettings, revision string) error {
	if err := s.Validate(); err != nil {
		return proxyConfigErrorf("搜索配置无效: %v", err)
	}
	return cm.mutateConfig(func(cfg *Config) error {
		if cfg.searchSettings().Revision() != revision {
			return ErrSearchConflict
		}
		copy := s.Clone()
		cfg.Search = &copy
		return nil
	})
}
