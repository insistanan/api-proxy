package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateChannelExtraParamsByKind(t *testing.T) {
	for _, kind := range []string{"messages", "responses", "gemini", "chat"} {
		up := &UpstreamConfig{UpstreamExtraParams: UpstreamExtraParams{ExtraParams: map[string]string{" seed ": " 7 "}}}
		require.NoError(t, validateChannelExtraParams(kind, up), kind)
		require.Equal(t, map[string]string{"seed": "7"}, up.ExtraParams, "保存前归一化")
	}
	for _, kind := range []string{"images", "embeddings", "decisions"} {
		up := &UpstreamConfig{UpstreamExtraParams: UpstreamExtraParams{ExtraParams: map[string]string{"seed": "7"}}}
		require.Error(t, validateChannelExtraParams(kind, up), kind)
	}
	require.NoError(t, validateChannelExtraParams("images", &UpstreamConfig{}))
}

func TestCloneUpstreamKeepsExtraParams(t *testing.T) {
	up := UpstreamConfig{UpstreamExtraParams: UpstreamExtraParams{ExtraParams: map[string]string{"seed": "7"}}}
	cloned := cloneUpstreamList([]UpstreamConfig{up})
	cloned[0].ExtraParams["seed"] = "8"
	require.Equal(t, "7", up.ExtraParams["seed"], "克隆不能共享 map")
}
