package config

import (
	"github.com/stretchr/testify/require"
)

import "testing"

func TestChatChannel_RejectsUnsupportedUpstream(t *testing.T) {
	manager := newTransactionTestManager(t, "chat")
	for _, protocol := range []string{"claude", "responses", "gemini", "openai", ""} {
		t.Run(protocol, func(t *testing.T) {
			_, err := manager.AddChannel("chat", UpstreamConfig{UpstreamIdentity: UpstreamIdentity{Name: "chat", BaseURL: "https://example.com", APIKeys: []string{"fixture"}, ServiceType: protocol}})
			if protocol == "openai" || protocol == "" {
				require.False(t, err != nil, err)
			} else if err == nil || !IsConfigError(err) {
				t.Fatalf("不支持的 Chat 上游必须在保存前拒绝: %v", err)
			}
		})
	}
	channels, _, err := manager.GetChannelConfig("chat")
	require.False(t, err != nil || len(channels) != 4, "无效组合被保存: count=%d err=%v", len(channels), err)
}
