package clients

import (
	"context"
	"encoding/json"
	"fmt"
	official "insistanan/api-proxy/internal/clients/officialskills"
	"io"
	"net/http"
	"strings"
	"time"
)

func checkOfficial(ctx context.Context, id string, p official.Profile) (any, error) {
	method, path := http.MethodGet, "/v1/models?type=images"
	var body io.Reader
	if id == "web-research" {
		method, path = http.MethodPost, "/v1/search"
		body = strings.NewReader(`{"operation":"capabilities"}`)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.URL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Key)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("网关连接失败（HTTP %d）", resp.StatusCode)
	}
	var result struct {
		Data     []struct{ ID string }
		Channels []struct {
			ID           string   `json:"id"`
			Name         string   `json:"name"`
			Capabilities []string `json:"capabilities"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("网关目录格式错误: %w", err)
	}
	if id == "web-research" && result.Channels != nil {
		return map[string]any{"channels": result.Channels}, nil
	}
	if id == "generate-image" && result.Data != nil {
		models := make([]string, 0, len(result.Data))
		for _, m := range result.Data {
			models = append(models, m.ID)
		}
		return map[string]any{"models": models}, nil
	}
	return nil, fmt.Errorf("该地址未提供有效的技能目录")
}
