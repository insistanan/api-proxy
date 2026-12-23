package channels

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/codec"
)

const maxKiloCatalogBytes = 8 << 20

func GetFreeChannels(cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		writeFreeChannelsSnapshot(c, cfg)
	})
}

func writeFreeChannelsSnapshot(c *common.Context, cfg *config.ConfigManager) {
	snapshot, err := cfg.GetFreeChannels()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, map[string]any{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, snapshot)
}

func UpdateKiloFreeChannel(cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var body json.RawMessage
		var input struct {
			Enabled              *bool                   `json:"enabled"`
			MaxBranchConcurrency json.RawMessage         `json:"maxBranchConcurrency"`
			ModelOrder           *config.KiloOrderUpdate `json:"modelOrder"`
		}
		if err := common.BindJSON(c, &body); err != nil {
			c.JSON(400, map[string]any{"error": err.Error()})
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			c.JSON(400, map[string]any{"error": err.Error()})
			return
		}
		var limit *int
		if len(input.MaxBranchConcurrency) > 0 {
			if err := json.Unmarshal(input.MaxBranchConcurrency, &limit); err != nil || limit == nil || *limit < 1 {
				c.JSON(400, map[string]any{"error": "maxBranchConcurrency 必须是正整数"})
				return
			}
		}
		if input.Enabled == nil && limit == nil && input.ModelOrder == nil {
			c.JSON(400, map[string]any{"error": "请提供免费分组开关、分支上限或模型顺序"})
			return
		}
		if err := cfg.UpdateKiloSettings(input.Enabled, limit, input.ModelOrder); err != nil {
			writeFreeConfigError(c, err)
			return
		}
		writeFreeChannelsSnapshot(c, cfg)
	})
}

func writeFreeConfigError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, config.ErrConfigConflict):
		status = http.StatusConflict
	case config.IsConfigError(err):
		status = http.StatusBadRequest
	}
	c.JSON(status, map[string]any{"error": err.Error(), "committed": config.IsCommittedError(err)})
}

// SyncKiloFreeModels 仅由管理页手动触发，读取模型目录，不向每个模型发送推理探测。
func SyncKiloFreeModels(cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		client, err := httpclient.GetManager().GetStandardClientForUpstream(0, cfg, &config.UpstreamConfig{
			UpstreamIdentity: config.UpstreamIdentity{BuiltinProvider: "kilo", BaseURL: config.KiloModelsURL},
		})
		if err != nil {
			c.JSON(500, map[string]any{"error": err.Error()})
			return
		}
		request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, config.KiloModelsURL, nil)
		if err != nil {
			c.JSON(500, map[string]any{"error": err.Error()})
			return
		}
		request.Header.Set("Accept", "application/json")
		models, err := readKiloFreeModels(client, request)
		if err != nil {
			c.JSON(http.StatusBadGateway, map[string]any{"error": kiloCatalogErrorMessage(err)})
			return
		}
		if err := cfg.SetKiloModels(models, time.Now().UTC().Format(time.RFC3339)); err != nil {
			writeFreeConfigError(c, err)
			return
		}
		writeFreeChannelsSnapshot(c, cfg)
	})
}

func readKiloFreeModels(client *http.Client, request *http.Request) ([]string, error) {
	ctx, cancel := context.WithTimeout(request.Context(), time.Minute)
	defer cancel()

	body, err := downloadKiloCatalog(client, request.WithContext(ctx))
	if err != nil && ctx.Err() == nil && kiloDownloadInterrupted(err) {
		// 仅重试目录 GET，共用原截止时间，避免再次收到损坏的压缩流。
		retry := request.Clone(ctx)
		retry.Header.Set("Accept-Encoding", "identity")
		body, err = downloadKiloCatalog(client, retry)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return parseKiloFreeModels(body)
}

func downloadKiloCatalog(client *http.Client, request *http.Request) ([]byte, error) {
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("请求 Kilo 模型目录失败：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Kilo 模型目录返回 HTTP %d", response.StatusCode)
	}
	body, err := common.ReadDecodedUpstreamBody(response, maxKiloCatalogBytes)
	if err != nil {
		return nil, fmt.Errorf("读取 Kilo 模型目录失败：%w", err)
	}
	return body, nil
}

func kiloDownloadInterrupted(err error) bool {
	var op *net.OpError
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) ||
		(errors.As(err, &op) && op.Op == "read" && !op.Timeout())
}

func kiloCatalogErrorMessage(err error) string {
	var networkErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "Kilo 模型目录下载已取消"
	case errors.As(err, &networkErr) && networkErr.Timeout():
		return "Kilo 模型目录下载超时，请检查本机网络后重试"
	case errors.Is(err, codec.ErrDecompressedBodyTooLarge):
		return fmt.Sprintf("Kilo 模型目录超过 %d MiB 大小限制", maxKiloCatalogBytes>>20)
	case kiloDownloadInterrupted(err):
		return "Kilo 模型目录下载中断，重试后仍未收到完整数据，请检查本机网络"
	default:
		return err.Error()
	}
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
