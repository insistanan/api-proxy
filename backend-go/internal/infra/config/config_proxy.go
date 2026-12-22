package config

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mar0ls/go-sysproxy"
	"golang.org/x/net/http/httpproxy"
)

const (
	ProxyModeInherit = "inherit"
	ProxyModeDirect  = "direct"
	ProxyModeCustom  = "custom"
)

// ValidateProxyURL 验证 HTTP Transport 支持的代理地址。
func ValidateProxyURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return proxyConfigErrorf("代理地址格式无效")
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return proxyConfigErrorf("代理地址必须包含协议和主机，例如 http://127.0.0.1:7897")
	}
	if parsed.Hostname() == "" {
		return proxyConfigErrorf("代理地址必须包含有效主机")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return proxyConfigErrorf("不支持的代理协议 %q，仅支持 http、https、socks5 和 socks5h", parsed.Scheme)
	}
	if parsed.Fragment != "" || parsed.RawQuery != "" {
		return proxyConfigErrorf("代理地址不能包含查询参数或片段")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return proxyConfigErrorf("代理地址不能包含路径")
	}
	return nil
}

func normalizeProxyMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ProxyModeInherit
	}
	return mode
}

func normalizeUpstreamProxyConfig(upstream *UpstreamConfig) {
	if upstream == nil {
		return
	}
	upstream.ProxyMode = normalizeProxyMode(upstream.ProxyMode)
	upstream.ProxyURL = strings.TrimSpace(upstream.ProxyURL)
	if upstream.ProxyMode != ProxyModeCustom {
		upstream.ProxyURL = ""
	}
}

func validateUpstreamProxyConfig(upstream *UpstreamConfig) error {
	if upstream == nil {
		return proxyConfigErrorf("渠道配置不能为空")
	}
	if err := ValidateReasoningOptions(upstream); err != nil {
		return err
	}
	switch normalizeProxyMode(upstream.ProxyMode) {
	case ProxyModeInherit, ProxyModeDirect:
		return nil
	case ProxyModeCustom:
		if strings.TrimSpace(upstream.ProxyURL) == "" {
			return proxyConfigErrorf("使用独立代理时必须填写代理地址")
		}
		if err := ValidateProxyURL(upstream.ProxyURL); err != nil {
			return fmt.Errorf("渠道代理配置无效: %w", err)
		}
		return nil
	default:
		return proxyConfigErrorf("不支持的渠道代理模式 %q", upstream.ProxyMode)
	}
}

// ResolveUpstreamProxyURL 解析渠道最终使用的代理地址；空字符串表示直连。
func (cm *ConfigManager) ResolveUpstreamProxyURL(upstream *UpstreamConfig) (string, error) {
	return cm.resolveUpstreamProxyURL(upstream, sysproxy.GetConfigContext)
}

func (cm *ConfigManager) resolveUpstreamProxyURL(
	upstream *UpstreamConfig,
	readSystemProxy func(context.Context) (sysproxy.ProxyConfig, error),
) (string, error) {
	if upstream == nil {
		return "", proxyConfigErrorf("无法解析空渠道的代理配置")
	}
	if upstream.BuiltinProvider == "kilo" {
		// 在选择连接池前读取，系统代理切换后下一次请求即可使用新地址。
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		settings, err := readSystemProxy(ctx)
		if ctx.Err() != nil {
			return "", fmt.Errorf("读取系统代理超时: %w", ctx.Err())
		}
		if errors.Is(err, sysproxy.ErrProxyNotEnabled) || errors.Is(err, sysproxy.ErrProxyNotSet) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("读取系统代理失败: %w", err)
		}
		return kiloProxyURL(upstream.BaseURL, settings)
	}

	switch normalizeProxyMode(upstream.ProxyMode) {
	case ProxyModeDirect:
		return "", nil
	case ProxyModeCustom:
		if err := validateUpstreamProxyConfig(upstream); err != nil {
			return "", err
		}
		return strings.TrimSpace(upstream.ProxyURL), nil
	case ProxyModeInherit:
		network := cm.readSnapshot().config.Settings.Network
		// 全局代理开关未启用时按直连处理，避免残留的代理地址强制走代理
		if !network.UpstreamProxyEnabled {
			return "", nil
		}
		proxyURL := strings.TrimSpace(network.UpstreamProxyURL)
		if err := ValidateProxyURL(proxyURL); err != nil {
			return "", fmt.Errorf("全局上游代理配置无效: %w", err)
		}
		return proxyURL, nil
	default:
		return "", proxyConfigErrorf("不支持的渠道代理模式 %q", upstream.ProxyMode)
	}
}

func kiloProxyURL(rawURL string, settings sysproxy.ProxyConfig) (string, error) {
	proxy := cmp.Or(settings.HTTPS, settings.SOCKS)
	if proxy == "" {
		if settings.PAC != "" {
			return "", errors.New("Kilo 暂不支持系统 PAC 脚本，请使用手动代理")
		}
		return "", nil
	}
	if err := ValidateProxyURL(proxy); err != nil {
		return "", fmt.Errorf("系统代理地址无效: %w", err)
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("解析 Kilo 地址失败: %w", err)
	}
	policy := httpproxy.Config{HTTPSProxy: proxy, NoProxy: strings.ReplaceAll(settings.NoProxy, ";", ",")}
	selected, err := policy.ProxyFunc()(target)
	if err != nil || selected == nil {
		return "", err
	}
	return selected.String(), nil
}

// UpdateNetworkSettings 全量设置网络分组。
// 传入空 UpstreamProxyURL 表示清空全局代理地址；是否实际生效由
// ResolveUpstreamProxyURL 依据 UpstreamProxyEnabled 开关统一判定。
func (cm *ConfigManager) UpdateNetworkSettings(settings NetworkSettings) error {
	settings.UpstreamProxyURL = strings.TrimSpace(settings.UpstreamProxyURL)
	if err := ValidateProxyURL(settings.UpstreamProxyURL); err != nil {
		return err
	}

	return cm.mutateConfig(func(candidate *Config) error {
		candidate.Settings.Network = settings
		return nil
	})
}
