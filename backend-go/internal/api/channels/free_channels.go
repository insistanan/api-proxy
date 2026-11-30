package channels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
)

func GetFreeChannels(cfg *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		writeFreeChannelsSnapshot(c, cfg)
	}
}

func writeFreeChannelsSnapshot(c *gin.Context, cfg *config.ConfigManager) {
	snapshot, err := cfg.GetFreeChannels()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, snapshot)
}

func UpdateKiloFreeChannel(cfg *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body json.RawMessage
		var input struct {
			Enabled              *bool           `json:"enabled"`
			MaxBranchConcurrency json.RawMessage `json:"maxBranchConcurrency"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		var limit *int
		if len(input.MaxBranchConcurrency) > 0 {
			if err := json.Unmarshal(input.MaxBranchConcurrency, &limit); err != nil || limit == nil || *limit < 1 {
				c.JSON(400, gin.H{"error": "maxBranchConcurrency 必须是正整数"})
				return
			}
		}
		if input.Enabled == nil && limit == nil {
			c.JSON(400, gin.H{"error": "必须提供 enabled 或 maxBranchConcurrency"})
			return
		}
		if err := cfg.UpdateKiloSettings(input.Enabled, limit); err != nil {
			writeFreeConfigError(c, err)
			return
		}
		writeFreeChannelsSnapshot(c, cfg)
	}
}

func writeFreeConfigError(c *gin.Context, err error) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "committed": config.IsCommittedError(err)})
}

// 仅由管理页手动触发，读取模型目录，不向每个模型发送推理探测。
func SyncKiloFreeModels(cfg *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		proxyURL, err := cfg.ResolveUpstreamProxyURL(&config.UpstreamConfig{})
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		client, err := httpclient.GetManager().GetClient(httpclient.ClientOptions{
			Timeout: 20 * time.Second, ProxyURL: proxyURL,
			ResponseHeaderTimeout: time.Duration(cfg.GetGatewaySettings().ResponseHeaderTimeout) * time.Second,
		})
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, config.KiloModelsURL, nil)
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		request.Header.Set("Accept", "application/json")
		models, err := readKiloFreeModels(client, request)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		if err := cfg.SetKiloModels(models, time.Now().UTC().Format(time.RFC3339)); err != nil {
			writeFreeConfigError(c, err)
			return
		}
		writeFreeChannelsSnapshot(c, cfg)
	}
}

func readKiloFreeModels(client *http.Client, request *http.Request) ([]string, error) {
	const maxBody = 4 << 20
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("读取 Kilo 模型目录失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Kilo 模型目录返回 HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil, fmt.Errorf("Kilo 模型目录读取失败或超出大小限制")
	}
	return parseKiloFreeModels(body)
}

func parseKiloFreeModels(body []byte) ([]string, error) {
	var payload struct {
		Data []struct {
			ID     string `json:"id"`
			IsFree bool   `json:"isFree"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("Kilo 模型目录格式无效：%w", err)
	}
	models := make(map[string]struct{})
	for _, model := range payload.Data {
		if !model.IsFree {
			continue
		}
		if model.ID == "" || strings.TrimSpace(model.ID) != model.ID || strings.ContainsAny(model.ID, "\r\n\t") {
			return nil, fmt.Errorf("Kilo 免费模型 ID 格式无效")
		}
		models[model.ID] = struct{}{}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("Kilo 目录没有明确标为免费的模型，保留原清单")
	}
	return slices.Sorted(maps.Keys(models)), nil
}
