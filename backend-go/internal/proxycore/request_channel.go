package proxycore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
	"strconv"
	"strings"
)

// IsQuickTestRequest 检查请求是否来自快捷测试（通过请求头或 metadata.purpose 判断）。
func IsQuickTestRequest(c *ProxyContext, bodyBytes []byte) bool {
	if c != nil {
		if purpose := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Proxy-Purpose"))); purpose == "quick_test" {
			return true
		}
		if purpose := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Purpose"))); purpose == "quick_test" {
			return true
		}
	}
	if len(bodyBytes) == 0 {
		return false
	}

	metadata, err := extractRequestMetadata(bodyBytes)
	if err != nil {
		return false
	}

	var purpose string
	if len(metadata.Purpose) == 0 || json.Unmarshal(metadata.Purpose, &purpose) != nil {
		return false
	}
	return strings.ToLower(strings.TrimSpace(purpose)) == "quick_test"
}

// requestMetadata 只保存路由所需的字段；RawMessage 保留原始数字精度和字段类型。
type requestMetadata struct {
	Purpose      json.RawMessage
	ChannelIndex json.RawMessage
}

var (
	metadataKeyNeedle     = []byte(`"metadata"`)
	metadataUnicodeNeedle = []byte(`\u`)
)

func extractRequestMetadata(bodyBytes []byte) (requestMetadata, error) {
	if len(bodyBytes) == 0 {
		return requestMetadata{}, nil
	}
	// 无 "metadata" 字面量且无 \u 转义时，无论 JSON 合法与否均无 metadata 字段。
	if !bytes.Contains(bodyBytes, metadataKeyNeedle) && !bytes.Contains(bodyBytes, metadataUnicodeNeedle) {
		return requestMetadata{}, nil
	}
	if !gjson.ValidBytes(bodyBytes) {
		return requestMetadata{}, nil // 非法 JSON 由协议解析阶段报错。
	}
	trimmed := bytes.TrimLeft(bodyBytes, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return requestMetadata{}, nil
	}
	// 单次顶层扫描保留重复根字段"最后值生效"语义，无需整包反序列化。
	var (
		metaVal gjson.Result
		hasMeta bool
	)
	gjson.ParseBytes(bodyBytes).ForEach(func(key, val gjson.Result) bool {
		if key.Str == "metadata" {
			metaVal = val
			hasMeta = true
		}
		return true
	})
	if !hasMeta || metaVal.Type == gjson.Null {
		return requestMetadata{}, nil
	}
	if !metaVal.IsObject() {
		return requestMetadata{}, fmt.Errorf("metadata 必须是对象")
	}
	var result requestMetadata
	metaVal.ForEach(func(key, val gjson.Result) bool {
		switch key.Str {
		case "purpose":
			result.Purpose = json.RawMessage(val.Raw)
		case "channel_index":
			result.ChannelIndex = json.RawMessage(val.Raw)
		}
		return true
	})
	return result, nil
}

// AreAllKeysSuspended 检查渠道的所有 Key 是否都处于熔断状态
// 用于判断是否需要启用强制探测模式
func AreAllKeysSuspended(metricsManager *metrics.MetricsManager, baseURL string, apiKeys []string, channelIndex int) bool {
	if len(apiKeys) == 0 {
		return false
	}

	for _, apiKey := range apiKeys {
		if !metricsManager.ShouldSuspendKey(baseURL, apiKey, channelIndex) {
			return false
		}
	}
	return true
}

// ExtractRequestedChannelIndex 从请求体 metadata.channel_index 中提取显式指定的渠道索引。
// 仅当字段显式存在时才返回 ok=true；若字段类型非法则返回错误，避免静默回退到默认调度。
func ExtractRequestedChannelIndex(bodyBytes []byte) (int, bool, error) {
	if len(bodyBytes) == 0 {
		return 0, false, nil
	}

	metadata, err := extractRequestMetadata(bodyBytes)
	if err != nil {
		return 0, false, err
	}
	rawChannelIndex := bytes.TrimSpace(metadata.ChannelIndex)
	if len(rawChannelIndex) == 0 || bytes.Equal(rawChannelIndex, []byte("null")) {
		return 0, false, nil
	}

	channelIndex, err := strconv.ParseInt(string(rawChannelIndex), 10, 64)
	if err != nil {
		return 0, true, fmt.Errorf("metadata.channel_index 必须是整数")
	}
	if channelIndex < 0 {
		return 0, true, fmt.Errorf("metadata.channel_index 不能小于 0")
	}

	return int(channelIndex), true, nil
}

// ResolveRequestedUpstream 解析显式指定的渠道。
// 这里允许演练/调试显式命中非默认渠道，但会拒绝 deleted 渠道和未配置 BaseURL 的渠道。
func ResolveRequestedUpstream(
	cfgManager *config.ConfigManager,
	kind scheduler.ChannelKind,
	channelIndex int,
	expectedID ...string,
) (*config.UpstreamConfig, int, error) {
	upstream, total, err := cfgManager.GetChannelAtIndexWithCount(string(kind), channelIndex)
	if err != nil {
		return nil, -1, err
	}

	if total == 0 {
		return nil, -1, fmt.Errorf("当前未配置任何 %s 渠道", kind)
	}
	if channelIndex < 0 || channelIndex >= total {
		return nil, -1, fmt.Errorf("metadata.channel_index [%d] 超出 %s 渠道范围", channelIndex, kind)
	}
	if upstream == nil {
		return nil, -1, fmt.Errorf("无法解析 %s 渠道 [%d]", kind, channelIndex)
	}
	if len(expectedID) > 0 && expectedID[0] != "" && upstream.ID != expectedID[0] {
		return nil, -1, fmt.Errorf("渠道配置已变化，指定索引不再对应原渠道，请重新测试")
	}
	if config.GetChannelStatus(upstream) == config.ChannelStatusDeleted {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 已删除", kind, channelIndex)
	}
	if kind != scheduler.ChannelKindImages && kind != scheduler.ChannelKindEmbeddings && kind != scheduler.ChannelKindDecisions && upstream.ExcludeFromConversation {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 已设置为不参与对话", kind, channelIndex)
	}
	if strings.TrimSpace(upstream.GetEffectiveBaseURL()) == "" {
		return nil, -1, fmt.Errorf("%s 渠道 [%d] 未配置 BaseURL", kind, channelIndex)
	}

	return upstream, channelIndex, nil
}
