package config

import "strings"

// LocatedChannel 保留渠道所属协议和其在配置切片中的原始下标。
type LocatedChannel struct {
	Kind     string
	Index    int
	Upstream UpstreamConfig
}

// FindChannelByID 按稳定 ID 跨协议查找。
// 返回的 Upstream 是深拷贝，调用方可以安全持有。ID 为空视为未找到。
func (cm *ConfigManager) FindChannelByID(id string) (LocatedChannel, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LocatedChannel{}, false
	}

	located, ok := cm.readSnapshot().config.locateChannel(id)
	if ok {
		located.Upstream = *located.Upstream.Clone()
	}
	return located, ok
}

// 校验配置时只借用渠道；将结果交给外部调用方前才复制嵌套字段。
func (cfg *Config) locateChannel(id string) (LocatedChannel, bool) {
	for _, set := range cfg.channelSets() {
		if located, ok := set.findByID(id); ok {
			return located, true
		}
	}
	return LocatedChannel{}, false
}

// FindChannelByIDForKind 在指定协议内精确匹配 ID，只复制命中的渠道。
func (cm *ConfigManager) FindChannelByIDForKind(kind, id string) (LocatedChannel, bool, error) {
	snapshot := cm.readSnapshot()

	set, err := snapshot.config.channelSetFor(kind)
	if err != nil || id == "" {
		return LocatedChannel{}, false, err
	}
	located, ok := set.findByID(id)
	if ok {
		located.Upstream = *located.Upstream.Clone()
	}
	return located, ok, nil
}

// GetChannelAtIndex 只复制指定下标的渠道，保留删除占位；下标不存在时返回 nil。
func (cm *ConfigManager) GetChannelAtIndex(kind string, index int) (*UpstreamConfig, error) {
	upstream, _, err := cm.GetChannelAtIndexWithCount(kind, index)
	return upstream, err
}

// GetChannelAtIndexWithCount 返回指定下标渠道的深拷贝及该协议下的渠道总数，不克隆其余渠道。
func (cm *ConfigManager) GetChannelAtIndexWithCount(kind string, index int) (*UpstreamConfig, int, error) {
	snapshot := cm.readSnapshot()

	set, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil, 0, err
	}
	upstreams := *set.upstreams
	if index < 0 || index >= len(upstreams) {
		return nil, len(upstreams), nil
	}
	return upstreams[index].Clone(), len(upstreams), nil
}

func (set channelSet) findByID(id string) (LocatedChannel, bool) {
	upstreams := *set.upstreams
	index := findUpstreamIndexByID(upstreams, id)
	if index < 0 {
		return LocatedChannel{}, false
	}
	return LocatedChannel{Kind: set.kind, Index: index, Upstream: upstreams[index]}, true
}
