package config

import (
	"fmt"
	"log"
	"maps"
)

// 未按入口配置时保留旧全局开关。
type protocolFlag bool

const (
	fuzzyModeFlag      protocolFlag = false
	circuitBreakerFlag protocolFlag = true
)

func (f protocolFlag) fields(cfg *Config) (*bool, *map[string]bool) {
	if f == circuitBreakerFlag {
		return &cfg.CircuitBreakerEnabled, &cfg.CircuitBreakerByProtocol
	}
	return &cfg.FuzzyModeEnabled, &cfg.FuzzyModeByProtocol
}

func protocolFlagEnabled(global bool, overrides map[string]bool, protocol string) bool {
	if enabled, ok := overrides[protocol]; ok {
		return enabled
	}
	return global
}

func (cm *ConfigManager) GetFuzzyModeEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.FuzzyModeEnabled, cfg.FuzzyModeByProtocol, protocol)
}

func (cm *ConfigManager) GetCircuitBreakerEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.CircuitBreakerEnabled, cfg.CircuitBreakerByProtocol, protocol)
}

func (cm *ConfigManager) FuzzyModeSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(fuzzyModeFlag)
}

func (cm *ConfigManager) CircuitBreakerSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(circuitBreakerFlag)
}

func (cm *ConfigManager) protocolFlagSnapshot(flag protocolFlag) (bool, map[string]bool) {
	cfg := &cm.readSnapshot().config
	global, overrides := flag.fields(cfg)
	sets := cfg.channelSets()
	modes := make(map[string]bool, len(sets))
	for _, set := range sets {
		modes[set.kind] = protocolFlagEnabled(*global, *overrides, set.kind)
	}
	return *global, modes
}

func validateProtocolFlags(candidate *Config) error {
	for protocol, identity := range candidate.ClientDisguiseByProtocol {
		if err := validateClientDisguise(protocol, identity); err != nil {
			return err
		}
	}
	for _, spec := range [...]struct {
		overrides map[string]bool
		message   string
	}{
		{candidate.FuzzyModeByProtocol, "故障转移配置无效"},
		{candidate.CircuitBreakerByProtocol, "熔断开关配置无效"},
	} {
		for protocol := range spec.overrides {
			if _, err := candidate.channelSetFor(protocol); err != nil {
				return fmt.Errorf("%s: %w", spec.message, err)
			}
		}
	}
	return nil
}

func (cm *ConfigManager) SetFuzzyModeForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetFuzzyModeEnabled(enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, nil, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerEnabled(enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, nil, enabled)
}

func (cm *ConfigManager) setProtocolFlag(flag protocolFlag, protocol *string, enabled bool) error {
	if err := cm.mutateConfig(func(candidate *Config) error {
		global, overrides := flag.fields(candidate)
		if protocol == nil {
			*global, *overrides = enabled, nil
			return nil
		}
		if _, err := candidate.channelSetFor(*protocol); err != nil {
			return err
		}
		if *overrides == nil {
			*overrides = make(map[string]bool)
		}
		(*overrides)[*protocol] = enabled
		return nil
	}); err != nil {
		return err
	}

	status := "关闭"
	if enabled {
		status = "启用"
	}
	switch {
	case flag == fuzzyModeFlag && protocol == nil:
		log.Printf("[Config-FuzzyMode] Fuzzy 模式已%s", status)
	case flag == circuitBreakerFlag && protocol == nil:
		log.Printf("[Config-Circuit] 熔断机制已%s", status)
	case flag == circuitBreakerFlag:
		if !enabled {
			status = "禁用"
		}
		log.Printf("[Config-Circuit] %s 渠道熔断机制已%s", *protocol, status)
	}
	return nil
}

// ClientDisguiseByProtocolSnapshot 返回各入口协议当前生效的全局伪装身份副本。
func (cm *ConfigManager) ClientDisguiseByProtocolSnapshot() map[string]string {
	return maps.Clone(cm.readSnapshot().config.ClientDisguiseByProtocol)
}

func validateClientDisguise(protocol, identity string) error {
	if !IsConversationChannelKind(protocol) {
		return proxyConfigErrorf("protocol 仅支持 messages、responses、chat 或 gemini")
	}
	if !IsClientDisguiseIdentity(identity) {
		return proxyConfigErrorf("identity 仅支持 off、claude-code、codex、antigravity 或 opencode")
	}
	if protocol == "gemini" && identity != ClientDisguiseAntigravity {
		return proxyConfigErrorf("Gemini 入口固定伪装为 Antigravity CLI，无需设置")
	}
	return nil
}

// SetClientDisguiseIdentity 设置指定入口协议的全局伪装身份。
func (cm *ConfigManager) SetClientDisguiseIdentity(protocol, identity string) error {
	if err := validateClientDisguise(protocol, identity); err != nil {
		return err
	}
	if err := cm.mutateConfig(func(candidate *Config) error {
		candidate.ClientDisguiseByProtocol[protocol] = identity
		return nil
	}); err != nil {
		return err
	}

	log.Printf("[Config-ClientDisguise] %s 客户端伪装已设置为 %s", protocol, identity)
	return nil
}
